package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/util"
)

// File claims (peer-agents design 3.6): the advisory locks of the main agents
// that work in the same directory. claim_files fails on a live claim of
// another agent; the edit tools (edit_file, write_file, multi_edit_file,
// multi_file_write, apply_patch) only warn on one - see SetClaimWarner. Every
// tool here is SubAgentBlocked like the Room tools: a one-shot sub-agent or a
// swarm teammate never claims in the Room's name.

// ClaimStore is the view of *peers.Claims the claim tools and the edit-tool
// warning need. Tests use a fake.
type ClaimStore interface {
	// Claim claims paths for the agent (ttl <= 0 means the store default).
	Claim(agent string, paths []string, ttl time.Duration) (peers.ClaimsSnapshot, error)
	// Release drops the agent's claims on paths.
	Release(agent string, paths []string) error
	// Snapshot lists every claim as the store last saw them (in-memory).
	Snapshot() peers.ClaimsSnapshot
	// Holder names the agent whose claim covers path and whether it is live.
	Holder(path string) (string, bool)
}

var _ ClaimStore = (*peers.Claims)(nil)

// The claim tool names.
const (
	ClaimFilesName   = "claim_files"
	ReleaseFilesName = "release_files"
	FileClaimsName   = "file_claims"
)

var claimsToolNames = []string{ClaimFilesName, ReleaseFilesName, FileClaimsName}

// Bounds of claim_files' ttl_minutes (the store's own bounds in minutes).
const (
	maxClaimTTLMinutes = int(peers.MaxClaimTTL / time.Minute)
)

// RegisterClaimsTools registers claim_files, release_files and file_claims
// for the agent named agentName on reg. A nil store or an empty agent name
// is refused; when a name is already taken the tools registered by this call
// are removed again before the error is returned, so the registry holds
// either all of them or none. Registering also arms the edit-tool warning
// with the store (the expiry in "claimed by <holder> until <time>"), and
// installs claims.Holder as the warning hook when none was set with
// SetClaimWarner.
func RegisterClaimsTools(reg *Registry, claims ClaimStore, agentName string) error {
	if reg == nil {
		return errors.New("claims tools: nil registry")
	}
	if nilClaimStore(claims) {
		return errors.New("claims tools: nil claims store")
	}
	agentName = strings.TrimSpace(agentName)
	if agentName == "" {
		return errors.New("claims tools: empty agent name")
	}
	tools := []Tool{
		&ClaimFilesTool{claims: claims, agent: agentName},
		&ReleaseFilesTool{claims: claims, agent: agentName},
		&FileClaimsTool{claims: claims},
	}
	var registered []string
	for _, t := range tools {
		if err := reg.Register(t); err != nil {
			for _, name := range registered {
				reg.Unregister(name)
			}
			return err
		}
		registered = append(registered, t.Name())
	}
	armClaimWarning(claims)
	return nil
}

// nilClaimStore reports an absent store, including the typed nil a
// Fleet.Claims() hands out when the Room has none.
func nilClaimStore(claims ClaimStore) bool {
	if claims == nil {
		return true
	}
	v := reflect.ValueOf(claims)
	switch v.Kind() {
	case reflect.Ptr, reflect.Map, reflect.Slice, reflect.Interface, reflect.Func:
		return v.IsNil()
	}
	return false
}

// Main agents only: the marker is collected by subAgentBlockedNames, so
// BlockSubAgentTools removes the claim tools from a child's registry the day
// they are registered.
func (t *ClaimFilesTool) SubAgentBlocked() bool   { return true }
func (t *ReleaseFilesTool) SubAgentBlocked() bool { return true }
func (t *FileClaimsTool) SubAgentBlocked() bool   { return true }

// resolveClaimPaths cleans the model's paths against the tool's working
// directory (the store makes them absolute).
func resolveClaimPaths(tool string, paths []string, workingDir string) ([]string, Result) {
	var out []string
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		resolved, err := resolveToolPath(p, workingDir)
		if err != nil {
			return nil, Result{IsError: true, Content: tool + ": invalid path " + fmt.Sprintf("%q", p) + ": " + err.Error()}
		}
		out = append(out, resolved)
	}
	if len(out) == 0 {
		return nil, Result{IsError: true, Content: tool + ": missing required parameter: paths (at least one file or directory)"}
	}
	return out, Result{}
}

