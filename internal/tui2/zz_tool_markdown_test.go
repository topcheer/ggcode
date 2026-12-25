package tui2

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/textutil"
)

// Tool-row previews of message-bearing arguments render as markdown (owner
// addendum 3, 2026-12-25): a lanchat send row used to show the message as one
// run-on plain block with visible backticks and no paragraph breaks. The
// "Message <middle dot> <size>" meta line stays; the body is the markdown
// widget in the tool tone, cut to the collapsed preview budget
// (toolPreviewLines) and whole again when the row is expanded. The tool layer
// decides which argument keys are prose (toolpkg proseArgKeys: message, task,
// description, prompt, note, question); results keep their rendering.

// lanchatMessageFixture is a long DM with every markdown shape: paragraphs, a
// bulleted list with inline code and bold, a fenced block, a link, and enough
// trailing detail to overflow the preview budget.
func lanchatMessageFixture() string {
	var sb strings.Builder
	sb.WriteString("NEW OWNER REQUEST\n\nPlease:\n\n")
	sb.WriteString("- render `widgets.NewText` rows as markdown\n")
	sb.WriteString("- keep the **queued** header and the cancelled one\n\n")
	sb.WriteString("```go\nadd(s.newMarkdownNode(id, e.Text))\n```\n\n")
	sb.WriteString("See [the guide](https://example.com/a/very/long/url/that/wraps/around/at/narrow/widths).\n\n")
	for i := 0; i < 6; i++ {
		fmt.Fprintf(&sb, "Detail %d: a line of context that is long enough to wrap at the preview width, with `code_%d` in it.\n\n", i, i)
	}
	return strings.TrimRight(sb.String(), "\n")
}

func lanchatSendArgs(t *testing.T, message string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"action": "send", "to": "alice_dev", "message": message})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func toolEntryIndex(t *testing.T, app *opentui.App, sh *Shell, name string) int {
	t.Helper()
	return uiEval(t, app, func() int {
		for i, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.Name == name {
				return i
			}
		}
		return -1
	})
}

// tailOf returns the last n runes of s, for cut-marker messages.
func tailOf(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}

// screenLine returns screen row i (0-based) of the captured screen text,
// clipped to the transcript column (the sidebar border runs down every row).
func screenLine(screen string, i int) string {
	lines := strings.Split(screen, "\n")
	if i < 0 || i >= len(lines) {
		return ""
	}
	if r := []rune(lines[i]); len(r) > 50 {
		return string(r[:50])
	}
	return lines[i]
}

// measureBodyMarkdownNodes measures every body child of the built row that
// has a measure function and returns the one measuring to the given height
// with the tool markdown options, if any.
func measureBodyMarkdownNodes(t *testing.T, app *opentui.App, sh *Shell, idx int, avail int, want int) bool {
	t.Helper()
	return uiEval(t, app, func() bool {
		row := sh.buildEntryRow(idx)
		body := findNode(row, fmt.Sprintf("tui2.entry.%d.content", idx))
		if body == nil {
			return false
		}
		for _, child := range body.ChildNodes {
			if child.MeasureFunc == nil {
				continue
			}
			if _, h := child.MeasureFunc(child, avail); h == want {
				return true
			}
		}
		return false
	})
}

