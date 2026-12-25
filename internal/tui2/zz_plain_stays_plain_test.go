package tui2

import (
	"context"
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// Plain multi-line text keeps its line breaks (cross-review B1, 2026-12-25).
// go-opentui's markdown parser joins the single newlines inside a paragraph
// (a CommonMark soft break) and has no hard-break syntax, so once user rows
// became markdown a user who typed three shell commands or pasted a log saw
// one run-on row where every "\n" used to be a line. A body that carries no
// markdown BLOCK construct is therefore plain text again - the word-wrapped
// text widget, every "\n" a line - in all three message paths (user rows,
// free-text system rows, the tool-row message preview), in the height model
// and the draw. Inline-only markdown goes through the widget only when the
// text has no soft break to lose; a block construct always does, and then its
// prose lines' single breaks are joined like any markdown paragraph. The one
// rule is rendersAsMarkdown (markdown_syntax.go).

// plainCommandsFixture is the canonical plain paste: three shell commands.
const plainCommandsFixture = "cd pkg\ngo build ./...\ngo test ./..."

// plainSystemFixture is a durable free-text system row without markdown: an
// external-wait notice the model wrote as three short lines.
const plainSystemFixture = "[Waiting for external state]\nCI run in progress\nre-check in 3m"

// bodyWidgetName names the measure function a body node carries, so a test
// can tell the text widget from the markdown widget apart independently of
// the heights (both are measure functions).
func bodyWidgetName(n *core.Node) string {
	if n == nil || n.MeasureFunc == nil {
		return ""
	}
	return runtime.FuncForPC(reflect.ValueOf(n.MeasureFunc).Pointer()).Name()
}

// lastRowContaining is rowContaining for the last row holding want.
func lastRowContaining(screen, want string) int {
	last := -1
	for i, line := range strings.Split(screen, "\n") {
		if strings.Contains(line, want) {
			last = i
		}
	}
	return last
}

// consecutiveRows checks that the given texts sit on consecutive screen rows
// (first at rows[0] == row(first), each next one row below) and returns the
// last row.
func consecutiveRows(t *testing.T, screen string, what string, lines []string) int {
	t.Helper()
	prev := -1
	for _, line := range lines {
		row := lastRowContaining(screen, line)
		if row < 0 {
			t.Fatalf("%s: line %q not on screen:\n%s", what, line, screen)
		}
		if prev >= 0 && row != prev+1 {
			t.Fatalf("%s: line %q at row %d, previous line at %d (want consecutive rows):\n%s", what, line, row, prev, screen)
		}
		prev = row
	}
	return prev
}

// TestPlainMultiLineUserTurnKeepsLineBreaks drives the real flow with the
// canonical plain paste, typed live through Submit and restored from history:
// the three commands render on three consecutive rows (the text widget), the
// next row starts exactly one blank row below, and the height model is the
// wrap height - not the markdown height, which joins the lines into one.
// Mutations: drop the plain fallback in userBodyHeight -> RED at the row gap;
// drop it in userBodyNode -> RED at the widget (measure, widget name) and at
// the screen (one run-on row).
func TestPlainMultiLineUserTurnKeepsLineBreaks(t *testing.T) {
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(_ context.Context, _ string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "AFTER-PLAIN"})
		return nil
	}
	sh := New(Options{App: app, SessionName: "plain-user-turn", Backend: backend,
		Messages: []Message{{Role: "user", Text: plainCommandsFixture}}})
	startRun(t, app)
	resizeAfterRun(t, app, sim, 120, 30)
	restored := entryIndexFor(t, app, sh, EntryUser, plainCommandsFixture)
	uiEval(t, app, func() bool { sh.Submit(plainCommandsFixture); return true })
	screen := waitText(t, app, sim, "AFTER-PLAIN")
	live := uiEval(t, app, func() int {
		for i := len(sh.entries) - 1; i >= 0; i-- {
			if sh.entries[i].Kind == EntryUser && sh.entries[i].Text == plainCommandsFixture {
				return i
			}
		}
		return -1
	})
	if restored < 0 || live < 0 || restored == live {
		t.Fatalf("restored index %d, live index %d", restored, live)
	}
	// The height model is the wrap height at every width and differs from the
	// markdown height, for the restored and the live row alike; the built
	// live row's body is the text widget.
	for _, cw := range []int{20, 40, 90} {
		want := wrappedHeight(plainCommandsFixture, cw, textutil.WrapWord)
		if md := sh.markdownHeightWithTables(plainCommandsFixture, cw); md == want {
			t.Fatalf("width %d does not discriminate: wrap and markdown both %d", cw, want)
		}
		for _, idx := range []int{restored, live} {
			if got := sh.entryBodyHeight(sh.entries[idx], cw); got != want {
				t.Fatalf("entry %d: entryBodyHeight(%d) = %d, want the wrap height %d", idx, cw, got, want)
			}
		}
		m := measureEntryBody(t, app, sh, live, cw)
		if !m.ok || m.height != want {
			t.Fatalf("live body measures %+v at %d, want the wrap height %d", m, cw, want)
		}
	}
	built := uiEval(t, app, func() *core.Node { return sh.buildEntryRow(live) })
	body := findNode(built, fmt.Sprintf("tui2.entry.%d.body", live))
	if name := bodyWidgetName(body); !strings.Contains(name, "widgets.(*Text).measure") {
		t.Fatalf("plain user body is not the text widget: %q", name)
	}
	// On screen: three lines, three rows, then one blank row before the reply.
	last := consecutiveRows(t, screen, "live plain turn", []string{"cd pkg", "go build ./...", "go test ./..."})
	if next := rowContaining(screen, "AFTER-PLAIN"); next != last+2 {
		t.Fatalf("reply row at %d, last plain line at %d (want one blank row between):\n%s", next, last, screen)
	}
	if strings.Contains(screen, "cd pkg go build") {
		t.Fatalf("the plain paste was joined into one row:\n%s", screen)
	}
	// The raw text is untouched for export, /find and the tail.
	if sh.entries[live].Text != plainCommandsFixture || sh.entrySearchText(sh.entries[live]) != plainCommandsFixture {
		t.Fatalf("raw plain text changed: %q", sh.entries[live].Text)
	}
}

