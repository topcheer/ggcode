package tui2

import (
	"strings"
	"testing"
)

// displayWidth counts terminal cells - wide runes two, ASCII one, zero-width
// runes nothing - and the confirmation body height follows it, so a Chinese
// body gets the lines it renders on instead of half of them (#6217 follow-up).
func TestDisplayWidthCountsCells(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"", 0},
		{"abc", 3},
		{"中", 2},
		{"a中", 3},
		{"删除适配器？", 12},
		{"e\u0301", 1}, // a combining accent adds no cell
		{"中\nx", 3},    // newlines are zero-width here; callers split lines
	}
	for _, tc := range cases {
		if got := displayWidth(tc.in); got != tc.want {
			t.Fatalf("displayWidth(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

// A zh confirmation body at the real dialog widths is measured in cells: the
// disable-all body (72 wide, 64 usable) that fits in one line in English
// takes two in Chinese, which the rune count used to deny it.
func TestIMConfirmBodyLinesCountsCellsNotRunes(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		width int
		want  int
	}{
		{"empty body still one line", "", 72, 1},
		{"ascii exactly one line", strings.Repeat("a", 64), 72, 1},
		{"ascii one over", strings.Repeat("a", 65), 72, 2},
		{"zh exactly one line (32 wide runes = 64 cells)", strings.Repeat("中", 32), 72, 1},
		{"zh one over", strings.Repeat("中", 33), 72, 2},
		{"the real zh disable-all body: 68 cells, the rune count said one line", "将全部已绑定的适配器禁用：绑定移入已禁用，并在配置中关闭这些适配器。", 72, 2},
		{"mixed line one cell over, plus a short one", "中" + strings.Repeat("b", 63) + "\nx", 72, 3},
		{"narrow dialog clamps the usable width to 20", strings.Repeat("中", 30), 10, 3},
	}
	for _, tc := range cases {
		if got := imConfirmBodyLines(tc.body, tc.width); got != tc.want {
			t.Fatalf("%s: imConfirmBodyLines = %d, want %d", tc.name, got, tc.want)
		}
	}
}

// The running-guard toasts are translated: a zh shell renders the IM and the
// MCP variant in Chinese (#6217 follow-up).
func TestRunningGuardToastsAreTranslated(t *testing.T) {
	sh := &Shell{}
	sh.SetLanguage("zh")
	if got := sh.trUI("Run in progress · IM actions are read-only while running"); got != "运行中 · IM 操作在运行期间只读" {
		t.Fatalf("zh IM guard = %q", got)
	}
	if got := sh.trUI("Run in progress · MCP actions are read-only while running"); got != "运行中 · MCP 操作在运行期间只读" {
		t.Fatalf("zh MCP guard = %q", got)
	}
	sh.SetLanguage("en")
	if got := sh.trUI("Run in progress · IM actions are read-only while running"); got != "Run in progress · IM actions are read-only while running" {
		t.Fatalf("en IM guard = %q", got)
	}
}
