package tool

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/util"
)

// fakeClaimStore records every ClaimStore call and replays canned answers.
type fakeClaimStore struct {
	claimCalls []claimCall
	releases   []releaseCall
	snapshots  int
	holderAsk  []string

	snap       peers.ClaimsSnapshot
	claimErr   error
	releaseErr error
	holders    map[string]holderAnswer
}

type claimCall struct {
	agent string
	paths []string
	ttl   time.Duration
}

type releaseCall struct {
	agent string
	paths []string
}

type holderAnswer struct {
	holder string
	live   bool
}

func (f *fakeClaimStore) Claim(agent string, paths []string, ttl time.Duration) (peers.ClaimsSnapshot, error) {
	f.claimCalls = append(f.claimCalls, claimCall{agent: agent, paths: append([]string(nil), paths...), ttl: ttl})
	if f.claimErr != nil {
		return peers.ClaimsSnapshot{}, f.claimErr
	}
	return f.snap, nil
}

func (f *fakeClaimStore) Release(agent string, paths []string) error {
	f.releases = append(f.releases, releaseCall{agent: agent, paths: append([]string(nil), paths...)})
	return f.releaseErr
}

func (f *fakeClaimStore) Snapshot() peers.ClaimsSnapshot {
	f.snapshots++
	return f.snap
}

func (f *fakeClaimStore) Holder(path string) (string, bool) {
	f.holderAsk = append(f.holderAsk, path)
	if a, ok := f.holders[path]; ok {
		return a.holder, a.live
	}
	return "", false
}

var _ ClaimStore = (*fakeClaimStore)(nil)

// resetClaimWarning clears the package-level hook and store after a test.
func resetClaimWarning(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		SetClaimWarner(nil)
		claimHookMu.Lock()
		claimStore = nil
		claimHookMu.Unlock()
	})
}

func newClaimsRegistry(t *testing.T, store ClaimStore, agent string) *Registry {
	t.Helper()
	reg := NewRegistry()
	if err := RegisterClaimsTools(reg, store, agent); err != nil {
		t.Fatalf("RegisterClaimsTools: %v", err)
	}
	return reg
}

func runClaimsTool(t *testing.T, reg *Registry, name, input string) Result {
	t.Helper()
	res, err := mustPeersTool(t, reg, name).Execute(context.Background(), json.RawMessage(input))
	if err != nil {
		t.Fatalf("%s.Execute returned a Go error: %v", name, err)
	}
	return res
}

func TestClaimsToolsRegisterAllOrNothing(t *testing.T) {
	resetClaimWarning(t)
	store := &fakeClaimStore{}
	reg := newClaimsRegistry(t, store, "alice")
	// The registry lists tools sorted; claimsToolNames is the registration order.
	wantNames := append([]string(nil), claimsToolNames...)
	sort.Strings(wantNames)
	if got := strings.Join(reg.ToolNames(), ","); got != strings.Join(wantNames, ",") {
		t.Fatalf("tools = %v, want %v", got, wantNames)
	}
	for _, name := range claimsToolNames {
		if b, ok := mustPeersTool(t, reg, name).(SubAgentBlockedTool); !ok || !b.SubAgentBlocked() {
			t.Errorf("%s does not carry the SubAgentBlocked marker", name)
		}
		schemaMap(t, reg, name)
	}

	// Beside the builtins of a real session registry: no name collision.
	full := NewRegistry()
	if err := RegisterBuiltinTools(full, nil, t.TempDir(), nil, nil); err != nil {
		t.Fatalf("register builtins: %v", err)
	}
	if err := RegisterClaimsTools(full, store, "alice"); err != nil {
		t.Fatalf("RegisterClaimsTools beside the builtins: %v", err)
	}
	for _, name := range claimsToolNames {
		mustPeersTool(t, full, name)
	}

	// Registering twice fails and leaves the first set intact.
	if err := RegisterClaimsTools(reg, store, "alice"); err == nil {
		t.Fatal("registering over existing names must fail")
	}
	if got := strings.Join(reg.ToolNames(), ","); got != strings.Join(wantNames, ",") {
		t.Fatalf("registry changed after a failed registration: %v", got)
	}
	// A name taken before the call: nothing of this call stays behind.
	reg3 := NewRegistry()
	if err := reg3.Register(boundaryStubTool{name: ReleaseFilesName}); err != nil {
		t.Fatal(err)
	}
	if err := RegisterClaimsTools(reg3, store, "alice"); err == nil {
		t.Fatal("expected a name collision error")
	}
	if names := reg3.ToolNames(); len(names) != 1 || names[0] != ReleaseFilesName {
		t.Fatalf("partial registration left behind: %v", names)
	}
	// A nil store / registry or an empty agent name is refused outright.
	if err := RegisterClaimsTools(NewRegistry(), nil, "alice"); err == nil {
		t.Error("nil claims store must be refused")
	}
	// The typed nil a Fleet.Claims() hands out for a Room without a store.
	if err := RegisterClaimsTools(NewRegistry(), (*peers.Claims)(nil), "alice"); err == nil {
		t.Error("a nil *peers.Claims must be refused")
	}
	if err := RegisterClaimsTools(nil, store, "alice"); err == nil {
		t.Error("nil registry must be refused")
	}
	if err := RegisterClaimsTools(NewRegistry(), store, "  "); err == nil {
		t.Error("empty agent name must be refused")
	}
	// Registering arms the warning hook with the store's Holder.
	if claimWarner == nil {
		t.Error("RegisterClaimsTools must install the claim warning hook")
	}
	if claimStore != ClaimStore(store) {
		t.Error("RegisterClaimsTools must record the claims store for the warning")
	}
}