// TestMarkdownUserTurnsStillRenderMarkdown pins the other side of the rule
// with real turns: inline-only markdown on one line (a backtick) renders as
// markdown; a fenced block renders as markdown; and a mixed paste - prose
// then a fence - takes the markdown path as a whole, so the fence renders as
// code while the prose lines' single breaks are joined (the documented
// trade-off: a block construct forces the markdown path).
func TestMarkdownUserTurnsStillRenderMarkdown(t *testing.T) {
	cases := []struct {
		name string
		text string
		want []string // rendered on screen
		raw  []string // must not reach the screen
	}{
		{"inline one-liner", "fix the `foo` bug", []string{"fix the foo bug"}, []string{"`foo`"}},
		{"fenced block", "```sh\ncd pkg\ngo build ./...\n```", []string{"cd pkg", "go build ./..."}, []string{"```"}},
		{"prose and a fence", "Ran the build\nfrom the pkg dir:\n```\ncd pkg\ngo build ./...\n```\nThen the tests.",
			[]string{"Ran the build from the pkg dir:", "go build ./...", "Then the tests."}, []string{"```"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sim := newSim(t, 120, 30)
			app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
			backend := &fakeBackend{}
			backend.runFn = func(_ context.Context, _ string, req TurnRequest) error {
				req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "AFTER-MD"})
				return nil
			}
			sh := New(Options{App: app, SessionName: "markdown-user-turn", Backend: backend})
			startRun(t, app)
			resizeAfterRun(t, app, sim, 120, 30)
			uiEval(t, app, func() bool { sh.Submit(tc.text); return true })
			screen := waitText(t, app, sim, "AFTER-MD")
			for _, want := range tc.want {
				if !strings.Contains(screen, want) {
					t.Fatalf("markdown turn missing rendered %q:\n%s", want, screen)
				}
			}
			for _, raw := range tc.raw {
				if strings.Contains(screen, raw) {
					t.Fatalf("markdown turn leaked raw %q:\n%s", raw, screen)
				}
			}
			idx := entryIndexFor(t, app, sh, EntryUser, tc.text)
			listW := uiEval(t, app, func() int { return sh.list.Node.Bounds.Inset(sh.list.Node.Style.Padding).W })
			cw := sh.contentWidth(listW)
			wantMD := sh.markdownHeightWithTables(tc.text, cw)
			if got := sh.entryBodyHeight(sh.entries[idx], cw); got != wantMD {
				t.Fatalf("entryBodyHeight = %d at %d, want the markdown height %d", got, cw, wantMD)
			}
			if last, next := rowContaining(screen, tc.want[len(tc.want)-1]), rowContaining(screen, "AFTER-MD"); next != last+2 {
				t.Fatalf("reply row at %d, last markdown line at %d (want one blank row between):\n%s", next, last, screen)
			}
			m := measureEntryBody(t, app, sh, idx, cw)
			if !m.ok || m.height != widgets.MarkdownHeight(tc.text, m.width, sh.markdownOpts(tc.text)) {
				t.Fatalf("body measures %+v at %d, want the markdown height", m, m.width)
			}
		})
	}
}

