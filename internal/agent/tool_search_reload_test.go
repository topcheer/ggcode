package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

const hotLoadedTool = "mcp__blender__get_scene_info"

// hotLoadTool stands in for the MCP hot reloader: executing it registers one
// more deferred MCP tool, the way a server connecting mid-run does.
type hotLoadTool struct {
	reg  *tool.Registry
	name string
}

func (h *hotLoadTool) Name() string { return "hot_load" }
func (h *hotLoadTool) Description() string {
	return "register another MCP tool, as the hot reloader does"
}
func (h *hotLoadTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (h *hotLoadTool) Execute(_ context.Context, _ json.RawMessage) (tool.Result, error) {
	if err := h.reg.Register(&fakeMCPTool{name: h.name, desc: "get scene info from Blender"}); err != nil {
		return tool.Result{Content: err.Error(), IsError: true}, nil
	}
	return tool.Result{Content: "registered " + h.name}, nil
}

// hotLoadRegistry holds the usual deferred mount plus the hot-load stand-in.
func hotLoadRegistry(t *testing.T) *tool.Registry {
	t.Helper()
	reg := tool.NewRegistry()
	for i := 0; i < toolSearchThreshold; i++ {
		if err := reg.Register(&fakeMCPTool{name: fmt.Sprintf("mcp__srv__tool_%02d", i)}); err != nil {
			t.Fatalf("register fake tool: %v", err)
		}
	}
	if err := reg.Register(&hotLoadTool{reg: reg, name: hotLoadedTool}); err != nil {
		t.Fatalf("register hot load tool: %v", err)
	}
	return reg
}

// script is one model reply: a tool call or a line of text, then done.
func script(call *provider.ToolCallDelta, text string) []provider.StreamEvent {
	if call != nil {
		return []provider.StreamEvent{
			{Type: provider.StreamEventToolCallDone, Tool: *call},
			{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 10, OutputTokens: 1}},
		}
	}
	return []provider.StreamEvent{
		{Type: provider.StreamEventText, Text: text},
		{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 10, OutputTokens: 1}},
	}
}

func call(id, name, args string) *provider.ToolCallDelta {
	return &provider.ToolCallDelta{ID: id, Name: name, Arguments: json.RawMessage(args)}
}

// A server registered while a run is in flight is hot-loaded into the
// registry. Its tools must be findable in the same run: the deferred index
// follows the registry instead of waiting for the next request.
func TestRunStreamToolSearchFindsServerHotLoadedMidRun(t *testing.T) {
	t.Setenv("GGCODE_TOOL_SEARCH", "")
	reg := hotLoadRegistry(t)
	rec := &toolsRecorder{mockProvider: &mockProvider{
		streamEvents: [][]provider.StreamEvent{
			script(call("c1", "hot_load", `{}`), ""),
			script(call("c2", ToolSearchToolName, `{"query":"blender scene"}`), ""),
			script(call("c3", hotLoadedTool, `{}`), ""),
			script(nil, "done"),
		},
	}}
	a := NewAgent(rec, reg, "", 8)

	results := map[string]provider.StreamEvent{}
	err := a.RunStream(context.Background(), "use the server that is being hot-loaded", func(ev provider.StreamEvent) {
		if ev.Type == provider.StreamEventToolResult {
			results[ev.Tool.Name] = ev
		}
	})
	if err != nil {
		t.Fatalf("RunStream() error = %v", err)
	}

	search := results[ToolSearchToolName]
	if search.Tool.Name == "" {
		t.Fatal("tool_search was not executed")
	}
	if search.IsError || !strings.Contains(search.Result, hotLoadedTool) {
		t.Fatalf("tool_search must find the hot-loaded server in the same run, got: %s", search.Result)
	}
	if ran := results[hotLoadedTool]; ran.Tool.Name == "" || ran.IsError {
		t.Fatalf("the hot-loaded tool must run once found: %+v", ran)
	}

	calls := rec.mainCalls()
	if len(calls) < 4 {
		t.Fatalf("expected at least 4 model calls, got %d", len(calls))
	}
	if hasDef(calls[0], hotLoadedTool) || strings.Contains(toolSearchDescription(calls[0]), "blender") {
		t.Fatalf("the server is not loaded yet on the first call: %v", defNames(calls[0]))
	}
	if d := toolSearchDescription(calls[1]); !strings.Contains(d, "blender (1)") {
		t.Fatalf("the call after the reload must offer the new server in tool_search, got: %q", d)
	}
	for i := 2; i < len(calls); i++ {
		if !hasDef(calls[i], hotLoadedTool) {
			t.Fatalf("call %d must carry the activated schema %s: %v", i+1, hotLoadedTool, defNames(calls[i]))
		}
	}
}

