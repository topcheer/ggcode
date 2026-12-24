package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"

	"github.com/topcheer/ggcode/internal/checkpoint"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/sessionidx"
)

type ToolProgressKey struct{}

// ToolProgressFunc streams a tool's partial output while it runs. output is
// a short tail WINDOW of the output so far (run_command emits at most the
// last 5 lines, at most every 300 ms), never the whole stream.
type ToolProgressFunc func(toolID, toolName, output string)

// ToolProgressLinesKey carries ToolProgressLinesFunc; absent means the
// consumer does not read line counts (nil func, no cost).
type ToolProgressLinesKey struct{}

// ToolProgressLinesFunc reports the cumulative number of output lines a
// streaming producer has written so far. The text window cannot carry it -
// a 5-line window holds at most 4 newlines however long the stream - so a
// producer that windows its output calls this right after the matching
// ToolProgressFunc emit, with the same toolID ("" = the current call). A
// consumer that shows "N lines since X" uses it instead of counting the
// window.
//
// Counting rule, per producer path: the streaming writer (cmd.Run() without a
// JobManager) counts '\n' bytes only - no CR normalization, and a final
// partial line is not counted; the job path (every production registry:
// run_command's streamJobOutput and wait_command) reports job.TotalLines, which
// normalizes CR/CRLF and counts the final partial line. Both are cumulative
// for the whole stream (stdout + stderr share one counter).
type ToolProgressLinesFunc func(toolID string, lines int)

type Result struct {
	Content             string             `json:"content"`
	IsError             bool               `json:"is_error"`
	Images              []ResultImage      `json:"images,omitempty"`
	SuggestedWorkingDir string             `json:"suggested_working_dir,omitempty"`
	FollowUpMessages    []provider.Message `json:"follow_up_messages,omitempty"`
	// HaltAgent (#5520): a successful result carrying this flag terminates
	// the main agent loop immediately after the result is recorded - no
	// further tool calls in the batch, no further turns. Reserved for tools
	// that hand the session over out-of-band (restart: the durable resume
	// nudge is already armed, so any further turn is wasted work). Ignored
	// on IsError results.
	HaltAgent bool `json:"halt_agent,omitempty"`
}

