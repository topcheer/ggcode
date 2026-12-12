package chat

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// A model-written description next to the shell command it describes, as the
// TUI shows a Bash call.
const (
	longHeaderName = "The repositories of that owner as tea lists them (is a Deskora one already there, and what its default branch is) (Bash)"
	longHeaderCmd  = "cd /Volumes/new/ggai/GGAiDeskora && tea repos list --login zhanju --owner GuangGuangHome --columns name,private,type | grep -i deskora"
)

// The name used to take the whole row and leave the command a column one or
// two cells wide, which stacked it a rune per row over dozens of rows.
func TestToolHeaderLongNameKeepsCommandOnReadableRow(t *testing.T) {
	styles := DefaultStyles()
	for _, width := range []int{24, 40, 60, 92, 120} {
		t.Run("width "+itoa(width), func(t *testing.T) {
			header := styles.ToolHeader(StatusSuccess, longHeaderName, width, longHeaderCmd)
			assertNoLineExceedsWidth(t, header, width, "ToolHeader")
			rows := strings.Split(stripTestAnsi(header), "\n")
			if len(rows) > toolHeaderMaxRows {
				t.Fatalf("header takes %d rows, want at most %d:\n%s", len(rows), toolHeaderMaxRows, strings.Join(rows, "\n"))
			}
			if !strings.HasPrefix(rows[0], "● The repositories") {
				t.Fatalf("name row lost its start: %q", rows[0])
			}
			cmdRow := strings.TrimLeft(rows[len(rows)-1], " ")
			if !strings.HasPrefix(cmdRow, "cd /Volumes/new/ggai/") {
				t.Fatalf("command lost its start: %q", cmdRow)
			}
			if w := ansi.StringWidth(cmdRow); w < toolHeaderMinParamWidth {
				t.Fatalf("command is squeezed into %d cells, want at least %d: %q", w, toolHeaderMinParamWidth, cmdRow)
			}
		})
	}
}

// Beside a long name the command moves to a row of its own and keeps the
// name intact: the name is what identifies the call.
func TestToolHeaderLongNamePutsCommandOnNextRow(t *testing.T) {
	styles := DefaultStyles()
	name := "The owner's repositories by name, and whether one is already called Deskora (Bash)"

	rows := strings.Split(stripTestAnsi(styles.ToolHeader(StatusSuccess, name, 92, longHeaderCmd)), "\n")
	want := []string{
		"● " + name,
		"  cd /Volumes/new/ggai/GGAiDeskora && tea repos list --login zhanju --owner GuangGuangHome…",
	}
	if len(rows) != len(want) {
		t.Fatalf("want %d rows, got %d:\n%s", len(want), len(rows), strings.Join(rows, "\n"))
	}
	for i, w := range want {
		if rows[i] != w {
			t.Fatalf("row %d:\n got %q\nwant %q", i+1, rows[i], w)
		}
	}
}

// A name that leaves room keeps the command on its own row, as before.
func TestToolHeaderCommandFollowsNameWithRoom(t *testing.T) {
	styles := DefaultStyles()
	name := "Check repositories (Bash)"

	rows := strings.Split(stripTestAnsi(styles.ToolHeader(StatusSuccess, name, 92, longHeaderCmd)), "\n")
	if len(rows) != 2 {
		t.Fatalf("want 2 rows, got %d:\n%s", len(rows), strings.Join(rows, "\n"))
	}
	if !strings.HasPrefix(rows[0], "● "+name+" cd /Volumes/new/ggai/GGAiDeskora && tea repos list") {
		t.Fatalf("command should follow the name: %q", rows[0])
	}
	indent := ansi.StringWidth(rows[1]) - ansi.StringWidth(strings.TrimLeft(rows[1], " "))
	if want := ansi.StringWidth("● " + name + " "); indent != want {
		t.Fatalf("second row should line up under the command, indented %d cells, got %d: %q", want, indent, rows[1])
	}
	if !strings.HasSuffix(rows[1], "…") {
		t.Fatalf("cut command should be marked: %q", rows[1])
	}
}