// Calling the new server's tool by its full name, without a search first,
// gets its schema onto the next request too.
func TestRunStreamHotLoadedToolCalledByNameGetsItsSchema(t *testing.T) {
	t.Setenv("GGCODE_TOOL_SEARCH", "")
	reg := hotLoadRegistry(t)
	rec := &toolsRecorder{mockProvider: &mockProvider{
		streamEvents: [][]provider.StreamEvent{
			script(call("c1", "hot_load", `{}`), ""),
			script(call("c2", hotLoadedTool, `{}`), ""),
			script(nil, "done"),
		},
	}}
	a := NewAgent(rec, reg, "", 6)
	if err := a.RunStream(context.Background(), "call it by name", func(provider.StreamEvent) {}); err != nil {
		t.Fatalf("RunStream() error = %v", err)
	}
	calls := rec.mainCalls()
	if len(calls) < 3 {
		t.Fatalf("expected at least 3 model calls, got %d", len(calls))
	}
	if hasDef(calls[1], hotLoadedTool) {
		t.Fatalf("the schema cannot be known before the call: %v", defNames(calls[1]))
	}
	if !hasDef(calls[2], hotLoadedTool) {
		t.Fatalf("a tool called by name gets its schema on the next call: %v", defNames(calls[2]))
	}
}

// /tools reads the index between requests; a server hot-loaded in between
// must show up there too, and a removed one must drop out.
func TestToolSearchStatusFollowsRegistry(t *testing.T) {
	t.Setenv("GGCODE_TOOL_SEARCH", "")
	a, reg := newToolSearchTestAgent(t, toolSearchThreshold)

	_, deferred, _, servers := a.ToolSearchStatus()
	if deferred != toolSearchThreshold || !strings.Contains(servers, "srv (") || strings.Contains(servers, "blender") {
		t.Fatalf("status before the reload = (%d, %q)", deferred, servers)
	}
	if err := reg.Register(&fakeMCPTool{name: hotLoadedTool, desc: "get scene info from Blender"}); err != nil {
		t.Fatalf("register: %v", err)
	}
	enabled, deferred, _, servers := a.ToolSearchStatus()
	if !enabled || deferred != toolSearchThreshold+1 || !strings.Contains(servers, "blender (1)") {
		t.Fatalf("status after the reload = (%v, %d, %q)", enabled, deferred, servers)
	}
	if !reg.Unregister(hotLoadedTool) {
		t.Fatal("unregister failed")
	}
	_, deferred, _, servers = a.ToolSearchStatus()
	if deferred != toolSearchThreshold || strings.Contains(servers, "blender") {
		t.Fatalf("status after the removal = (%d, %q)", deferred, servers)
	}
}

// The loop asks for the definitions to send whenever the index is rebuilt,
// so tools registered mid-run reach the model in the same run.
func TestSyncToolSearchReturnsCurrentDefinitions(t *testing.T) {
	t.Setenv("GGCODE_TOOL_SEARCH", "")
	a, reg := newToolSearchTestAgent(t, toolSearchThreshold)
	before := reg.ToDefinitions()

	if got := a.syncToolSearch(before); len(got) != len(before) {
		t.Fatalf("nothing changed, want the given definitions back, got %d", len(got))
	}
	if err := reg.Register(&fakeMCPTool{name: hotLoadedTool}); err != nil {
		t.Fatalf("register: %v", err)
	}
	got := a.syncToolSearch(before)
	if !hasDef(got, hotLoadedTool) || len(got) != len(before)+1 {
		t.Fatalf("want the current definitions after the reload, got %d", len(got))
	}
	if again := a.syncToolSearch(before); len(again) != len(before)+1 || !hasDef(again, hotLoadedTool) {
		t.Fatalf("a dispatch or a status query can rebuild before the loop gets there: handed the loop's older slice, want the snapshot the index holds, got %d", len(again))
	}
}

