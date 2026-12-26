package mcp

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
)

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