type ResultImage struct {
	MIME       string `json:"mime"`
	Base64     string `json:"base64"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	SourcePath string `json:"source_path"`
	// NoFit keeps the image exactly as produced on its way to the model: the
	// result text carries coordinates in this image's pixel space (desktop
	// observation shots are 1:1 with logical points, "Elements (IMAGE
	// coordinates)"), so the model-bound downscale would desync every click.
	// The tool-result choke point (chat_tool_loop) leaves such images alone.
	NoFit bool `json:"no_fit,omitempty"`
}

type Tool interface {
	Name() string

	Description() string

	Parameters() json.RawMessage

	Execute(ctx context.Context, input json.RawMessage) (Result, error)
}

type Closer interface {
	Close() error
}

type ToolMeta struct {
	CostEstimate float64 `json:"cost_estimate,omitempty"`

	RateLimitRPS float64 `json:"rate_limit_rps,omitempty"`

	RetryPolicy string `json:"retry_policy,omitempty"`

	MaxRetries int `json:"max_retries,omitempty"`
}

type MetaProvider interface {
	ToolMeta() ToolMeta
}

type SandboxSafe interface {
	SandboxSafe() bool
}

// ArgumentNormalizer is an optional Tool interface for a tool that tolerates
// key aliases in its arguments - the edit tools, which accept oldText / newText
// and Anthropic's old_string / new_string for old_text / new_text (#6195).
//
// The agent calls NormalizeArguments ONCE on the raw tool-call arguments when
// the call is admitted, before anything else reads them: the permission
// policy, the approval preview, the required-parameter validation and the
// file-change simulation all run ahead of Execute and decode the schema's
// canonical keys only, so a decoder-level rewrite alone never reached them.
// The tool's Execute normalizes again as defense in depth; the rewrite is
// idempotent and leaves the alias keys in place. Opt-in keeps every other
// tool's bytes untouched: a tool whose real parameter is named old_string
// (an MCP server's, say) must not gain an old_text key it never asked for.
type ArgumentNormalizer interface {
	NormalizeArguments(raw json.RawMessage) json.RawMessage
}

type Registry struct {
	tools map[string]Tool
	// parent is the registry a scope falls back to for the names it does not
	// hold itself (see NewScope); nil for a top-level registry.
	parent       *Registry
	codeIndex    *CodeIndexManager
	jobManager   *CommandJobManager
	descAugment  func(toolName string) string
	sessionIndex *sessionidx.Manager
	checkpoints  *checkpoint.Manager
	mu           sync.RWMutex
	// gen counts registrations and removals. A reader that caches a view of
	// the tool list compares it with Generation to know whether the view is
	// still current: an MCP server can be hot-loaded into a running agent.
	gen uint64
}

func NewRegistry() *Registry {
	return &Registry{tools: make(map[string]Tool)}
}

// NewScope returns a registry scoped to r. A name is looked up in the scope
// first and in r otherwise: a tool registered in the scope replaces r's tool
// of that name for users of the scope, while everything else r holds stays
// visible - including tools registered in r after the scope was made, and a
// tool of r that the scope removed again. A scope is how one session gets
// tools of its own on top of the process-wide set (its MCP servers, tools
// bound to its agent) without other sessions seeing them.
func (r *Registry) NewScope() *Registry {
	return &Registry{tools: make(map[string]Tool), parent: r}
}

func (r *Registry) CodeIndex() *CodeIndexManager {
	r.mu.RLock()
	c, parent := r.codeIndex, r.parent
	r.mu.RUnlock()
	if c == nil && parent != nil {
		return parent.CodeIndex()
	}
	return c
}

func (r *Registry) JobManager() *CommandJobManager {
	r.mu.RLock()
	j, parent := r.jobManager, r.parent
	r.mu.RUnlock()
	if j == nil && parent != nil {
		return parent.JobManager()
	}
	return j
}

// SessionIndex returns the session-recall index manager (nil until set).
func (r *Registry) SessionIndex() *sessionidx.Manager {
	r.mu.RLock()
	m, parent := r.sessionIndex, r.parent
	r.mu.RUnlock()
	if m == nil && parent != nil {
		return parent.SessionIndex()
	}
	return m
}

// SetSessionIndex attaches the session-recall index manager.
func (r *Registry) SetSessionIndex(m *sessionidx.Manager) {
	r.mu.Lock()
	r.sessionIndex = m
	r.mu.Unlock()
}

// Checkpoints returns the checkpoint provenance manager (nil until set).
func (r *Registry) Checkpoints() *checkpoint.Manager {
	r.mu.RLock()
	m, parent := r.checkpoints, r.parent
	r.mu.RUnlock()
	if m == nil && parent != nil {
		return parent.Checkpoints()
	}
	return m
}

// SetCheckpoints attaches the checkpoint provenance manager so provenance
// tools (why) can resolve edit intents lazily at call time.
func (r *Registry) SetCheckpoints(m *checkpoint.Manager) {
	r.mu.Lock()
	r.checkpoints = m
	r.mu.Unlock()
}

// Register adds t under its name. The name must be free in this registry: in
// a scope that means it may replace the parent's tool of the same name, which
// the scope's users then see instead of the original.
func (r *Registry) Register(t Tool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.tools[t.Name()]; exists {
		return fmt.Errorf("tool %q already registered", t.Name())
	}
	r.tools[t.Name()] = t
	r.gen++
	return nil
}

// Generation reports how many registrations and removals were made in this
// registry and in the ones it inherits from (see NewScope). A view of the
// tool list built at one generation is stale at a higher one.
func (r *Registry) Generation() uint64 {
	r.mu.RLock()
	gen, parent := r.gen, r.parent
	r.mu.RUnlock()
	if parent != nil {
		gen += parent.Generation()
	}
	return gen
}

// Get returns the tool of that name: the one registered here, else the one
// this registry's parent holds (see NewScope).
func (r *Registry) Get(name string) (Tool, bool) {
	r.mu.RLock()
	t, ok := r.tools[name]
	parent := r.parent
	r.mu.RUnlock()
	if ok || parent == nil {
		return t, ok
	}
	return parent.Get(name)
}

// WithWorkingDir returns the tool of that name with its WorkingDir field -
// when it has one - set to dir, so the tool resolves relative paths against
// the caller's current tree (after enter_worktree, say) instead of the one
// that was current at registration. nil when no tool of that name exists.
//
// A value-type registration hands out a copy on every Get, and a field of a
// copy cannot be set through the Tool interface: the agent's per-call rebind
// was a silent no-op for the many tools registered by value (write_file,
// edit_file, grep, glob, ...), so after a worktree switch their relative
// paths still landed in the old tree. Such a copy is updated and stored
// under the name here, where later lookups (and Clone) pick it up; a scope
// shadows its parent's tool with it, as any scope registration does. A
// pointer registration is updated in place. A tool without a WorkingDir
// field is returned unchanged.
func (r *Registry) WithWorkingDir(name, dir string) Tool {
	t, ok := r.Get(name)
	if !ok {
		return nil
	}
	v := reflect.ValueOf(t)
	switch v.Kind() {
	case reflect.Ptr:
		if !v.IsNil() && v.Elem().Kind() == reflect.Struct {
			setWorkingDirField(v.Elem(), dir)
		}
		return t
	case reflect.Struct:
		cp := reflect.New(v.Type()).Elem()
		cp.Set(v)
		if !setWorkingDirField(cp, dir) {
			return t
		}
		updated, _ := cp.Interface().(Tool)
		if updated == nil {
			return t
		}
		r.mu.Lock()
		r.tools[name] = updated
		r.mu.Unlock()
		return updated
	}
	return t
}

// setWorkingDirField sets the exported WorkingDir string field of v, a
// settable struct value, and reports whether there was one to set.
func setWorkingDirField(v reflect.Value, dir string) bool {
	f := v.FieldByName("WorkingDir")
	if !f.IsValid() || !f.CanSet() || f.Kind() != reflect.String {
		return false
	}
	f.SetString(dir)
	return true
}

// Unregister removes the tool of that name from this registry and reports
// whether it held one. In a scope it is the scope's own tool that goes; the
// parent's tool of that name, if any, is visible again afterwards.
func (r *Registry) Unregister(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.tools[name]; !ok {
		return false
	}
	delete(r.tools, name)
	r.gen++
	return true
}

// List is every tool visible here, sorted by name: the registry's own tools
// followed by those it inherits from its parent that it does not override.
func (r *Registry) List() []Tool {
	r.mu.RLock()
	out := make([]Tool, 0, len(r.tools))
	for _, t := range r.tools {
		out = append(out, t)
	}
	parent := r.parent
	r.mu.RUnlock()
	if parent != nil {
		own := make(map[string]struct{}, len(out))
		for _, t := range out {
			own[t.Name()] = struct{}{}
		}
		for _, t := range parent.List() {
			if _, overridden := own[t.Name()]; !overridden {
				out = append(out, t)
			}
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out
}

func (r *Registry) CloseAll() []error {
	r.mu.RLock()
	tools := make([]Tool, 0, len(r.tools))
	for _, t := range r.tools {
		tools = append(tools, t)
	}
	r.mu.RUnlock()

	var errs []error
	for _, t := range tools {
		if c, ok := t.(Closer); ok {
			if err := c.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close %s: %w", t.Name(), err))
			}
		}
	}
	return errs
}

func (r *Registry) SetDescriptionAugmenter(fn func(toolName string) string) {
	r.mu.Lock()
	r.descAugment = fn
	r.mu.Unlock()
}

// descriptionAugmenter is the description augmenter in effect here: the
// registry's own, else the one inherited from its parent.
func (r *Registry) descriptionAugmenter() func(toolName string) string {
	r.mu.RLock()
	augment, parent := r.descAugment, r.parent
	r.mu.RUnlock()
	if augment == nil && parent != nil {
		return parent.descriptionAugmenter()
	}
	return augment
}

func (r *Registry) ToDefinitions() []provider.ToolDefinition {
	augment := r.descriptionAugmenter()
	tools := r.List()
	defs := make([]provider.ToolDefinition, 0, len(tools))
	for _, t := range tools {
		if ac, ok := t.(AvailabilityChecker); ok && !ac.Available() {
			continue
		}
		desc := t.Description()
		if augment != nil {
			if extra := augment(t.Name()); extra != "" {
				desc = desc + extra
			}
		}
		defs = append(defs, provider.ToolDefinition{
			Name:        t.Name(),
			Description: desc,

			Parameters: injectArgRationaleSchema(t.Name(), t.Parameters()),
		})
	}
	return defs
}

type AvailabilityChecker interface {
	Available() bool
}

func (r *Registry) ToolNames() []string {
	tools := r.List()
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.Name()
	}
	return names
}

func (r *Registry) GetMeta(name string) (ToolMeta, bool) {
	if t, ok := r.Get(name); ok {
		if mp, ok := t.(MetaProvider); ok {
			return mp.ToolMeta(), true
		}
	}
	return ToolMeta{}, false
}

type Cloner interface {
	Clone() Tool
}

// Clone is a standalone copy of everything visible in this registry at call
// time: own tools and inherited ones alike. Tools that implement Cloner are
// cloned, the rest are shared. The copy has no parent, so later changes to
// this registry do not reach it.
func (r *Registry) Clone() *Registry {
	tools := r.List()
	r.mu.RLock()
	codeIndex, descAugment := r.codeIndex, r.descAugment
	r.mu.RUnlock()
	newReg := &Registry{tools: make(map[string]Tool, len(tools)), codeIndex: codeIndex, descAugment: descAugment}
	for _, t := range tools {
		if c, ok := t.(Cloner); ok {
			newReg.tools[t.Name()] = c.Clone()
		} else {
			newReg.tools[t.Name()] = t
		}
	}
	return newReg
}

func CheckRequired(fields ...string) string {
	var missing []string
	for i := 0; i+1 < len(fields); i += 2 {
		name := fields[i]
		value := fields[i+1]
		if strings.TrimSpace(value) == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return ""
	}
	if len(missing) == 1 {
		return fmt.Sprintf("missing required parameter: %s", missing[0])
	}
	return fmt.Sprintf("missing required parameters: %s", strings.Join(missing, ", "))
}
