package tool

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
)

// runNamedAgentCapture executes a named agent whose template declares
// mcpServers and returns the tool names its child registry ended up with.
func runNamedAgentCapture(t *testing.T, mcpServers []string, registryTools ...string) []string {
	t.Helper()
	ws := t.TempDir()
	store := subagent.NewTemplateStore(ws)
	tmpl := subagent.NamedAgentTemplate{
		Name:         "mcp-agent",
		Description:  "mcp filter test",
		SystemPrompt: "you are a test",
		MCPServers:   mcpServers,
	}
	if err := store.Save(tmpl); err != nil {
		t.Fatalf("save template: %v", err)
	}

	reg := NewRegistry()
	for _, name := range registryTools {
		reg2 := boundaryStubTool{name: name}
		if err := reg.Register(reg2); err != nil {
			t.Fatalf("register %s: %v", name, err)
		}
	}

	captured := make(chan []string, 1)
	mgr := subagent.NewManager(config.SubAgentConfig{MaxConcurrent: 1, Timeout: 5 * time.Second})
	defer mgr.Shutdown()
	use := UseNamedAgentTool{
		Store:    store,
		Manager:  mgr,
		Provider: fakeNamedAgentProvider{},
		Tools:    reg,
		AgentFactory: func(_ provider.Provider, tools interface{}, _ string, _ int) subagent.AgentRunner {
			captured <- tools.(*Registry).ToolNames()
			return fakeRunner{output: "done"}
		},
		WorkingDir: ws,
	}

	result, err := use.Execute(context.Background(), json.RawMessage(`{"name":"mcp-agent","task":"do it"}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if result.IsError {
		t.Fatalf("Execute returned error: %s", result.Content)
	}

	select {
	case names := <-captured:
		sort.Strings(names)
		return names
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the named agent factory")
		return nil
	}
}

// FR-010: a non-empty mcp_servers list is an allowlist over mcp__<server>__*.
func TestNamedAgentMCPServersAllowlist(t *testing.T) {
	names := runNamedAgentCapture(t, []string{"srv-a"},
		"mcp__srv-a__search", "mcp__srv-b__write", "read_file")
	got := strings.Join(names, ",")
	if got != "mcp__srv-a__search,read_file" {
		t.Fatalf("child tools = %s, want only srv-a MCP tools plus read_file", got)
	}
}

// An empty list keeps the historical no-filter behavior.
func TestNamedAgentMCPServersEmptyDoesNotFilter(t *testing.T) {
	names := runNamedAgentCapture(t, nil,
		"mcp__srv-a__search", "mcp__srv-b__write", "read_file")
	got := strings.Join(names, ",")
	if got != "mcp__srv-a__search,mcp__srv-b__write,read_file" {
		t.Fatalf("child tools = %s, want all MCP tools (empty list = no filter)", got)
	}
}

// A listed server with no registered tools contributes nothing and does not
// fail the run.
func TestNamedAgentMCPServersMissingServerIsEmptyNotError(t *testing.T) {
	names := runNamedAgentCapture(t, []string{"srv-missing"},
		"mcp__srv-a__search", "mcp__srv-b__write", "read_file")
	got := strings.Join(names, ",")
	if got != "read_file" {
		t.Fatalf("child tools = %s, want only read_file", got)
	}
}

// list_namedagent surfaces the restriction so template authors can see it.
func TestListNamedAgentShowsMCPServers(t *testing.T) {
	store, _ := setupDeleteTestStore(t)
	if err := store.Save(subagent.NamedAgentTemplate{
		Name:         "restricted",
		Description:  "restricted agent",
		SystemPrompt: "prompt",
		MCPServers:   []string{"srv-a", "srv-b"},
	}); err != nil {
		t.Fatalf("save: %v", err)
	}

	result, err := (ListNamedAgentTool{Store: store}).Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Content)
	}
	if !strings.Contains(result.Content, "mcp_servers: srv-a, srv-b") {
		t.Fatalf("list output missing mcp_servers restriction: %s", result.Content)
	}
}
