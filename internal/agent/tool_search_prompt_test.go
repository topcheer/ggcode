package agent

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/context"
)

// representativeNames must cover the server's verbs before filling up: the
// first N alphabetically hid merge_pull_request behind "+34 more" on a
// 46-tool GitHub server whose a-c verbs alone filled the cap.
func TestRepresentativeNamesCoversVerbs(t *testing.T) {
	sorted := []string{"add_a", "add_b", "create_x", "get_y", "list_z", "tool_10", "tool_11", "tool_12", "update_u"}
	got := representativeNames(sorted, 4)
	if strings.Join(got, " ") != "add_a create_x get_y list_z" {
		t.Fatalf("cap 4 picked %v, want one name per verb group", got)
	}
	got = representativeNames(sorted, 6)
	if strings.Join(got, " ") != "add_a create_x get_y list_z tool_10 update_u" {
		t.Fatalf("cap 6 picked %v, want every verb group represented", got)
	}
	if full := representativeNames(sorted, 100); len(full) != len(sorted) {
		t.Fatalf("a cap above the count must keep every name, got %d of %d", len(full), len(sorted))
	}
	if none := representativeNames(sorted, 0); len(none) != len(sorted) {
		t.Fatalf("cap 0 means no limit, got %v", none)
	}
}

// The system head must tell the model that MCP tools exist behind tool
// search: the tool_search description was the only place that said so, and
// models rarely read a tool's description before deciding to use it.
func TestToolSearchSystemPromptSection(t *testing.T) {
	t.Setenv("GGCODE_TOOL_SEARCH", "")
	a, _ := newToolSearchTestAgent(t, toolSearchThreshold+5)
	section := a.toolSearch.systemPromptSection()
	if !strings.HasPrefix(section, "## MCP servers (deferred, not in your tool list)") {
		t.Fatalf("section must open with its heading, got %q", section)
	}
	for _, want := range []string{"- srv (25): tool_00", "tool_24", "mcp__<server>__<tool>", ToolSearchToolName, "25 MCP tool schemas from 1 server(s)"} {
		if !strings.Contains(section, want) {
			t.Fatalf("section must mention %q:\n%s", want, section)
		}
	}
	// The prompt listing is wider than the description's: 25 names fit, so
	// nothing folds into "+N more".
	if strings.Contains(section, "more") && !strings.Contains(section, "narrow") {
		t.Fatalf("25 names must all be listed in the prompt section:\n%s", section)
	}
	// Stable across an activation (an activation must not rewrite the head).
	a.toolSearch.maybeAutoActivate("mcp__srv__tool_03")
	if again := a.toolSearch.systemPromptSection(); again != section {
		t.Fatal("the deferred MCP section must not change on activation")
	}

	// Below the threshold every MCP tool is in the tool list: nothing to say.
	small, _ := newToolSearchTestAgent(t, toolSearchThreshold-1)
	if s := small.toolSearch.systemPromptSection(); s != "" {
		t.Fatalf("no section without deferred tools, got %q", s)
	}
	// A server-side handoff (defer_loading) lists the tools itself.
	a.toolSearch.disable()
	if s := a.toolSearch.systemPromptSection(); s != "" {
		t.Fatalf("no section once tool search is disabled, got %q", s)
	}
}

func TestStableSystemHeadCarriesDeferredMCPSection(t *testing.T) {
	t.Setenv("GGCODE_TOOL_SEARCH", "")
	a, _ := newToolSearchTestAgent(t, toolSearchThreshold+5)
	a.maybeInjectStableSystemHead()
	cm, ok := a.contextManager.(*context.Manager)
	if !ok {
		t.Fatalf("context manager is %T, want *context.Manager", a.contextManager)
	}
	head := systemTextOf(cm.Messages()[0])
	if !strings.Contains(head, "## MCP servers (deferred, not in your tool list)") || !strings.Contains(head, "- srv (25): tool_00") {
		t.Fatalf("the stable head must carry the deferred MCP table of contents:\n%s", head)
	}
}
