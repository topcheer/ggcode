// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package chat

import (
	"os"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
)

// ---- from issue995_test.go ----

func simulateTerminalTabExpand(s string) string {
	var b strings.Builder
	col := 0
	for _, r := range s {
		switch r {
		case '\t':
			next := (col/8 + 1) * 8
			for i := col; i < next; i++ {
				b.WriteByte(' ')
			}
			col = next
		case '\n':
			b.WriteByte('\n')
			col = 0
		default:
			b.WriteRune(r)
			col++
		}
	}
	return b.String()
}

func TestIssue995ErrorBodyTabAndCRNormalized(t *testing.T) {

	raw := "./foo.go:12:3: undefined: x\r\n\tif x != nil {\n\t^\n"
	item := &BaseToolItem{}
	item.SetResult(raw, true)
	item.styles = DefaultStyles()

	const width = 40
	rendered := item.RenderBody(width)

	plain := stripANSI(rendered)
	for _, line := range strings.Split(plain, "\n") {
		if strings.ContainsRune(line, '\t') {
			t.Errorf("raw TAB survived error-body render: %q", line)
		}
		if strings.ContainsRune(line, '\r') {
			t.Errorf("raw CR survived error-body render: %q", line)
		}

		expanded := simulateTerminalTabExpand(line)
		if n := utf8Len(expanded); n > width {
			t.Errorf("terminal-expanded error line = %d cols, exceeds width %d: %q", n, width, expanded)
		}
	}
}

func utf8Len(s string) int { return len([]rune(s)) }

func TestIssue995ErrorBodyStillWraps(t *testing.T) {
	item := &BaseToolItem{}
	item.SetResult(strings.Repeat("x", 100), true)
	item.styles = DefaultStyles()
	rendered := item.RenderBody(40)
	plain := stripANSI(rendered)
	for _, line := range strings.Split(plain, "\n") {
		if utf8Len(line) > 40 {
			t.Errorf("plain error line not wrapped: %d cols", utf8Len(line))
		}
	}
}

func TestSystemItemTabWidthInvariant(t *testing.T) {
	st := DefaultStyles()
	msgs := []string{
		"Running verification: `make verify-ci`…",
		"❌ [Verification failed: `go test ./...`]\n```\nFAIL\tgithub.com/topcheer/ggcode/internal/agent [build failed]\nok\tgithub.com/topcheer/ggcode/internal/chat\t0.6s\n```",
		"✅ [Verification passed: `go build ./...`]",
	}
	for _, msg := range msgs {
		for _, w := range []int{30, 40, 60, 80, 120} {
			it := NewSystemItem("id", msg, st)
			r := it.Render(w)
			h := it.Height(w)
			phys := len(splitVisualLines(r))
			if h != phys {
				t.Errorf("width=%d: Height=%d != physical=%d", w, h, phys)
			}
			for i, ln := range strings.Split(r, "\n") {
				if vw := lipgloss.Width(ln); vw > w {
					shown := ln
					if len(shown) > 50 {
						shown = shown[:50]
					}
					t.Errorf("width=%d line %d overflows: %d > %d: %q", w, i, vw, w, shown)
				}
			}
		}
	}
}

func TestWrapLinesChokePointNormalization(t *testing.T) {
	cases := []struct {
		name string
		in   string
		w    int
	}{
		{"bare CR becomes newline", "progress 50%\rprogress 99%", 40},
		{"CRLF normalized", "line one\r\nline two", 40},
		{"tab expanded", "FAIL\tgithub.com/x/y", 20},
		{"tabs in code", "func main() {\n\treturn\n}", 20},
		{"mixed", "ok\tpkg\t0.5s\rFAIL\tpkg2", 30},
	}
	for _, c := range cases {
		got := wrapLines(c.in, c.w)
		for i, ln := range got {
			if strings.ContainsRune(ln, '\t') {
				t.Errorf("%s: line %d still contains TAB: %q", c.name, i, ln)
			}
			if strings.ContainsRune(ln, '\r') {
				t.Errorf("%s: line %d still contains CR: %q", c.name, i, ln)
			}
			if vw := lipgloss.Width(ln); vw > c.w {
				t.Errorf("%s: line %d width %d > %d: %q", c.name, i, vw, c.w, ln)
			}
		}
	}
}

func TestUserItemTabAndCRInvariant(t *testing.T) {
	st := DefaultStyles()
	texts := []string{
		"func main() {\n\tif true {\n\t\tfmt.Println(\"hi\")\n\t}\n}",
		"npm output\rdone\r100%",
		"M\tinternal/chat/messages.go\n??\tnew.go",
	}
	for _, txt := range texts {
		for _, w := range []int{30, 40, 60, 80} {
			it := NewUserItem("id", txt, st)
			r := it.Render(w)
			if h, phys := it.Height(w), len(splitVisualLines(r)); h != phys {
				t.Errorf("width=%d: Height=%d != physical=%d", w, h, phys)
			}
			for i, ln := range strings.Split(r, "\n") {
				if vw := lipgloss.Width(ln); vw > w {
					shown := ln
					if len(shown) > 50 {
						shown = shown[:50]
					}
					t.Errorf("width=%d line %d overflows: %d > %d: %q", w, i, vw, w, shown)
				}
			}
		}
	}
}

// ---- from zz_pr6195_edit_alias_test.go ----