// TestPlainMultiLineSystemRowKeepsLineBreaks drives the real flow for a
// durable free-text system row without markdown (a SystemRich event, as the
// external-wait notices arrive): its three lines stay three rows, the height
// model is the wrap height (not the markdown height), the body is the text
// widget, and a restored system message of the same text matches at every
// width. Mutations: drop the plain fallback in the EntrySystem height or
// draw -> RED here; the status-notice half is TestPlainSystemNoticeStaysPlain.
func TestPlainMultiLineSystemRowKeepsLineBreaks(t *testing.T) {
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(_ context.Context, _ string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventSystem, Text: plainSystemFixture, SystemRich: true})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "AFTER-SYS"})
		return nil
	}
	sh := New(Options{App: app, SessionName: "plain-system-row", Backend: backend})
	startRun(t, app)
	resizeAfterRun(t, app, sim, 120, 30)
	uiEval(t, app, func() bool { sh.Submit("go"); return true })
	screen := waitText(t, app, sim, "AFTER-SYS")
	live := entryIndexFor(t, app, sh, EntrySystem, plainSystemFixture)
	if live < 0 || sh.entries[live].notice {
		t.Fatalf("rich system row = %d notice=%v, want a durable row", live, sh.entries[live].notice)
	}
	uiEval(t, app, func() bool { sh.AppendMessage(Message{Role: "system", Text: plainSystemFixture}); return true })
	restored := uiEval(t, app, func() int {
		for i := len(sh.entries) - 1; i >= 0; i-- {
			if sh.entries[i].Kind == EntrySystem && sh.entries[i].Text == plainSystemFixture && i != live {
				return i
			}
		}
		return -1
	})
	if restored < 0 {
		t.Fatal("restored plain system row missing")
	}
	// Widths where the two models differ: at 20 and 30 this fixture happens
	// to wrap to the same number of rows either way.
	for _, cw := range []int{40, 60, 90} {
		want := wrappedHeight(plainSystemFixture, cw, textutil.WrapWord)
		if md := sh.markdownHeightWithTablesOpts(plainSystemFixture, cw, sh.mutedMarkdownOpts); md == want {
			t.Fatalf("width %d does not discriminate: wrap and markdown both %d", cw, want)
		}
		for _, idx := range []int{live, restored} {
			if got := sh.entryBodyHeight(sh.entries[idx], cw); got != want {
				t.Fatalf("entry %d: entryBodyHeight(%d) = %d, want the wrap height %d", idx, cw, got, want)
			}
			m := measureEntryBody(t, app, sh, idx, cw)
			if !m.ok || m.height != want {
				t.Fatalf("entry %d: body measures %+v at %d, want the wrap height %d", idx, m, cw, want)
			}
		}
	}
	built := uiEval(t, app, func() *core.Node { return sh.buildEntryRow(live) })
	if name := bodyWidgetName(findNode(built, fmt.Sprintf("tui2.entry.%d.body", live))); !strings.Contains(name, "widgets.(*Text).measure") {
		t.Fatalf("plain system body is not the text widget: %q", name)
	}
	// On screen: three lines, three rows, then one blank row before the reply.
	last := consecutiveRows(t, screen, "plain system row", []string{"[Waiting for external state]", "CI run in progress", "re-check in 3m"})
	if next := rowContaining(screen, "AFTER-SYS"); next != last+2 {
		t.Fatalf("reply row at %d, last system line at %d (want one blank row between):\n%s", next, last, screen)
	}
}