// A rebuild that another caller already overtook must not move the index
// backwards: the registry generation only grows.
func TestToolSearchRefreshIgnoresOlderSnapshot(t *testing.T) {
	t.Setenv("GGCODE_TOOL_SEARCH", "")
	a, reg := newToolSearchTestAgent(t, toolSearchThreshold)
	older := reg.ToDefinitions()
	olderGen := reg.Generation()
	if err := reg.Register(&fakeMCPTool{name: hotLoadedTool, desc: "get scene info from Blender"}); err != nil {
		t.Fatalf("register: %v", err)
	}
	newer := reg.ToDefinitions()
	if !a.toolSearch.refreshAt(newer, reg.Generation()) {
		t.Fatal("a newer snapshot must be stored")
	}
	if a.toolSearch.refreshAt(older, olderGen) {
		t.Fatal("an older snapshot must be refused")
	}
	enabled, deferred, _, servers := a.ToolSearchStatus()
	if !enabled || deferred != toolSearchThreshold+1 || !strings.Contains(servers, "blender") {
		t.Fatalf("the index moved backwards: (%v, %d, %q)", enabled, deferred, servers)
	}
}

// serverSearchRecorder is a provider whose server-side tool search takes over
// from the client meta-tool.
type serverSearchRecorder struct {
	*toolsRecorder
}

func (s *serverSearchRecorder) ServerToolSearchActive() bool { return true }

// noopTool gives the model a tool to call that changes nothing.
type noopTool struct{}

