package tui2

import (
	"fmt"
	"strings"
	"testing"

	"github.com/topcheer/go-opentui/core"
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
	// The collapsed thinking block shows only its size (restored history has
	// no timing); the row itself is the expand target (no hint text).
	if !strings.Contains(text, "Thinking \u00b7 28 chars") {
		t.Fatalf("historical thinking header should be collapsed to a size footer:\n%s", text)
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
	y := rowContaining(text, "Thinking \u00b7 28 chars")
	if y < 0 {
		t.Fatalf("thinking row missing:\n%s", text)
	}
	clickCell(t, sim, 40, y)
	text = waitText(t, app, sim, "I should list the directory.")
	if strings.Contains(text, "28 chars") {
		t.Fatalf("expanded thinking should drop the size footer:\n%s", text)
	}
}

// restoredHistoryMessages covers the three rich categories used by the
// restore/switch tests: edit (diff), command (output + exit status) and
// search (match summary).
func restoredHistoryMessages() []Message {
	return []Message{
		{Role: "tool", ToolID: "h1", ToolName: "edit_file", ToolArgs: `{"file_path":"a.go","old_text":"old line","new_text":"new line"}`, ToolResult: "updated a.go"},
		{Role: "tool", ToolID: "h2", ToolName: "run_command", ToolArgs: `{"command":"build","description":"Run build"}`, ToolResult: "boom\nCommand failed: exit status 2", ToolError: true},
		{Role: "tool", ToolID: "h3", ToolName: "grep", ToolArgs: `{"pattern":"needle"}`, ToolResult: "a.go:1: needle here"},
	}
}

func TestRestoredHistoryUsesCategoryRendererWithoutDuration(t *testing.T) {
	sim := newSim(t, 120, 36)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "history-categories", Backend: &fakeBackend{},
		Messages: restoredHistoryMessages(),
	})
	startRun(t, app)
	resizeAfterRun(t, app, sim, 120, 36)
	text := waitText(t, app, sim, "Edit a.go")
	for _, want := range []string{toolGlyphEdit + " Edit a.go", toolGlyphCommand + " Run build", toolGlyphSearch + " Search needle"} {
		if !strings.Contains(text, want) {
			t.Fatalf("restored history missing category row %q:\n%s", want, text)
		}
	}
	// Restored rows have no timing data: the header is exactly the label plus
	// the expand affordance, never a duration or running suffix.
	headers := uiEval(t, app, func() []string {
		out := make([]string, 0, len(sh.entries))
		for _, e := range sh.entries {
			if e.Kind != EntryTool {
				continue
			}
			if !e.Tool.StartedAt.IsZero() || e.Tool.Duration != 0 || e.Tool.Cancelled {
				t.Errorf("restored tool %s has timing state: %+v", e.Tool.Name, e.Tool)
			}
			out = append(out, sh.entryHeader(e))
		}
		return out
	})
	if len(headers) != 3 {
		t.Fatalf("restored tool headers = %v, want 3", headers)
	}
	for i, want := range []string{
		"Edit a.go",
		"Run build \u00b7 failed",
		"Search needle",
	} {
		if headers[i] != want {
			t.Fatalf("restored header %d = %q, want %q", i, headers[i], want)
		}
	}

	// Expand the edit row: restored diffs use the same rich body.
	clickCell(t, sim, 40, settledRowContaining(t, app, sim, "Edit a.go"))
	text = waitText(t, app, sim, "+ new line")
	if !strings.Contains(text, "a.go \u00b7 +1 \u22121") {
		t.Fatalf("restored edit meta missing:\n%s", text)
	}

	// Expand the command row: output plus the parsed exit status.
	clickCell(t, sim, 40, settledRowContaining(t, app, sim, "Run build"))
	text = waitText(t, app, sim, "exit status 2")
	if !strings.Contains(text, "boom") {
		t.Fatalf("restored command output missing:\n%s", text)
	}

	// Expand the search row: match/file summary plus raw hits.
	clickCell(t, sim, 40, settledRowContaining(t, app, sim, "Search needle"))
	text = waitText(t, app, sim, "1 match \u00b7 1 file")
	if !strings.Contains(text, "needle here") {
		t.Fatalf("restored search results missing:\n%s", text)
	}
	if strings.Contains(text, "0.0s") {
		t.Fatalf("restored rows must not show a fabricated duration:\n%s", text)
	}
}

func TestSessionSwitchKeepsCategoryRendering(t *testing.T) {
	sim := newSim(t, 120, 36)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "switch-categories", Backend: &fakeBackend{},
		Messages: []Message{
			{Role: "tool", ToolID: "s1", ToolName: "read_file", ToolArgs: `{"path":"old.go"}`, ToolResult: "old"},
		},
	})
	startRun(t, app)
	resizeAfterRun(t, app, sim, 120, 36)
	waitText(t, app, sim, "Read old.go")

	uiEval(t, app, func() bool {
		sh.SetMessages(restoredHistoryMessages())
		return true
	})
	text := waitText(t, app, sim, "Edit a.go")
	for _, want := range []string{"Edit a.go", "Run build", "Search needle"} {
		if !strings.Contains(text, want) {
			t.Fatalf("after session switch missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "old.go") {
		t.Fatalf("previous session rows survived SetMessages:\n%s", text)
	}
	// Fire the row's own click handler rather than a screen coordinate: the
	// restored rows carry 12-line previews, so with the sticky-bottom list the
	// edit header sits on the viewport's first row, where a coordinate click
	// is dropped intermittently (the row is clipped at the top edge). The
	// coordinate path is covered by the restored-rows test above.
	clicked := uiEval(t, app, func() bool {
		for i, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.Name == "edit_file" {
				row := sh.buildEntryRow(i)
				if row.EventFunc == nil {
					return false
				}
				row.EventFunc(row, &core.Event{Type: core.EventMouse, Mouse: core.MouseEvent{Action: core.MouseClick}})
				return true
			}
		}
		return false
	})
	if !clicked {
		t.Fatal("switched-session edit row has no click handler")
	}
	text = waitText(t, app, sim, "+ new line")
	expanded := uiEval(t, app, func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.Name == "edit_file" {
				return e.Tool.Expanded
			}
		}
		return false
	})
	if !expanded {
		t.Fatalf("switched-session edit row did not expand on click:\n%s", uiText(t, app, sim))
	}
	if headers := uiEval(t, app, func() []string {
		out := make([]string, 0, 3)
		for _, e := range sh.entries {
			if e.Kind == EntryTool {
				out = append(out, fmt.Sprintf("%s|%v|%v", e.Tool.Name, e.Tool.StartedAt.IsZero(), e.Tool.Duration))
			}
		}
		return out
	}); len(headers) != 3 || !strings.Contains(headers[0], "|true|0s") {
		t.Fatalf("switched-session timing state = %v", headers)
	}
}
