package tui2

import (
	"strings"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

func TestLoadedSessionHistoryRendersToolCallsAndResults(t *testing.T) {
	sim := newSim(t, 110, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "history-tools", Backend: &fakeBackend{},
		Messages: []Message{
			{Role: "user", Text: "check files"},
			{Role: "reasoning", Text: "I should list the directory."},
			{Role: "assistant", Text: "Let me inspect."},
			{Role: "tool", ToolID: "call_1", ToolName: "bash", ToolArgs: `{"command":"ls -la"}`, ToolResult: "fileA\nfileB"},
			{Role: "tool", ToolID: "call_2", ToolName: "read_file", ToolArgs: `{"path":"README.md"}`, ToolResult: "boom", ToolError: true},
			{Role: "assistant", Text: "All done."},
		},
	})
	startRun(t, app)
	text := waitText(t, app, sim, "check files")
	for _, want := range []string{
		"ls -la",
		"Read README.md \u00b7 failed",
		"click to expand",
		"Let me inspect.",
		"All done.",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("loaded history missing %q:\n%s", want, text)
		}
	}
	for _, banned := range []string{"TOOL \u00b7", "THINKING", "ASSISTANT", "YOU"} {
		if strings.Contains(text, banned) {
			t.Fatalf("transcript should not show role label %q:\n%s", banned, text)
		}
	}
	// Expand the first historical tool row via mouse and verify args + result.
	y := rowContaining(text, "ls -la")
	if y < 0 {
		t.Fatalf("historical tool row missing:\n%s", text)
	}
	clickCell(t, sim, 40, y)
	text = waitText(t, app, sim, "fileA")
	if !strings.Contains(text, "ls -la") || !strings.Contains(text, "fileB") {
		t.Fatalf("historical tool body missing:\n%s", text)
	}
	// Search and export must see the historical tool rows as well.
	if got := uiEval(t, app, func() string { return sh.entrySearchText(sh.entries[3]) }); !strings.Contains(got, "ls -la") || !strings.Contains(got, "fileA") {
		t.Fatalf("historical tool search text = %q", got)
	}
	if md := uiEval(t, app, func() string { return sh.transcriptMarkdown() }); !strings.Contains(md, "### Tool \u00b7 bash") || !strings.Contains(md, "fileA") {
		t.Fatalf("historical tool export missing:\n%s", md)
	}
	// And switching sessions away/back through SetMessages must keep them.
	uiEval(t, app, func() bool {
		sh.SetMessages([]Message{{Role: "tool", ToolID: "c3", ToolName: "grep", ToolArgs: `{"pattern":"x"}`, ToolResult: "hit"}})
		return true
	})
	waitText(t, app, sim, "Search x")
	if md := uiEval(t, app, func() string { return sh.transcriptMarkdown() }); !strings.Contains(md, "grep") || !strings.Contains(md, "hit") {
		t.Fatalf("SetMessages tool export missing:\n%s", md)
	}
}

func TestLoadedSessionThinkingIsCollapsedByDefault(t *testing.T) {
	sim := newSim(t, 110, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "history-thinking", Backend: &fakeBackend{},
		Messages: []Message{
			{Role: "user", Text: "check files"},
			{Role: "reasoning", Text: "I should list the directory."},
			{Role: "assistant", Text: "Let me inspect."},
		},
	})
	startRun(t, app)
	text := waitText(t, app, sim, "Let me inspect.")
	if !strings.Contains(text, "click to expand") {
		t.Fatalf("historical thinking header should be collapsed:\n%s", text)
	}
	if strings.Contains(text, "THINKING") {
		t.Fatalf("historical thinking must not show a role label:\n%s", text)
	}
	if strings.Contains(text, "I should list the directory.") {
		t.Fatalf("historical thinking body must start hidden:\n%s", text)
	}
	if expanded := uiEval(t, app, func() bool { return sh.entries[1].Expanded }); expanded {
		t.Fatal("loaded reasoning entry must be collapsed by default")
	}
	y := rowContaining(text, "click to expand")
	if y < 0 {
		t.Fatalf("thinking row missing:\n%s", text)
	}
	clickCell(t, sim, 40, y)
	text = waitText(t, app, sim, "I should list the directory.")
	if strings.Contains(text, "click to expand") {
		t.Fatalf("expanded thinking should not keep the collapse hint:\n%s", text)
	}
}