func (noopTool) Name() string                { return "noop" }
func (noopTool) Description() string         { return "do nothing" }
func (noopTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (noopTool) Execute(context.Context, json.RawMessage) (tool.Result, error) {
	return tool.Result{Content: "ok"}, nil
}

// With the provider's server-side tool search active the client index is
// off, so the model only sees what the loop sends. A server that connects
// while the model is thinking is in the registry by the time the model's
// tool call is dispatched, and the dispatch rebuilds the index before the
// loop gets there. The next request must still carry the new tool, flagged
// defer_loading like the other MCP tools.
func TestRunStreamServerToolSearchGetsHotLoadedToolsAfterToolCall(t *testing.T) {
	t.Setenv("GGCODE_TOOL_SEARCH", "")
	reg := hotLoadRegistry(t)
	if err := reg.Register(noopTool{}); err != nil {
		t.Fatalf("register noop: %v", err)
	}
	rec := &serverSearchRecorder{toolsRecorder: &toolsRecorder{
		mockProvider: &mockProvider{streamEvents: [][]provider.StreamEvent{
			script(call("c1", "noop", `{}`), ""),
			script(nil, "done"),
		}},
		onCall: func(n int) {
			if n == 0 {
				_ = reg.Register(&fakeMCPTool{name: hotLoadedTool, desc: "get scene info from Blender"})
			}
		},
	}}
	a := NewAgent(rec, reg, "", 6)
	if err := a.RunStream(context.Background(), "use the server that is being hot-loaded", func(provider.StreamEvent) {}); err != nil {
		t.Fatalf("RunStream() error = %v", err)
	}
	calls := rec.mainCalls()
	if len(calls) < 2 {
		t.Fatalf("expected at least 2 model calls, got %d", len(calls))
	}
	if hasDef(calls[0], hotLoadedTool) || hasDef(calls[0], ToolSearchToolName) {
		t.Fatalf("the server is not loaded yet, and the client meta-tool is off: %v", defNames(calls[0]))
	}
	var got *provider.ToolDefinition
	for i := range calls[1] {
		if calls[1][i].Name == hotLoadedTool {
			got = &calls[1][i]
		}
	}
	if got == nil {
		t.Fatalf("the call after the reload must carry the new tool: %v", defNames(calls[1]))
	}
	if !got.DeferLoading {
		t.Fatal("the new tool must reach the model flagged defer_loading")
	}
}

// /tools reads and rebuilds the index from the UI goroutine while a run is
// in flight. Meant to run under -race.
func TestRunStreamToolSearchStatusConcurrentWithRun(t *testing.T) {
	t.Setenv("GGCODE_TOOL_SEARCH", "")
	reg := hotLoadRegistry(t)
	rec := &toolsRecorder{mockProvider: &mockProvider{
		streamEvents: [][]provider.StreamEvent{
			script(call("c1", "hot_load", `{}`), ""),
			script(call("c2", ToolSearchToolName, `{"query":"blender scene"}`), ""),
			script(nil, "done"),
		},
	}}
	a := NewAgent(rec, reg, "", 8)
	a.ToolSearchStatus()

	done := make(chan error, 1)
	go func() {
		done <- a.RunStream(context.Background(), "use the server that is being hot-loaded", func(provider.StreamEvent) {})
	}()
	queries := 0
	running := true
	for running {
		select {
		case err := <-done:
			running = false
			if err != nil {
				t.Fatalf("RunStream() error = %v", err)
			}
		default:
			if _, deferred, _, _ := a.ToolSearchStatus(); deferred > 0 {
				queries++
			}
		}
	}
	if queries == 0 {
		t.Fatal("the status was never queried during the run, so nothing raced")
	}
}

// A state handed to the provider's server-side tool search is rebuilt when
// the registry changes, and stays off; a new request decides the handoff
// again.
func TestToolSearchRefreshKeepsServerSideHandoff(t *testing.T) {
	a, reg := newToolSearchTestAgent(t, toolSearchThreshold)
	a.toolSearch.disable()
	if err := reg.Register(&fakeMCPTool{name: hotLoadedTool}); err != nil {
		t.Fatalf("register: %v", err)
	}
	if enabled, _, _, _ := a.ToolSearchStatus(); enabled {
		t.Fatal("a rebuild must not turn a handed-off index back on")
	}
	a.toolSearch.mu.Lock()
	_, known := a.toolSearch.deferred[hotLoadedTool]
	a.toolSearch.mu.Unlock()
	if !known {
		t.Fatal("a handed-off index must still follow the registry")
	}
	a.toolSearch.initAt(reg.ToDefinitions(), reg.Generation())
	if !a.toolSearch.enabled {
		t.Fatal("a new request re-enables the client tool search")
	}
}

// toolsRecorder remembers the tool definitions sent with each model call.
type toolsRecorder struct {
	*mockProvider
	// onCall, when set, runs at the start of model call n. It stands in for
	// whatever happens while the model thinks, such as a server connecting.
	onCall func(n int)

	mu    sync.Mutex
	calls [][]provider.ToolDefinition
}

func (r *toolsRecorder) ChatStream(ctx context.Context, messages []provider.Message, defs []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	r.mu.Lock()
	call := len(r.calls)
	r.calls = append(r.calls, append([]provider.ToolDefinition(nil), defs...))
	r.mu.Unlock()
	if r.onCall != nil {
		r.onCall(call)
	}
	return r.mockProvider.ChatStream(ctx, messages, defs)
}

// mainCalls lists the calls that carried the registry's tools, in order.
func (r *toolsRecorder) mainCalls() [][]provider.ToolDefinition {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out [][]provider.ToolDefinition
	for _, defs := range r.calls {
		if hasDef(defs, "hot_load") {
			out = append(out, defs)
		}
	}
	return out
}

func hasDef(defs []provider.ToolDefinition, name string) bool {
	for _, d := range defs {
		if d.Name == name {
			return true
		}
	}
	return false
}

func toolSearchDescription(defs []provider.ToolDefinition) string {
	for _, d := range defs {
		if d.Name == ToolSearchToolName {
			return d.Description
		}
	}
	return ""
}

// An ACP session runs on a scope of the process registry. A server
// hot-loaded into the process registry must be searchable in that session's
// running request too, so a scope's generation follows its parent's.
func TestRunStreamToolSearchFindsServerHotLoadedIntoParentRegistry(t *testing.T) {
	t.Setenv("GGCODE_TOOL_SEARCH", "")
	process := tool.NewRegistry()
	for i := 0; i < toolSearchThreshold; i++ {
		if err := process.Register(&fakeMCPTool{name: fmt.Sprintf("mcp__srv__tool_%02d", i)}); err != nil {
			t.Fatalf("register fake tool: %v", err)
		}
	}
	scope := process.NewScope()
	if err := scope.Register(&hotLoadTool{reg: process, name: hotLoadedTool}); err != nil {
		t.Fatalf("register hot load tool: %v", err)
	}
	rec := &toolsRecorder{mockProvider: &mockProvider{
		streamEvents: [][]provider.StreamEvent{
			script(call("c1", "hot_load", `{}`), ""),
			script(call("c2", ToolSearchToolName, `{"query":"blender scene"}`), ""),
			script(nil, "done"),
		},
	}}
	a := NewAgent(rec, scope, "", 8)

	results := map[string]provider.StreamEvent{}
	err := a.RunStream(context.Background(), "use the server that is being hot-loaded", func(ev provider.StreamEvent) {
		if ev.Type == provider.StreamEventToolResult {
			results[ev.Tool.Name] = ev
		}
	})
	if err != nil {
		t.Fatalf("RunStream() error = %v", err)
	}
	search := results[ToolSearchToolName]
	if search.Tool.Name == "" || search.IsError || !strings.Contains(search.Result, hotLoadedTool) {
		t.Fatalf("tool_search must find a server hot-loaded into the parent registry, got: %s", search.Result)
	}
}