// TestToolRowMessageArgumentRendersMarkdown drives the real flow: a backend
// run streams a lanchat send call with a long markdown message and its
// result, then an assistant text. On screen the collapsed row shows the meta
// line and the message rendered as markdown (bullets, the code gutter, the
// link text; never a raw backtick, fence or URL); the collapsed body stays
// within the preview budget with lines hidden behind it; the plan's markdown
// item measures with the widget; expanding the row shows the whole rendered
// body; paragraph breaks are kept (two paragraphs are three rows).
// Mutations: map BlockMarkdown to a plain text block -> RED (raw markers on
// screen, paragraphs measure 2 instead of 3, the item kind is missing);
// measure with wrappedHeight -> RED at the plan height; never cut the item ->
// RED at the budget.
func TestToolRowMessageArgumentRendersMarkdown(t *testing.T) {
	sim := newSim(t, 120, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	msg := lanchatMessageFixture()
	backend := &fakeBackend{}
	backend.runFn = func(_ context.Context, _ string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "t1", Name: "lanchat", Arguments: lanchatSendArgs(t, msg)}})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{ID: "t1", Name: "lanchat"}, Result: "delivered to alice_dev"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "AFTER-TOOL"})
		return nil
	}
	sh := New(Options{App: app, SessionName: "tool-markdown", Backend: backend})
	startRun(t, app)
	resizeAfterRun(t, app, sim, 120, 40)
	uiEval(t, app, func() bool { sh.Submit("ping alice"); return true })
	screen := waitText(t, app, sim, "AFTER-TOOL")
	// Let the run finish so the stamp row follows the tool row on screen.
	waitForUI(t, app, "turn finished", func() bool { return !sh.running })
	screen = waitText(t, app, sim, "Finished at")
	// Collapsed: the meta line and the message head render as markdown; the
	// result line sits behind the preview.
	for _, want := range []string{"Message  \u00b7", "NEW OWNER REQUEST", "Please:", "\u2022 render "} {
		if !strings.Contains(screen, want) {
			t.Fatalf("lanchat row missing rendered %q:\n%s", want, screen)
		}
	}
	// The row header still shows the raw argument JSON (DescribeTool has no
	// lanchat describer; pre-existing), so the leak check covers the markers
	// the truncated header cannot contain.
	for _, raw := range []string{"`widgets.NewText`", "**queued**", "```", "https://example.com", "delivered to alice_dev"} {
		if strings.Contains(screen, raw) {
			t.Fatalf("lanchat row leaked %q:\n%s", raw, screen)
		}
	}
	idx := toolEntryIndex(t, app, sh, "lanchat")
	if idx < 0 {
		t.Fatal("lanchat tool row missing")
	}
	cw := sh.toolContentWidth()
	// Collapsed: within the preview budget, lines hidden, one markdown item
	// measured with the widget and marked as cut.
	plan := sh.toolBodyPlanFor(sh.entries[idx], cw)
	var part *toolBodyItem
	for i := range plan.items {
		if plan.items[i].kind == toolBodyMarkdown {
			part = &plan.items[i]
		}
	}
	if part == nil {
		t.Fatalf("collapsed plan has no markdown item: %+v", plan.items)
	}
	if plan.height > toolPreviewLines {
		t.Fatalf("collapsed body height %d exceeds the preview budget %d", plan.height, toolPreviewLines)
	}
	if plan.hidden <= 0 {
		t.Fatalf("a long message must hide lines behind the preview, hidden=%d", plan.hidden)
	}
	wantH := sh.markdownHeightWithTablesOpts(part.text, cw, sh.toolMarkdownOpts)
	if got := sh.toolItemHeight(*part, cw); got != wantH {
		t.Fatalf("preview markdown item height %d, want the widget's %d", got, wantH)
	}
	if !strings.HasSuffix(part.text, "\u2026") {
		t.Fatalf("preview markdown item is not marked as cut: %q", tailOf(part.text, 40))
	}
	// The row after the tool row starts one blank row below the preview's cut
	// marker (the last line the collapsed body shows): the height model equals
	// the rendered height.
	cut := -1
	rows := strings.Split(screen, "\n")
	for i := range rows {
		if strings.HasPrefix(strings.TrimSpace(screenLine(screen, i)), "\u2026") && i > 5 {
			cut = i
		}
	}
	if cut < 0 || strings.TrimSpace(screenLine(screen, cut+1)) != "" || strings.TrimSpace(screenLine(screen, cut+2)) == "" {
		t.Fatalf("the row after the tool row is not one blank row below the cut marker (cut at %d):\n%s", cut, screen)
	}
	// Expanded: the whole message renders - the fenced block's gutter line and
	// the link text included - still without raw markers.
	uiEval(t, app, func() bool { sh.entries[idx].Tool.Expanded = true; sh.refreshEntry(sh.entries[idx]); return true })
	screen = waitText(t, app, sim, "1 add(s.newMarkdownNode(id, e.Text))")
	for _, want := range []string{"the guide.", "Detail 5:", "delivered to alice_dev"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("expanded lanchat row missing rendered %q:\n%s", want, screen)
		}
	}
	for _, raw := range []string{"```", "https://example.com", "**queued**"} {
		if strings.Contains(screen, raw) {
			t.Fatalf("expanded lanchat row leaked raw markdown %q:\n%s", raw, screen)
		}
	}
	// The expanded plan: the whole message as one markdown item measured with
	// the widget, taller than the preview.
	full := sh.toolBodyPlanFor(sh.entries[idx], cw)
	var fullMD *toolBodyItem
	for i := range full.items {
		if full.items[i].kind == toolBodyMarkdown {
			fullMD = &full.items[i]
		}
	}
	if fullMD == nil || fullMD.text != msg {
		t.Fatalf("expanded plan markdown item = %v", fullMD != nil)
	}
	if got, want := sh.toolItemHeight(*fullMD, cw), sh.markdownHeightWithTablesOpts(msg, cw, sh.toolMarkdownOpts); got != want {
		t.Fatalf("expanded markdown item height %d, want the widget's %d", got, want)
	}
	if full.height <= plan.height {
		t.Fatalf("expanded height %d did not grow past the preview %d", full.height, plan.height)
	}
	// The built row draws that item with the markdown widget: a body child
	// measures to the widget's height for the full message.
	if !measureBodyMarkdownNodes(t, app, sh, idx, cw, sh.markdownHeightWithTablesOpts(msg, cw, sh.toolMarkdownOpts)) {
		t.Fatal("no body child of the expanded row measures as the markdown widget")
	}
	// Paragraph breaks survive: two paragraphs are three rows, not two.
	two := "First paragraph.\n\nSecond paragraph."
	if got := sh.markdownHeightWithTablesOpts(two, cw, sh.toolMarkdownOpts); got != 3 {
		t.Fatalf("two paragraphs measure %d rows, want 3 (a blank row between)", got)
	}
	if got := wrappedHeight(two, cw, textutil.WrapWord); got != 3 {
		// Plain text keeps the blank line too; the discriminating signals are
		// the raw markers and the item kind above.
		t.Logf("plain wrap height of two paragraphs is %d", got)
	}
}