// ---------------------------------------------------------------------------
// claim_files

// ClaimFilesTool claims files for the agent.
type ClaimFilesTool struct {
	claims     ClaimStore
	agent      string
	WorkingDir string
}

func (t *ClaimFilesTool) Name() string { return ClaimFilesName }

func (t *ClaimFilesTool) Description() string {
	return "Claim files or directories you are about to work on, for the agents that share this directory: a directory covers everything below it. Fails when another agent holds a live claim on (or above, or below) a path - the error names the holder and the expiry; coordinate in the Room (@holder) or wait instead of editing. Claiming again extends your own claim. The edit tools never block on a claim, they only warn - so claim before you edit, and release_files when done. Default ttl_minutes 30, max 240."
}

func (t *ClaimFilesTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"paths": {
				"type": "array",
				"items": {"type": "string"},
				"description": "Files or directories to claim. Absolute, or relative to the working directory."
			},
			"ttl_minutes": {
				"type": "integer",
				"description": "How long the claim holds (default 30, max 240)."
			}
		},
		"required": ["paths"]
	}`)
}

type claimFilesResult struct {
	OK     bool          `json:"ok"`
	Claims []peers.Claim `json:"claims"`
	Rev    int           `json:"rev"`
}

func (t *ClaimFilesTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	var args struct {
		Paths      []string `json:"paths"`
		TTLMinutes int      `json:"ttl_minutes"`
	}
	if res, ok := decodePeersArgs(ClaimFilesName, input, &args); !ok {
		return res, nil
	}
	paths, bad := resolveClaimPaths(ClaimFilesName, args.Paths, t.WorkingDir)
	if bad.IsError {
		return bad, nil
	}
	if args.TTLMinutes > maxClaimTTLMinutes {
		return Result{IsError: true, Content: fmt.Sprintf("%s: ttl_minutes %d exceeds the maximum of %d", ClaimFilesName, args.TTLMinutes, maxClaimTTLMinutes)}, nil
	}
	snap, err := t.claims.Claim(t.agent, paths, time.Duration(args.TTLMinutes)*time.Minute)
	if err != nil {
		// Verbatim: the conflict names the holder and the expiry ("claimed by
		// <agent> until <time>"), a stale writer is told to retry.
		return Result{IsError: true, Content: err.Error()}, nil
	}
	return peersJSON(claimFilesResult{OK: true, Claims: snap.Claims, Rev: snap.Rev})
}

// ---------------------------------------------------------------------------
// release_files

// ReleaseFilesTool releases the agent's claims.
type ReleaseFilesTool struct {
	claims     ClaimStore
	agent      string
	WorkingDir string
}

func (t *ReleaseFilesTool) Name() string { return ReleaseFilesName }

func (t *ReleaseFilesTool) Description() string {
	return "Release your claims on files or directories (a directory releases what it covers; a file releases the directory claim that covered it). Claims of other agents are untouched; releasing a path you do not hold is not an error. Everything you claim is released when you are closed; claims also expire on their own."
}

func (t *ReleaseFilesTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"paths": {
				"type": "array",
				"items": {"type": "string"},
				"description": "Files or directories whose claims to release. Absolute, or relative to the working directory."
			}
		},
		"required": ["paths"]
	}`)
}

type releaseFilesResult struct {
	OK        bool          `json:"ok"`
	Remaining []peers.Claim `json:"remaining"`
}

func (t *ReleaseFilesTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	var args struct {
		Paths []string `json:"paths"`
	}
	if res, ok := decodePeersArgs(ReleaseFilesName, input, &args); !ok {
		return res, nil
	}
	paths, bad := resolveClaimPaths(ReleaseFilesName, args.Paths, t.WorkingDir)
	if bad.IsError {
		return bad, nil
	}
	if err := t.claims.Release(t.agent, paths); err != nil {
		return Result{IsError: true, Content: err.Error()}, nil
	}
	var remaining []peers.Claim
	for _, c := range t.claims.Snapshot().Claims {
		if c.Holder == t.agent {
			remaining = append(remaining, c)
		}
	}
	return peersJSON(releaseFilesResult{OK: true, Remaining: remaining})
}

// ---------------------------------------------------------------------------
// file_claims

// FileClaimsTool lists the claims.
type FileClaimsTool struct {
	claims     ClaimStore
	WorkingDir string
}