func TestToolHeaderShortCommandStaysOnOneRow(t *testing.T) {
	styles := DefaultStyles()
	header := stripTestAnsi(styles.ToolHeader(StatusSuccess, "Bash", 80, "go build ./..."))
	if header != "● Bash go build ./..." {
		t.Fatalf("header changed: %q", header)
	}
}

// On a wide row the same proportion applies: a third of the row for the
// command, or the command moves down. The header's overall cap still holds.
func TestToolHeaderLongNameStacksOnWideRowsToo(t *testing.T) {
	styles := DefaultStyles()
	name := strings.Repeat("d", 185) + " (Bash)"

	rows := strings.Split(stripTestAnsi(styles.ToolHeader(StatusSuccess, name, 210, longHeaderCmd)), "\n")
	if len(rows) != 2 {
		t.Fatalf("want 2 rows, got %d", len(rows))
	}
	if !strings.HasPrefix(rows[1], "  cd /Volumes/new/ggai/GGAiDeskora && tea repos list --login zhanju --owner GuangGuangHome --columns") || !strings.HasSuffix(rows[1], "…") {
		t.Fatalf("command should get a row of its own, cut at the header cap: %q", rows[1])
	}
	if w := ansi.StringWidth(rows[1]); w > toolHeaderMaxRenderWidth+2 {
		t.Fatalf("command row is %d cells, want at most %d", w, toolHeaderMaxRenderWidth+2)
	}
}

// Word wrapping can leave rows half empty; the row cap still holds and the
// cut is marked.
func TestToolHeaderCutsCommandThatOverflowsLastRow(t *testing.T) {
	styles := DefaultStyles()
	// 11-letter words fit one per 20-cell row, so wrapping the capped text
	// by words alone would take four rows.
	header := styles.ToolHeader(StatusSuccess, "Bash", 27, strings.Repeat("aaaaaaaaaaa ", 30))
	assertNoLineExceedsWidth(t, header, 27, "ToolHeader")
	rows := strings.Split(stripTestAnsi(header), "\n")
	if len(rows) != 2 {
		t.Fatalf("want 2 rows, got %d:\n%s", len(rows), strings.Join(rows, "\n"))
	}
	if rows[0] != "● Bash aaaaaaaaaaa" {
		t.Fatalf("first row changed: %q", rows[0])
	}
	if !strings.HasPrefix(rows[1], "       aaaaaaaaaaa ") || !strings.HasSuffix(rows[1], "…") {
		t.Fatalf("second row should hold the rest, cut: %q", rows[1])
	}
}

func TestToolHeaderTinyWidthsStayWithinTwoRows(t *testing.T) {
	styles := DefaultStyles()
	for _, width := range []int{0, 1, 2, 5, 12, 19} {
		for _, params := range []string{"", "go build ./...", strings.Repeat("p", 300)} {
			header := styles.ToolHeader(StatusRunning, "run_command", width, params)
			rows := strings.Split(stripTestAnsi(header), "\n")
			if len(rows) > toolHeaderMaxRows {
				t.Fatalf("width %d, params %.12q: %d rows, want at most %d:\n%s", width, params, len(rows), toolHeaderMaxRows, strings.Join(rows, "\n"))
			}
			if width > 0 {
				assertNoLineExceedsWidth(t, header, width, "ToolHeader(width="+itoa(width)+")")
			}
		}
	}
}

// The item the TUI appends for a call, rendered the way the list renders it.
func TestToolItemLongNameHeaderStaysCompact(t *testing.T) {
	styles := DefaultStyles()
	item := NewToolItem("t1", ToolContext{ToolName: "bash", DisplayName: longHeaderName, Detail: longHeaderCmd}, StatusSuccess, styles)

	rows := strings.Split(stripTestAnsi(item.Render(92)), "\n")
	if len(rows) != 2 {
		t.Fatalf("item takes %d rows, want 2:\n%s", len(rows), strings.Join(rows, "\n"))
	}
	if !strings.HasPrefix(rows[0], "● The repositories of that owner") || !strings.HasPrefix(rows[1], "  cd /Volumes/new/ggai/GGAiDeskora") {
		t.Fatalf("unexpected render:\n%s", strings.Join(rows, "\n"))
	}
}