// TestPlainLanchatMessageKeepsLineBreaksInPreview drives the real flow for a
// lanchat send whose message is the plain paste: the collapsed preview shows
// the three commands on three consecutive rows behind the "Message" meta line,
// the plan carries the message as a text item measured by the wrap height
// (no markdown item), the drawn body child is the text widget, and the
// expanded row keeps the lines too. Mutations: map a plain prose body to
// toolBodyMarkdown regardless -> RED at the item kind, the height and the
// screen (one run-on row).
func TestPlainLanchatMessageKeepsLineBreaksInPreview(t *testing.T) {
	sim := newSim(t, 120, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(_ context.Context, _ string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "t1", Name: "lanchat", Arguments: lanchatSendArgs(t, plainCommandsFixture)}})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{ID: "t1", Name: "lanchat"}, Result: "delivered to alice_dev"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "AFTER-TOOL"})
		return nil
	}
	sh := New(Options{App: app, SessionName: "plain-lanchat", Backend: backend})
	startRun(t, app)
	resizeAfterRun(t, app, sim, 120, 40)
	uiEval(t, app, func() bool { sh.Submit("ping alice"); return true })
	screen := waitText(t, app, sim, "AFTER-TOOL")
	// Let the run finish so the stamp row follows the tool row and the
	// preview's layout settles (tool previews are measured asynchronously;
	// the first frame that shows the reply may still be a transitional one).
	waitForUI(t, app, "turn finished", func() bool { return !sh.running })
	screen = waitText(t, app, sim, "Finished at")
	idx := toolEntryIndex(t, app, sh, "lanchat")
	if idx < 0 {
		t.Fatal("lanchat tool row missing")
	}
	cw := sh.toolContentWidth()
	want := wrappedHeight(plainCommandsFixture, cw, textutil.WrapWord)
	if want != 3 {
		t.Fatalf("the fixture wraps to %d rows at %d, want 3", want, cw)
	}
	// Collapsed plan: the message is a text item (cut to the preview budget by
	// lines, like any body text), measured by the wrap height, never a
	// markdown item.
	plan := sh.toolBodyPlanFor(sh.entries[idx], cw)
	var part *toolBodyItem
	for i := range plan.items {
		if plan.items[i].kind == toolBodyMarkdown {
			t.Fatalf("a plain message became a markdown item: %+v", plan.items[i])
		}
		if plan.items[i].kind == toolBodyText && plan.items[i].text == plainCommandsFixture {
			part = &plan.items[i]
		}
	}
	if part == nil {
		t.Fatalf("collapsed plan has no text item for the message: %+v", plan.items)
	}
	if got := sh.toolItemHeight(*part, cw); got != want {
		t.Fatalf("plain message item measures %d at %d, want the wrap height %d", got, cw, want)
	}
	if !plainToolBodyDrawn(t, app, sh, idx, want) {
		t.Fatal("no body child of the collapsed row is the text widget measuring the plain message")
	}
	// On screen (collapsed): the meta line, then the three commands on three
	// consecutive rows.
	for _, want := range []string{"Message  \u00b7", "cd pkg", "go build ./...", "go test ./..."} {
		if !strings.Contains(screen, want) {
			t.Fatalf("lanchat row missing rendered %q:\n%s", want, screen)
		}
	}
	consecutiveRows(t, screen, "plain lanchat preview", []string{"cd pkg", "go build ./...", "go test ./..."})
	// Expanded: the same text item, the same lines.
	uiEval(t, app, func() bool { sh.entries[idx].Tool.Expanded = true; sh.refreshEntry(sh.entries[idx]); return true })
	full := sh.toolBodyPlanFor(sh.entries[idx], cw)
	var fullPart *toolBodyItem
	for i := range full.items {
		if full.items[i].kind == toolBodyMarkdown {
			t.Fatalf("expanded plan turns the plain message into markdown: %+v", full.items[i])
		}
		if full.items[i].kind == toolBodyText && full.items[i].text == plainCommandsFixture {
			fullPart = &full.items[i]
		}
	}
	if fullPart == nil || sh.toolItemHeight(*fullPart, cw) != want {
		t.Fatalf("expanded plain message item = %v", fullPart != nil)
	}
	if !plainToolBodyDrawn(t, app, sh, idx, want) {
		t.Fatal("no body child of the expanded row is the text widget measuring the plain message")
	}
}