func (t *FileClaimsTool) Name() string { return FileClaimsName }

func (t *FileClaimsTool) Description() string {
	return "List the file claims of the agents sharing this directory: holder, paths (a directory covers everything below it), expires_at and whether the claim is live. With `path`, also names the holder of the claim covering that path (holder, live). Use it before claim_files fails to see who to @mention in the Room."
}

func (t *FileClaimsTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"path": {
				"type": "string",
				"description": "Optional file or directory to look up: the result names its holder."
			}
		}
	}`)
}

type fileClaimsResult struct {
	Rev    int           `json:"rev"`
	Claims []peers.Claim `json:"claims"`
	Path   string        `json:"path,omitempty"`
	Holder string        `json:"holder,omitempty"`
	Live   bool          `json:"live,omitempty"`
}

func (t *FileClaimsTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	var args struct {
		Path string `json:"path"`
	}
	if res, ok := decodePeersArgs(FileClaimsName, input, &args); !ok {
		return res, nil
	}
	snap := t.claims.Snapshot()
	out := fileClaimsResult{Rev: snap.Rev, Claims: snap.Claims}
	if p := strings.TrimSpace(args.Path); p != "" {
		resolved, err := resolveToolPath(p, t.WorkingDir)
		if err != nil {
			return Result{IsError: true, Content: FileClaimsName + ": invalid path " + fmt.Sprintf("%q", p) + ": " + err.Error()}, nil
		}
		out.Path = resolved
		out.Holder, out.Live = t.claims.Holder(resolved)
	}
	return peersJSON(out)
}

// ---------------------------------------------------------------------------
// The edit-tool warning

// The edit tools consult claimWarner on their successful result: a live claim
// of another agent on the edited path appends a warning line (never a
// refusal). claimStore - set by RegisterClaimsTools - supplies the expiry for
// "until <time>" from its in-memory snapshot; without it the line names the
// holder only. Both are read under claimHookMu; no file IO happens here.
var (
	claimHookMu sync.RWMutex
	claimWarner func(path string) (holder string, live bool)
	claimStore  ClaimStore
)

// SetClaimWarner installs the hook the edit tools ask about a path ("who
// holds a live claim on it?"); *peers.Claims Holder has exactly this shape.
// nil disables the warning. The hook is called on every successful edit, so
// it must be an in-memory lookup.
func SetClaimWarner(fn func(path string) (holder string, live bool)) {
	claimHookMu.Lock()
	claimWarner = fn
	claimHookMu.Unlock()
}

// armClaimWarning records the store for the expiry lookup and installs its
// Holder as the hook when none is set.
func armClaimWarning(claims ClaimStore) {
	claimHookMu.Lock()
	claimStore = claims
	if claimWarner == nil {
		claimWarner = claims.Holder
	}
	claimHookMu.Unlock()
}

// claimWarning is the warning line for a successful edit of path, "" when no
// live claim of another agent covers it. The claim of the agent named by the
// context's actor (a runtime that stamps its Room name) is its own and never
// warns. In-memory only.
func claimWarning(ctx context.Context, path string) string {
	if path == "" {
		return ""
	}
	claimHookMu.RLock()
	fn, st := claimWarner, claimStore
	claimHookMu.RUnlock()
	if fn == nil {
		return ""
	}
	holder, live := fn(path)
	if holder == "" || !live || holder == strings.TrimSpace(util.ActorFromContext(ctx)) {
		return ""
	}
	until := ""
	if st != nil {
		if exp, ok := claimExpiry(st, holder, path); ok {
			until = " until " + peers.FormatClaimExpiry(exp)
		}
	}
	return fmt.Sprintf("\nWARNING: %s is claimed by %s%s (file_claims); coordinate in the Room before editing", path, holder, until)
}

// claimExpiry is the earliest live expiry of holder's claims covering path
// (false when none does). It reads the in-memory snapshot only.
func claimExpiry(st ClaimStore, holder, path string) (time.Time, bool) {
	var best time.Time
	for _, c := range st.Snapshot().Claims {
		if c.Holder != holder {
			continue
		}
		for _, p := range c.Paths {
			if peers.Covers(p, path) && (best.IsZero() || c.ExpiresAt.Before(best)) {
				best = c.ExpiresAt
			}
		}
	}
	return best, !best.IsZero()
}
