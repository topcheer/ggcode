// tool regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_adapter_toolnames_test.go ----

// TestAdapterToolNamesPrecomputed pins that ToolNames hands out the per-call
// format byte for byte, as a fresh copy, from the names computed at
// construction. ToolNames sits on the TUI sidebar's per-frame path (MCP
// snapshot -> plugin Info -> here), where a Sprintf per tool was a measurable
// share of a busy seat's allocation rate; one allocation per call is the
// returned slice and nothing else.
func TestAdapterToolNamesPrecomputed(t *testing.T) {
	tools := []ToolDefinition{
		{Name: "read_file", Description: "Read a file", InputSchema: json.RawMessage(`{}`)},
		{Name: "write_file", Description: "Write a file", InputSchema: json.RawMessage(`{}`)},
		{Name: "list_dir", Description: "List a directory", InputSchema: json.RawMessage(`{}`)},
	}
	cases := []struct {
		name   string
		server string
		tools  []ToolDefinition
		build  func(server string, caller toolCaller, tools []ToolDefinition) *Adapter
	}{
		{"NewAdapter/filesystem", "filesystem", tools, NewAdapter},
		{"NewAdapter/github", "github", tools, NewAdapter},
		{"NewReadOnlyAdapter/filesystem", "filesystem", tools, NewReadOnlyAdapter},
		{"NewAdapter/empty server", "empty", nil, NewAdapter},
	}
	for _, tc := range cases {
		a := tc.build(tc.server, nil, tc.tools)
		// The format the per-call ToolNames built: mcp__<server>__<tool>.
		want := make([]string, len(tc.tools))
		for i, td := range tc.tools {
			want[i] = fmt.Sprintf("mcp__%s__%s", tc.server, td.Name)
		}
		got := a.ToolNames()
		if !slices.Equal(got, want) {
			t.Errorf("%s: ToolNames() = %q, want %q", tc.name, got, want)
		}
		if got == nil {
			t.Errorf("%s: ToolNames() = nil for %d tools, want a non-nil slice like the per-call build", tc.name, len(tc.tools))
		}
		if len(got) > 0 {
			got[0] = "mutated"
			if again := a.ToolNames(); again[0] != want[0] {
				t.Errorf("%s: ToolNames() result is not a copy: second call = %q", tc.name, again)
			}
			if allocs := testing.AllocsPerRun(100, func() { _ = a.ToolNames() }); allocs != 1 {
				t.Errorf("%s: ToolNames() allocs per run = %v, want 1", tc.name, allocs)
			}
		}
	}
}

// ---- from zz_issue645_test.go ----

type issue645Caller struct{}

func (issue645Caller) CallTool(ctx context.Context, name string, args map[string]interface{}) (*CallToolResult, error) {
	return &CallToolResult{Content: []ToolContent{{Type: "text", Text: strings.Repeat("x", 20*1024)}}}, nil
}

func TestIssue645_McpToolImplementsCloner(t *testing.T) {
	var c tool.Cloner = &mcpTool{name: "t", toolName: "t", caller: issue645Caller{}}
	if c.Clone() == nil {
		t.Fatal("Clone returned nil")
	}
}

func TestIssue645_CloneHasIndependentFill(t *testing.T) {
	base := &mcpTool{
		name:     "mcp__srv__tool",
		caller:   issue645Caller{},
		toolName: "tool",
		desc:     "d",
		schema:   json.RawMessage(`{"type":"object"}`),
		srvName:  "srv",
	}

	base.SetContextFill(0.75)
	mainRes, err := base.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("main execute: %v", err)
	}
	if len(mainRes.Content) > 10*1024 {
		t.Fatalf("main result should be capped to ~9KB under fill 0.75, got %d", len(mainRes.Content))
	}

	clone, ok := tool.Cloner(base).Clone().(*mcpTool)
	if !ok {
		t.Fatalf("Clone returned %T, want *mcpTool", tool.Cloner(base).Clone())
	}
	if clone.name != base.name || clone.caller != toolCaller(issue645Caller{}) {
		t.Fatal("clone lost identity fields")
	}
	cloneRes, err := clone.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("clone execute: %v", err)
	}
	if len(cloneRes.Content) <= 10*1024 {
		t.Fatalf("clone result must use full 50KB cap (independent fill), got %d bytes — truncation semantics leaked from original", len(cloneRes.Content))
	}

	clone.SetContextFill(0.75)
	base.SetContextFill(0)
	baseRes, _ := base.Execute(context.Background(), json.RawMessage(`{}`))
	if len(baseRes.Content) <= 10*1024 {
		t.Fatal("original's cap must follow its own (now zero) fill, not the clone's")
	}
}

func TestIssue645_RegistryCloneGivesTeammatesOwnMCPInstances(t *testing.T) {
	adapter := NewAdapter("srv", issue645Caller{}, []ToolDefinition{{Name: "tool", Description: "d"}})
	reg := tool.NewRegistry()
	if err := adapter.RegisterTools(reg); err != nil {
		t.Fatalf("RegisterTools: %v", err)
	}
	orig, _ := reg.Get("mcp__srv__tool")
	clonedReg := reg.Clone()
	clone, _ := clonedReg.Get("mcp__srv__tool")
	if orig == clone {
		t.Fatal("Registry.Clone must not share a mutable mcpTool instance between agents")
	}

	orig.(interface{ SetContextFill(float64) }).SetContextFill(0.9)
	cloneRes, err := clone.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("clone execute: %v", err)
	}
	if len(cloneRes.Content) <= 10*1024 {
		t.Fatal("teammate result truncated by main agent's fill — clone not independent")
	}
}
