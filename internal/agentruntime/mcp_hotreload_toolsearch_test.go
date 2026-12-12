package agentruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/mcp"
	"github.com/topcheer/ggcode/internal/plugin"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// newReloadMCPServer serves a streamable-HTTP MCP endpoint with n tools named
// prefix_NN.
func newReloadMCPServer(t *testing.T, prefix string, n int) *httptest.Server {
	t.Helper()
	var defs []string
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("%s_%02d", prefix, i)
		defs = append(defs, fmt.Sprintf(`{"name":%q,"description":%q,"inputSchema":{"type":"object"}}`, name, name+" of "+prefix))
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req mcp.Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			writeReloadEcho(w, req.ID, `{"protocolVersion":"2025-11-25","capabilities":{"tools":{"listChanged":true}},"serverInfo":{"name":"mock","version":"1.0.0"}}`)
		case "notifications/initialized":
			w.WriteHeader(http.StatusNoContent)
		case "tools/list":
			writeReloadEcho(w, req.ID, `{"tools":[`+strings.Join(defs, ",")+`]}`)
		case "prompts/list":
			writeReloadEcho(w, req.ID, `{"prompts":[]}`)
		case "resources/list":
			writeReloadEcho(w, req.ID, `{"resources":[]}`)
		default:
			echo, _ := json.Marshal(map[string]interface{}{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]interface{}{"code": -32601, "message": "Method not found"},
			})
			_, _ = w.Write(echo)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func writeReloadEcho(w http.ResponseWriter, id *mcp.ID, result string) {
	resp, err := json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      *mcp.ID         `json:"id"`
		Result  json.RawMessage `json:"result"`
	}{
		JSONRPC: "2.0",
		ID:      id,
		Result:  json.RawMessage(result),
	})
	if err != nil {
		return
	}
	_, _ = w.Write(resp)
}

// reloadScriptProvider answers each model call with the next scripted reply.
// Its first call reports that the request is in flight and then waits for the
// gate, the way a real model keeps working while a new server is connecting.
type reloadScriptProvider struct {
	script  [][]provider.StreamEvent
	entered chan struct{}
	gate    <-chan struct{}

	mu    sync.Mutex
	calls [][]provider.ToolDefinition
}

func (p *reloadScriptProvider) Name() string { return "reload-script" }

// sent returns the tool definitions given to the model on call i.
func (p *reloadScriptProvider) sent(i int) []provider.ToolDefinition {
	p.mu.Lock()
	defer p.mu.Unlock()
	if i >= len(p.calls) {
		return nil
	}
	return append([]provider.ToolDefinition(nil), p.calls[i]...)
}

func (p *reloadScriptProvider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return &provider.ChatResponse{Message: provider.Message{
		Role:    "assistant",
		Content: []provider.ContentBlock{provider.TextBlock("ok")},
	}}, nil
}

func (p *reloadScriptProvider) CountTokens(context.Context, []provider.Message) (int, error) {
	return 1, nil
}

func (p *reloadScriptProvider) ChatStream(ctx context.Context, messages []provider.Message, defs []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	p.mu.Lock()
	call := len(p.calls)
	p.calls = append(p.calls, append([]provider.ToolDefinition(nil), defs...))
	if call >= len(p.script) {
		p.mu.Unlock()
		return nil, fmt.Errorf("script exhausted after %d calls", call)
	}
	events := p.script[call]
	p.mu.Unlock()

	if call == 0 {
		close(p.entered)
		select {
		case <-p.gate:
		case <-time.After(20 * time.Second):
			return nil, fmt.Errorf("hot reload never registered the new server")
		}
	}
	ch := make(chan provider.StreamEvent, len(events))
	for _, ev := range events {
		ch <- ev
	}
	close(ch)
	return ch, nil
}

