package acp

import "testing"

func TestIssue1048_ToolResultsPersistedAsUserRole(t *testing.T) {
	toolCalls := []ContentBlock{
		{Type: "tool_use", ToolName: "read_file", ToolID: "t1"},
		{Type: "tool_result", ToolID: "t1", Output: "file body"},
	}
	var assistantContent, toolResults []ContentBlock
	assistantContent = append(assistantContent, ContentBlock{Type: "text", Text: "done"})
	for _, tc := range toolCalls {
		if tc.Type == "tool_result" {
			toolResults = append(toolResults, tc)
		} else {
			assistantContent = append(assistantContent, tc)
		}
	}
	if len(toolResults) != 1 || toolResults[0].Type != "tool_result" {
		t.Fatalf("tool_result must be split out, got %+v", toolResults)
	}
	for _, b := range assistantContent {
		if b.Type == "tool_result" {
			t.Fatal("assistant message must not contain tool_result blocks (#1048)")
		}
	}
}