// #6195: the tool row's edit-diff body decodes old_text / new_text only; the
// raw arguments it keeps may still carry the camelCase / Anthropic aliases,
// and an aliased edit rendered as +0 -0.
func TestRenderEditDiffReadsEditKeyAliases(t *testing.T) {
	item := func(rawArgs string) *BaseToolItem {
		b := NewBaseToolItem("id-6195", "edit_file", StatusSuccess, "a.go", DefaultStyles())
		b.rawArgs = rawArgs
		b.fileBodyMode = "editdiff"
		return b
	}
	const canonical = `{"file_path":"/x/a.go","old_text":"a\nb","new_text":"c"}`
	want := item(canonical).renderEditDiff()
	if !strings.Contains(want, "-2") || !strings.Contains(want, "+1") {
		t.Fatalf("canonical renderEditDiff = %q, want the +1 -2 counts", want)
	}
	for _, args := range []string{
		`{"file_path":"/x/a.go","oldText":"a\nb","newText":"c"}`,
		`{"file_path":"/x/a.go","old_string":"a\nb","new_string":"c"}`,
	} {
		if got := item(args).renderEditDiff(); got != want {
			t.Errorf("renderEditDiff(%s) = %q, want %q", args, got, want)
		}
	}
	multi := item(`{"files":[{"path":"/x/a.go","edits":[{"oldText":"a\nb","newText":"c"}]}]}`).renderEditDiff()
	if !strings.Contains(multi, "-2") || !strings.Contains(multi, "+1") {
		t.Errorf("camelCase multi_file_edit renderEditDiff = %q, want the +1 -2 counts", multi)
	}
}

// ---- from zz_system_markdown_test.go ----

func TestSystemItemMarkdownRendersBold(t *testing.T) {
	item := NewSystemItem("sys-md", "**开局核查**: `total_open=41` 判据", Styles{})
	item.SetMarkdown(true)
	rendered := item.Render(120)
	// Markdown pipeline signal: inline-code backticks are consumed even under
	// the NoTTY style config (test stdout is not a terminal). Bold literals
	// (** **) survive only in NoTTY mode, which is the pre-existing global
	// behavior shared with AssistantItem, not specific to SystemItem.
	if strings.Contains(rendered, "`total_open=41`") {
		t.Fatalf("markdown item still renders literal backticks:\n%s", rendered)
	}
	if !strings.Contains(rendered, "total_open=41") {
		t.Fatalf("markdown item lost content:\n%s", rendered)
	}
}

func TestSystemItemPlainKeepsRaw(t *testing.T) {
	item := NewSystemItem("sys-plain", "[Strategist unavailable (x) - autopilot stopping]", Styles{})
	rendered := item.Render(120)
	if !strings.Contains(rendered, "[Strategist unavailable") {
		t.Fatalf("plain item lost text:\n%s", rendered)
	}
	// plain items must not gain markdown box padding artifacts
	if strings.Contains(rendered, "──") {
		t.Fatalf("plain item unexpectedly markdown-rendered:\n%s", rendered)
	}
}

func TestSystemItemMarkdownZeroWidthSafe(t *testing.T) {
	item := NewSystemItem("sys-narrow", "**bold** text", Styles{})
	item.SetMarkdown(true)
	rendered := item.Render(12)
	if rendered == "" {
		t.Fatal("narrow markdown render produced empty output")
	}
}

// ---- from zz_watermark_test.go ----

// Watermark default + env escape hatch (#watermark-250).
func TestDefaultMaxItems250(t *testing.T) {
	os.Unsetenv("GGCODE_CHAT_MAX_ITEMS")
	if DefaultMaxItems != 250 {
		t.Fatalf("DefaultMaxItems = %d, want 250", DefaultMaxItems)
	}
	if got := defaultMaxItems(); got != 250 {
		t.Fatalf("defaultMaxItems() = %d, want 250", got)
	}
}

func TestMaxItemsEnvOverride(t *testing.T) {
	t.Setenv("GGCODE_CHAT_MAX_ITEMS", "5000")
	if got := defaultMaxItems(); got != 5000 {
		t.Fatalf("env override = %d, want 5000", got)
	}
	t.Setenv("GGCODE_CHAT_MAX_ITEMS", "0")
	if got := defaultMaxItems(); got != 250 {
		t.Fatalf("env=0 must fall back to default, got %d", got)
	}
	t.Setenv("GGCODE_CHAT_MAX_ITEMS", "garbage")
	if got := defaultMaxItems(); got != 250 {
		t.Fatalf("invalid env must fall back to default, got %d", got)
	}
}

// Trim keeps the tail: at the 250 watermark the newest items (including an
// in-flight streaming item appended last) survive and old ones drop.
func TestTrimAtWatermarkKeepsTail(t *testing.T) {
	os.Unsetenv("GGCODE_CHAT_MAX_ITEMS")
	l := NewList(80, 20)
	l.SetMaxItems(10) // small watermark to exercise the same path
	for i := 0; i < 20; i++ {
		l.Append(NewSystemItem(string(rune('a'+i)), "x", Styles{}))
	}
	l.mu.RLock()
	n := len(l.items)
	first := l.items[0].ID()
	last := l.items[n-1].ID()
	l.mu.RUnlock()
	if n != 8 { // steady state: 11 -> trim to 7, +4 appends -> 11 -> trim to 7, +1 = 8
		t.Fatalf("len = %d, want 8", n)
	}
	if first != "m" || last != "t" { // oldest kept = index 12 after final trim
		t.Fatalf("tail not kept: first=%s last=%s", first, last)
	}
}
