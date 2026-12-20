package tool

import (
	"strings"
	"testing"
)

func lineTexts(lines [][]Span) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = lineText(l)
	}
	return out
}

func TestTerminalLinesColouring(t *testing.T) {
	const in = "ok  \tgithub.com/x/pkg\t1.2s\n--- FAIL: TestX (0.00s)\n?   \tgithub.com/x/other\t[no test files]\n=== RUN   TestX\npanic: boom\ncompleted success\nTest: completed success |\nMERGED 1fb46a1f4725ed13f73d7ff6bb7f0bd88ef3cd7f\n2026-12-20T04:42:41Z\ncreate mode 100644 specs/x.md\nwarning: deprecated\nexit status 2\nplain line\n  indented ok\nError: something broke\n✓ /x/a.go (12 bytes)\n M internal/tui2/tool_row.go\n?? specs/tui2-tool-rendering/\nA  internal/tool/output.go\nD  internal/old.go\n1fb46a1f4 Merge pull request #6129 from topcheer/feat/x\n"
	lines := TerminalLines(in, RoleText)
	if got, want := strings.Join(lineTexts(lines), "\n"), strings.TrimRight(in, "\n"); got != want {
		t.Fatalf("text rewritten:\n got %q\nwant %q", got, want)
	}
	tests := []struct {
		line int
		want []Span
	}{
		{0, []Span{span("ok", RoleSuccess), span("  \tgithub.com/x/pkg\t", RoleText), span("1.2s", RoleMuted)}},
		{1, []Span{span("--- FAIL", RoleDanger), span(": TestX (0.00s)", RoleText)}},
		{2, []Span{span("?   \tgithub.com/x/other\t[no test files]", RoleMuted)}},
		{3, []Span{span("=== RUN   TestX", RoleMuted)}},
		{4, []Span{span("panic: boom", RoleDanger)}},
		{5, []Span{span("completed success", RoleSuccess)}},
		{6, []Span{span("Test: ", RoleText), span("completed success", RoleSuccess), span(" |", RoleText)}},
		{7, []Span{span("MERGED", RoleSuccess), span(" 1fb46a1f4725ed13f73d7ff6bb7f0bd88ef3cd7f", RoleText)}},
		{8, []Span{span("2026-12-20T04:42:41Z", RoleMuted)}},
		{9, []Span{span("create mode 100644 specs/x.md", RoleMuted)}},
		{10, []Span{span("warning:", RoleWarning), span(" deprecated", RoleText)}},
		{11, []Span{span("exit status 2", RoleDanger)}},
		{12, []Span{span("plain line", RoleText)}},
		{13, []Span{span("  ", RoleText), span("indented ok", RoleText)}}, // "ok" is a verdict only as the first token
		{14, []Span{span("Error:", RoleDanger), span(" something broke", RoleText)}},
		{15, []Span{span("\u2713", RoleSuccess), span(" /x/a.go (12 bytes)", RoleText)}},
		{16, []Span{span(" M ", RoleWarning), span("internal/tui2/tool_row.go", RoleText)}},
		{17, []Span{span("?? ", RoleAccent), span("specs/tui2-tool-rendering/", RoleText)}},
		{18, []Span{span("A  ", RoleSuccess), span("internal/tool/output.go", RoleText)}},
		{19, []Span{span("D  ", RoleDanger), span("internal/old.go", RoleText)}},
		{20, []Span{span("1fb46a1f4", RoleAccent), span(" Merge pull request #6129 from topcheer/feat/x", RoleText)}},
	}
	for _, tc := range tests {
		got := lines[tc.line]
		if len(got) != len(tc.want) {
			t.Fatalf("line %d = %+v, want %+v", tc.line, got, tc.want)
		}
		for i := range got {
			if got[i].Text != tc.want[i].Text || got[i].Role != tc.want[i].Role {
				t.Fatalf("line %d span %d = %+v, want %+v", tc.line, i, got[i], tc.want[i])
			}
		}
	}
	// A failed call colours unmarked lines red; markers keep their own role.
	err := TerminalLines("boom\nok  \tpkg\t1.0s\n", RoleDanger)
	if err[0][0].Role != RoleDanger || err[1][0].Role != RoleSuccess || err[1][1].Role != RoleDanger {
		t.Fatalf("error tone: %+v", err)
	}
	if plain := PlainLines("a\n  b\n", RoleMuted); len(plain) != 2 || plain[1][0].Text != "  b" || plain[1][0].Role != RoleMuted {
		t.Fatalf("PlainLines = %+v", plain)
	}
}

func TestProseOrOutput(t *testing.T) {
	if b := proseOrOutput("single line", RoleText, true); b.Kind != BlockText {
		t.Fatalf("single line = %+v", b)
	}
	b := proseOrOutput("a\nb", RoleText, false)
	if b.Kind != BlockOutput || b.Lines[1][0].Role != RoleText {
		t.Fatalf("plain panel = %+v", b)
	}
	b = proseOrOutput("ok\n--- FAIL: X", RoleText, true)
	if b.Kind != BlockOutput || b.Lines[0][0].Role != RoleSuccess || b.Lines[1][0].Role != RoleDanger {
		t.Fatalf("terminal panel = %+v", b)
	}
	if b.PlainText() != "ok\n--- FAIL: X" {
		t.Fatalf("PlainText = %q", b.PlainText())
	}
}

func TestCommandOutputPanelsPerFamily(t *testing.T) {
	// Console families colour status words; prose/report families use plain panels.
	blocks, _ := ResultBlocks("run_command", `{}`, "ok  \tpkg\t1.2s\nFAIL\n", false)
	if len(blocks) != 1 || blocks[0].Kind != BlockOutput || blocks[0].Lines[0][0].Role != RoleSuccess || blocks[0].Lines[1][0].Role != RoleDanger {
		t.Fatalf("run_command: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("code_execution", `{}`, "[result summary] ok\nconsole.log(1)\n", false)
	if blocks[0].Kind != BlockOutput {
		t.Fatalf("code_execution: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("mcp__x__y", `{}`, "line a\nline b\n", false)
	if blocks[0].Kind != BlockOutput {
		t.Fatalf("mcp text: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("mcp__x__y", `{}`, "hello", false)
	if blocks[0].Kind != BlockText {
		t.Fatalf("mcp single line: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("glob", `{"pattern":"**/*.go"}`, "a.go\nb.go\n", false)
	if blocks[0].Kind != BlockOutput {
		t.Fatalf("glob: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("send_message", `{"to":"agent-1"}`, "Mailbox message enqueued for agent-1 (not yet read).\n", false)
	if blocks[0].Kind != BlockText || blocks[0].Tone != RoleMuted {
		t.Fatalf("guidance stays plain muted text: %v", blockKinds(blocks))
	}
}
