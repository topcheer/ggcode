package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// A Bash call whose model-written description nearly fills a narrow pane (the
// side panels are open). The header used to take the whole row and leave the
// command a column one or two cells wide, which stacked it a rune per row.
func TestToolCallHeaderStaysCompactOnNarrowPane(t *testing.T) {
	const (
		description = "The repositories of that owner as tea lists them (is a Deskora one already there, and what its default branch is)"
		command     = "cd /Volumes/new/ggai/GGAiDeskora && tea repos list --login zhanju --owner GuangGuangHome --columns name,private,type | grep -i deskora"
		rawArgs     = `{"command":"` + command + `","description":"` + description + `"}`
	)

	m := newTestModel()
	m.handleResize(100, 40)
	m.loading = true

	// Description and command are derived the way a live call derives them.
	m.chatStartTool(ToolStatusMsg{ToolID: "tool-1", ToolName: "run_command", RawArgs: rawArgs, Running: true})
	m.chatFinishTool(ToolStatusMsg{
		ToolID: "tool-1", ToolName: "run_command", RawArgs: rawArgs,
		Result: "== of all: 11 ; with deskora in the name: 0",
	})

	width := m.conversationInnerWidth()
	if width > 120 {
		t.Fatalf("expected a narrow conversation pane, got %d cells", width)
	}
	// The item ends its last row with a newline.
	rendered := strings.TrimSuffix(stripAnsiCodes(m.chatList.FindByID("tool-1").Render(width)), "\n")
	rows := strings.Split(rendered, "\n")
	// Two header rows (name, then command) and the result below them.
	if len(rows) != 3 || !strings.HasPrefix(rows[2], "  == of all: 11") {
		t.Fatalf("unexpected item at %d cells:\n%s", width, strings.Join(rows, "\n"))
	}
	if !strings.HasPrefix(rows[0], "● The repositories of that owner as tea lists them") || !strings.HasSuffix(rows[0], "...") {
		t.Fatalf("name row should lead and be cut at the pane edge: %q", rows[0])
	}
	if !strings.HasPrefix(rows[1], "  cd /Volumes/new/ggai/GGAiDeskora && tea repos list --login zhanju --owner GuangGuangHome") || !strings.HasSuffix(rows[1], "…") {
		t.Fatalf("command should get a row of its own, cut at the pane edge: %q", rows[1])
	}
	for i, row := range rows {
		if w := ansi.StringWidth(row); w > width {
			t.Fatalf("row %d is %d cells wide, pane is %d: %q", i+1, w, width, row)
		}
	}
	if w := ansi.StringWidth(strings.TrimLeft(rows[1], " ")); w < width*2/3 {
		t.Fatalf("command is squeezed into %d of %d cells: %q", w, width, rows[1])
	}
}