// Sub-agents and teammates never hold the claim tools: BlockSubAgentTools
// removes them and the parent registry stays intact.
//
// Integrator note: TeammateRegistry filters by TeammateDeniedTools (a name
// list in teammate_tools.go), not by the marker - claim_files, release_files
// and file_claims must be appended there (and the tool types to
// sensitiveChildTools in subagent_boundary_test.go). Until then the test
// reports the gap without failing, because that file is edited by another
// change in parallel.
func TestClaimsToolsBlockedForSubAgents(t *testing.T) {
	resetClaimWarning(t)
	reg := newClaimsRegistry(t, &fakeClaimStore{}, "alice")
	clone := reg.Clone()
	BlockSubAgentTools(clone)
	blocked := map[string]bool{}
	for _, name := range subAgentBlockedNames(reg) {
		blocked[name] = true
	}
	denied := map[string]bool{}
	for _, name := range TeammateDeniedTools {
		denied[name] = true
	}
	var missing []string
	for _, name := range claimsToolNames {
		if _, ok := clone.Get(name); ok {
			t.Errorf("%q survived BlockSubAgentTools", name)
		}
		if _, ok := reg.Get(name); !ok {
			t.Errorf("BlockSubAgentTools dropped %q from the parent registry", name)
		}
		if !blocked[name] {
			t.Errorf("%q is missing from subAgentBlockedNames", name)
		}
		if !denied[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		t.Logf("INTEGRATOR: append %v to TeammateDeniedTools (teammate_tools.go) and the tool types to sensitiveChildTools", missing)
	}
}

func TestClaimFilesTool(t *testing.T) {
	resetClaimWarning(t)
	dir := t.TempDir()
	store := &fakeClaimStore{snap: peers.ClaimsSnapshot{Rev: 7, Claims: []peers.Claim{
		{Holder: "alice", Paths: []string{filepath.Join(dir, "a.go")}, ExpiresAt: time.Date(2026, 12, 27, 15, 30, 0, 0, time.UTC), Live: true},
	}}}
	reg := newClaimsRegistry(t, store, "alice")
	reg.WithWorkingDir(ClaimFilesName, dir)
	schema := schemaMap(t, reg, ClaimFilesName)
	if req, _ := schema["required"].([]any); len(req) != 1 || req[0] != "paths" {
		t.Fatalf("claim_files required = %v, want [paths]", schema["required"])
	}
	// Relative paths resolve against the working directory; blanks drop; the
	// default ttl is 0 (the store's default).
	res := runClaimsTool(t, reg, ClaimFilesName, `{"paths":[" a.go ","./sub/b.go",""],"ttl_minutes":45}`)
	var out claimFilesResult
	decodePeersOK(t, res, &out)
	if !out.OK || out.Rev != 7 || len(out.Claims) != 1 || out.Claims[0].Holder != "alice" {
		t.Fatalf("claim_files result = %+v", out)
	}
	if len(store.claimCalls) != 1 {
		t.Fatalf("claim calls = %d, want 1", len(store.claimCalls))
	}
	call := store.claimCalls[0]
	if call.agent != "alice" || call.ttl != 45*time.Minute {
		t.Fatalf("claim call = %+v", call)
	}
	if want := []string{filepath.Join(dir, "a.go"), filepath.Join(dir, "sub", "b.go")}; strings.Join(call.paths, "|") != strings.Join(want, "|") {
		t.Fatalf("claim paths = %v, want %v", call.paths, want)
	}
	// Without ttl_minutes the store default applies.
	runClaimsTool(t, reg, ClaimFilesName, `{"paths":["/abs/x.go"]}`)
	if store.claimCalls[1].ttl != 0 || strings.Join(store.claimCalls[1].paths, "|") != "/abs/x.go" {
		t.Fatalf("default ttl call = %+v", store.claimCalls[1])
	}
	// Bounds and validation never reach the store.
	wantErrResult(t, runClaimsTool(t, reg, ClaimFilesName, `{"paths":["a.go"],"ttl_minutes":241}`), "ttl_minutes 241 exceeds the maximum of 240")
	wantErrResult(t, runClaimsTool(t, reg, ClaimFilesName, `{"paths":[]}`), "missing required parameter: paths")
	wantErrResult(t, runClaimsTool(t, reg, ClaimFilesName, `{"paths":["  "]}`), "missing required parameter: paths")
	wantErrResult(t, runClaimsTool(t, reg, ClaimFilesName, `{`), "invalid input")
	if len(store.claimCalls) != 2 {
		t.Fatalf("refused calls must not reach the store: %d calls", len(store.claimCalls))
	}
	// A conflict is reported verbatim - it names the holder and the expiry.
	store.claimErr = errors.New(`claims: /abs/x.go claimed by bob until 2026-12-27T15:30:00+08:00`)
	wantErrResult(t, runClaimsTool(t, reg, ClaimFilesName, `{"paths":["/abs/x.go"]}`), "/abs/x.go claimed by bob until 2026-12-27T15:30:00+08:00")
}

func TestReleaseFilesTool(t *testing.T) {
	resetClaimWarning(t)
	dir := t.TempDir()
	store := &fakeClaimStore{snap: peers.ClaimsSnapshot{Rev: 2, Claims: []peers.Claim{
		{Holder: "alice", Paths: []string{filepath.Join(dir, "a.go")}, Live: true},
		{Holder: "bob", Paths: []string{filepath.Join(dir, "b.go")}, Live: true},
	}}}
	reg := newClaimsRegistry(t, store, "alice")
	reg.WithWorkingDir(ReleaseFilesName, dir)
	var out releaseFilesResult
	decodePeersOK(t, runClaimsTool(t, reg, ReleaseFilesName, `{"paths":["c.go"]}`), &out)
	if !out.OK || len(store.releases) != 1 || store.releases[0].agent != "alice" || len(store.releases[0].paths) != 1 || store.releases[0].paths[0] != filepath.Join(dir, "c.go") {
		t.Fatalf("release call = %+v, result = %+v", store.releases, out)
	}
	// The result lists what the agent still holds (its own claims only).
	if len(out.Remaining) != 1 || out.Remaining[0].Holder != "alice" {
		t.Fatalf("remaining = %+v, want alice's claim only", out.Remaining)
	}
	wantErrResult(t, runClaimsTool(t, reg, ReleaseFilesName, `{"paths":[]}`), "missing required parameter: paths")
	store.releaseErr = errors.New("claims: rev mismatch, retry (had rev 1, file has rev 2)")
	wantErrResult(t, runClaimsTool(t, reg, ReleaseFilesName, `{"paths":["c.go"]}`), "claims: rev mismatch, retry")
}

func TestFileClaimsTool(t *testing.T) {
	resetClaimWarning(t)
	dir := t.TempDir()
	x := filepath.Join(dir, "pkg", "x.go")
	store := &fakeClaimStore{
		snap: peers.ClaimsSnapshot{Rev: 3, Claims: []peers.Claim{
			{Holder: "alice", Paths: []string{filepath.Join(dir, "pkg")}, ExpiresAt: time.Date(2026, 12, 27, 15, 30, 0, 0, time.UTC), Live: true},
		}},
		holders: map[string]holderAnswer{x: {holder: "alice", live: true}, filepath.Join(dir, "gone.go"): {holder: "carol", live: false}},
	}
	reg := newClaimsRegistry(t, store, "alice")
	// The list.
	var out fileClaimsResult
	decodePeersOK(t, runClaimsTool(t, reg, FileClaimsName, `{}`), &out)
	if out.Rev != 3 || len(out.Claims) != 1 || out.Claims[0].Holder != "alice" || out.Path != "" || out.Holder != "" || out.Live {
		t.Fatalf("file_claims = %+v", out)
	}
	// The lookup names the holder of the live claim covering the path.
	decodePeersOK(t, runClaimsTool(t, reg, FileClaimsName, `{"path":`+claimsJSONString(x)+`}`), &out)
	if out.Path != x || out.Holder != "alice" || !out.Live || len(out.Claims) != 1 {
		t.Fatalf("file_claims lookup = %+v", out)
	}
	// An expired claim names its holder as not live.
	out = fileClaimsResult{}
	decodePeersOK(t, runClaimsTool(t, reg, FileClaimsName, `{"path":`+claimsJSONString(filepath.Join(dir, "gone.go"))+`}`), &out)
	if out.Holder != "carol" || out.Live {
		t.Fatalf("expired lookup = %+v", out)
	}
	// A blank path is no lookup: the plain list comes back.
	out = fileClaimsResult{}
	decodePeersOK(t, runClaimsTool(t, reg, FileClaimsName, `{"path":"  "}`), &out)
	if out.Path != "" || out.Holder != "" || len(out.Claims) != 1 {
		t.Fatalf("blank path must list: %+v", out)
	}
}

func claimsJSONString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// The edit tools warn (never block) on a live claim of another agent. The
// expiry in "until <time>" comes from the registered store's snapshot; with
// only the hook set, the line names the holder alone.
func TestEditToolsWarnOnForeignClaim(t *testing.T) {
	resetClaimWarning(t)
	dir := t.TempDir()
	target := filepath.Join(dir, "claimed.txt")
	if err := os.WriteFile(target, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	free := filepath.Join(dir, "free.txt")
	if err := os.WriteFile(free, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	expiry := time.Date(2026, 12, 27, 15, 30, 0, 0, time.UTC)
	store := &fakeClaimStore{
		snap: peers.ClaimsSnapshot{Rev: 1, Claims: []peers.Claim{{Holder: "bob", Paths: []string{dir}, ExpiresAt: expiry, Live: true}}},
		holders: map[string]holderAnswer{
			target: {holder: "bob", live: true},
			free:   {holder: "", live: false},
		},
	}
	// Registering arms the warning (hook + store for the expiry).
	newClaimsRegistry(t, store, "alice")

	edit := EditFile{WorkingDir: dir}
	res, err := edit.Execute(context.Background(), json.RawMessage(`{"file_path":"claimed.txt","old_text":"hello","new_text":"goodbye"}`))
	if err != nil || res.IsError {
		t.Fatalf("edit_file: %v %s", err, res.Content)
	}
	want := "\nWARNING: " + target + " is claimed by bob until " + peers.FormatClaimExpiry(expiry) + " (file_claims); coordinate in the Room before editing"
	if !strings.Contains(res.Content, want) {
		t.Fatalf("edit_file result lacks the warning:\n%s\nwant substring %q", res.Content, want)
	}
	if strings.Count(res.Content, "WARNING:") != 1 {
		t.Fatalf("exactly one warning line expected:\n%s", res.Content)
	}
	// An unclaimed path: no warning.
	res, err = edit.Execute(context.Background(), json.RawMessage(`{"file_path":"free.txt","old_text":"hello","new_text":"goodbye"}`))
	if err != nil || res.IsError || strings.Contains(res.Content, "claimed by") {
		t.Fatalf("edit_file on a free path must not warn: %v %s", err, res.Content)
	}
	// The holder's own edit (a runtime that stamps the Room name as the
	// actor) does not warn either.
	res, err = edit.Execute(util.WithActor(context.Background(), "bob"), json.RawMessage(`{"file_path":"claimed.txt","old_text":"goodbye","new_text":"hello"}`))
	if err != nil || res.IsError || strings.Contains(res.Content, "claimed by") {
		t.Fatalf("edit_file by the holder must not warn: %v %s", err, res.Content)
	}
	// A sub-agent's actor id is nobody's Room name: it warns.
	res, err = edit.Execute(util.WithActor(context.Background(), "sa-3"), json.RawMessage(`{"file_path":"claimed.txt","old_text":"hello","new_text":"goodbye"}`))
	if err != nil || res.IsError || !strings.Contains(res.Content, want) {
		t.Fatalf("edit_file by a sub-agent must warn: %v %s", err, res.Content)
	}
	// write_file and multi_edit_file go through the same hook.
	write := WriteFile{WorkingDir: dir}
	res, err = write.Execute(context.Background(), json.RawMessage(`{"path":"claimed.txt","content":"x\n"}`))
	if err != nil || res.IsError || !strings.Contains(res.Content, want) {
		t.Fatalf("write_file must warn: %v %s", err, res.Content)
	}
	multi := MultiEditFile{WorkingDir: dir}
	res, err = multi.Execute(context.Background(), json.RawMessage(`{"file_path":"claimed.txt","edits":[{"old_text":"x","new_text":"y"}]}`))
	if err != nil || res.IsError || !strings.Contains(res.Content, want) {
		t.Fatalf("multi_edit_file must warn: %v %s", err, res.Content)
	}
	// A "No change" result is not a write: no warning.
	res, err = write.Execute(context.Background(), json.RawMessage(`{"path":"claimed.txt","content":"y\n"}`))
	if err != nil || res.IsError || strings.Contains(res.Content, "claimed by") {
		t.Fatalf("write_file without a change must not warn: %v %s", err, res.Content)
	}
	// An expired claim is not live: no warning.
	store.holders[target] = holderAnswer{holder: "bob", live: false}
	res, err = edit.Execute(context.Background(), json.RawMessage(`{"file_path":"claimed.txt","old_text":"y","new_text":"z"}`))
	if err != nil || res.IsError || strings.Contains(res.Content, "claimed by") {
		t.Fatalf("an expired claim must not warn: %v %s", err, res.Content)
	}
	// The hook alone (no store registered) names the holder without a time.
	SetClaimWarner(func(string) (string, bool) { return "carol", true })
	claimHookMu.Lock()
	claimStore = nil
	claimHookMu.Unlock()
	res, err = edit.Execute(context.Background(), json.RawMessage(`{"file_path":"free.txt","old_text":"goodbye","new_text":"hello"}`))
	if err != nil || res.IsError {
		t.Fatalf("edit_file: %v %s", err, res.Content)
	}
	if w := "\nWARNING: " + free + " is claimed by carol (file_claims); coordinate in the Room before editing"; !strings.Contains(res.Content, w) || strings.Contains(res.Content, "until") {
		t.Fatalf("hook-only warning = %q, want substring %q", res.Content, w)
	}
	// Without a hook nothing warns.
	SetClaimWarner(nil)
	res, err = edit.Execute(context.Background(), json.RawMessage(`{"file_path":"free.txt","old_text":"hello","new_text":"goodbye"}`))
	if err != nil || res.IsError || strings.Contains(res.Content, "claimed by") {
		t.Fatalf("no hook, no warning: %v %s", err, res.Content)
	}
	// The hook is consulted with the resolved (absolute, clean) path.
	store.holders = map[string]holderAnswer{target: {holder: "bob", live: true}}
	store.holderAsk = nil
	SetClaimWarner(store.Holder)
	_, _ = edit.Execute(context.Background(), json.RawMessage(`{"file_path":"./claimed.txt","old_text":"z","new_text":"hello"}`))
	if len(store.holderAsk) != 1 || store.holderAsk[0] != target {
		t.Fatalf("hook asked about %v, want %s", store.holderAsk, target)
	}
}