// TestRendersAsMarkdownTruthTable pins the rule itself: a block construct
// makes the body markdown whatever its line breaks; inline-only markdown does
// so only without a soft break; plain multi-line text, inline markdown with a
// soft break and markdown-looking plain text stay plain. Mutations: drop the
// block arm -> RED at every block case; drop the soft-break arm -> RED at the
// soft-break cases; treat "_" like "*" (no word flanking) -> RED at the
// snake_case cases; trim lines before the soft-break check -> RED at CRLF.
func TestRendersAsMarkdownTruthTable(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		// Block constructs -> markdown, whatever the line breaks.
		{"fence", "```go\nfmt.Println(1)\n```", true},
		{"tilde fence", "~~~\nraw\n~~~", true},
		{"bullets", "- one\n- two", true},
		{"star bullet", "* one\n* two", true},
		{"plus bullet", "+ one", true},
		{"ordered", "1. one\n2) two", true},
		{"heading", "## Title", true},
		{"quote", "> quoted\n> more", true},
		{"table", "| a | b |\n|---|---|\n| 1 | 2 |", true},
		{"table row only", "| a | b |", true},
		{"rule dashes", "---", true},
		{"rule stars", "***", true},
		{"html block", "<details>\n<summary>more</summary>\n</details>", true},
		{"html comment", "<!-- note -->\nafter", true},
		{"list indented three spaces", "   - item", true},
		{"prose and a fence (the prose's breaks are joined)", "Ran the build\nfrom the pkg dir:\n```\ncd pkg\n```\nThen the tests.", true},
		// Inline-only markdown without a soft break -> markdown.
		{"one line, a backtick", "fix the `foo` bug", true},
		{"link", "see [docs](https://example.com/a)", true},
		{"image", "![img](https://example.com/a.png)", true},
		{"star emphasis", "*em* and **strong**", true},
		{"underscore emphasis", "_em_", true},
		{"autolink", "see <https://example.com> now", true},
		{"bare url", "deployed to https://example.com/app", true},
		{"inline, blank-line paragraphs", "a `b`\n\nc *d*", true},
		{"inline, trailing newline", "fix the `foo` bug\n", true},
		// A soft break wins over inline markdown -> plain.
		{"inline with a soft break", "line one\nline two with `code`", false},
		{"links on consecutive lines", "see [a](https://example.com)\nand [b](https://example.com)", false},
		// Plain -> plain.
		{"plain commands", "cd pkg\ngo build ./...\ngo test ./...", false},
		{"plain commands, CRLF", "cd pkg\r\ngo build ./...", false},
		{"snake_case", "a_b c_d", false},
		{"snake_case with a trailing underscore", "ids are a_1 b_2 c_", false},
		{"log line", "[INFO] started", false},
		{"arithmetic", "2.5 + 3", false},
		{"spaced asterisks", "2 * 3 * 4", false},
		{"blank-line paragraphs only", "para one\n\npara two", false},
		{"tree diagram line", ".\n|-- src\n|-- internal", false},
		{"no leading pipe", "a | b", false},
		{"angle brackets that are not links", "<nil> and <-ch", false},
		{"hashtag", "#hashtag and #123", false},
		{"list indented four spaces", "    - not a list", false},
		{"windows path", "C:\\path\\to\\file", false},
		{"empty", "", false},
		{"blank", "   \n\n", false},
	}
	for _, tc := range cases {
		if got := rendersAsMarkdown(tc.text); got != tc.want {
			t.Errorf("%s: rendersAsMarkdown = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// plainToolBodyDrawn reports whether a body child of the built row is the
// text widget measuring to height (the plain message item).
func plainToolBodyDrawn(t *testing.T, app *opentui.App, sh *Shell, idx, height int) bool {
	t.Helper()
	return uiEval(t, app, func() bool {
		row := sh.buildEntryRow(idx)
		content := findNode(row, fmt.Sprintf("tui2.entry.%d.content", idx))
		if content == nil {
			return false
		}
		var walk func(n *core.Node) bool
		walk = func(n *core.Node) bool {
			if strings.Contains(bodyWidgetName(n), "widgets.(*Text).measure") {
				if _, h := n.MeasureFunc(n, sh.toolContentWidth()); h == height {
					return true
				}
			}
			for _, c := range n.ChildNodes {
				if walk(c) {
					return true
				}
			}
			return false
		}
		return walk(content)
	})
}
