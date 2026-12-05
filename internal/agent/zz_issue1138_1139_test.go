package agent

import (
	"testing"
)

func TestIssue1139ReadClassToolsNotVerifiable(t *testing.T) {
	removed := []string{
		"read_file", "grep", "glob", "search_files",
		"lsp_hover", "lsp_definition", "lsp_references",
	}
	for _, tool := range removed {
		if outcomeVerifiableTools[tool] {
			t.Errorf("%s must not be in outcomeVerifiableTools (#1139)", tool)
		}
	}

	kept := []string{"run_command", "start_command", "read_command_output", "lsp_diagnostics"}
	for _, tool := range kept {
		if !outcomeVerifiableTools[tool] {
			t.Errorf("%s should remain in outcomeVerifiableTools", tool)
		}
	}
}
