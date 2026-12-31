// tools regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"encoding/json"
	"testing"
)

// ---- from zz_issue1138_1139_test.go ----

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

// ---- from zz_issue4079_speculate_test.go ----

func TestCacheKeyStripsDescriptionForTemplateTools(t *testing.T) {

	if cacheKey("git_status", json.RawMessage(`{"description":"check tree"}`)) !=
		cacheKey("git_status", json.RawMessage(`{}`)) {
		t.Errorf("bare git_status call with description does not key-match the noArg template")
	}
	if cacheKey("git_branch_list", json.RawMessage(`{"description":"list branches"}`)) !=
		cacheKey("git_branch_list", noArgTemplates["git_branch_list"]) {
		t.Errorf("bare git_branch_list call with description does not key-match the template")
	}

	if cacheKey("git_status", json.RawMessage(`{"description":"d","path":"."}`)) ==
		cacheKey("git_status", json.RawMessage(`{}`)) {
		t.Errorf("path-bearing git_status call collides with bare template key")
	}

	if cacheKey("read_file", json.RawMessage(`{"path":"a","description":"d"}`)) ==
		cacheKey("read_file", json.RawMessage(`{"path":"a"}`)) {
		t.Errorf("description stripped for non-template tool read_file")
	}

	_ = cacheKey("git_log", json.RawMessage(`notjson`))
	_ = cacheKey("git_log", json.RawMessage(`null`))
	_ = cacheKey("git_log", json.RawMessage(`[]`))
}