// A server registered while a request is in flight ("I just added it, use
// it") is connected by the hot-reload watcher during the run. Its tools must
// be reachable through tool_search in that same run, and listed by /tools as
// soon as the reload lands.
func TestMCPHotReloadNewServerIsSearchableInRunningRequest(t *testing.T) {
	t.Setenv("GGCODE_TOOL_SEARCH", "")
	t.Setenv(mcp.ProjectGateEnvVar, "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	globalDir := filepath.Join(home, ".ggcode")
	globalPath := config.MCPServersPath(globalDir)

	legacy := newReloadMCPServer(t, "tool", 20)
	blender := newReloadMCPServer(t, "blender_op", 12)
	writeReloadYAML(t, globalPath, []config.MCPServerConfig{{Name: "legacy", Type: "http", URL: legacy.URL}})

	reg := tool.NewRegistry()
	mgr := plugin.NewMCPManager([]config.MCPServerConfig{{Name: "legacy", Type: "http", URL: legacy.URL}}, reg, "")
	mgr.ConnectAll(context.Background())
	t.Cleanup(func() { _ = mgr.Close() })
	if _, ok := reg.Get("mcp__legacy__tool_00"); !ok {
		t.Fatal("legacy server tools are not registered")
	}

	// Backdate the file before the watcher seeds its state, so the rewrite
	// below counts as a change whatever the filesystem's timestamp granularity.
	past := time.Now().Add(-10 * time.Second)
	if err := os.Chtimes(globalPath, past, past); err != nil {
		t.Fatal(err)
	}
	w := NewMCPHotReload(globalDir, t.TempDir(), mgr)
	w.interval = 50 * time.Millisecond

	reloaded := make(chan struct{})
	prov := &reloadScriptProvider{
		entered: make(chan struct{}),
		gate:    reloaded,
		script: [][]provider.StreamEvent{
			{
				{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{
					ID: "s1", Name: agent.ToolSearchToolName, Arguments: json.RawMessage(`{"query":"blender"}`),
				}},
				{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 10, OutputTokens: 1}},
			},
			{
				{Type: provider.StreamEventText, Text: "found it"},
				{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 10, OutputTokens: 1}},
			},
		},
	}
	a := agent.NewAgent(prov, reg, "", 8)

	watchCtx, stopWatch := context.WithCancel(context.Background())
	defer stopWatch()
	w.Start(watchCtx)

	var search provider.StreamEvent
	type outcome struct {
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		done <- outcome{err: a.RunStream(context.Background(), "use the blender server I just registered", func(ev provider.StreamEvent) {
			if ev.Type == provider.StreamEventToolResult && ev.Tool.Name == agent.ToolSearchToolName {
				search = ev
			}
		})}
	}()

	// The request has built its view of the tools; now the server lands.
	select {
	case <-prov.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the request never reached the model")
	}
	writeReloadYAML(t, globalPath, []config.MCPServerConfig{
		{Name: "legacy", Type: "http", URL: legacy.URL},
		{Name: "blender", Type: "http", URL: blender.URL},
	})

	var statusEnabled bool
	var statusDeferred int
	var statusServers string
	deadline := time.Now().Add(20 * time.Second)
	for {
		// The tools of the new server register one by one; the listing is
		// complete only once the last of them is in.
		if _, ok := reg.Get("mcp__blender__blender_op_11"); ok {
			statusEnabled, statusDeferred, _, statusServers = a.ToolSearchStatus()
			if statusDeferred == 32 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("watcher never finished registering the new server: snapshot=%+v status=(%v, %d)", mgr.Snapshot(), statusEnabled, statusDeferred)
		}
		time.Sleep(20 * time.Millisecond)
	}
	close(reloaded)

	select {
	case out := <-done:
		if out.err != nil {
			t.Fatalf("RunStream() error = %v", out.err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("RunStream() did not finish")
	}

	if search.Tool.Name == "" {
		t.Fatal("tool_search was not executed")
	}
	if search.IsError || !strings.Contains(search.Result, "mcp__blender__blender_op_00") {
		t.Fatalf("tool_search must find the server hot-loaded during the run, got: %s", search.Result)
	}
	// The status query above rebuilt the index before the loop got there. The
	// loop must then send what the index holds, not its own older list.
	var offered string
	for _, d := range prov.sent(1) {
		if d.Name == agent.ToolSearchToolName {
			offered = d.Description
		}
	}
	if !strings.Contains(offered, "blender (") {
		t.Fatalf("the model call after the reload must offer the new server in tool_search, got: %q", offered)
	}
	if !statusEnabled || statusDeferred != 32 || !strings.Contains(statusServers, "blender (") {
		t.Fatalf("/tools right after the reload = (%v, %d, %q), want 32 deferred including blender", statusEnabled, statusDeferred, statusServers)
	}
}

func writeReloadYAML(t *testing.T, path string, servers []config.MCPServerConfig) {
	t.Helper()
	var b strings.Builder
	for _, s := range servers {
		fmt.Fprintf(&b, "- name: %s\n  type: %s\n  url: %s\n", s.Name, s.Type, s.URL)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}
