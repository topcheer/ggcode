package tui2

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// numberedLines builds "prefix-01\nprefix-02\n..." so a body has a unique
// marker on every line.
func numberedLines(n int, prefix string) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "%s-%02d\n", prefix, i)
	}
	return b.String()
}

// searchHits builds "a.go:N: needle hit-NN" lines, the grep result shape.
func searchHits(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "a.go:%d: needle hit-%02d\n", i, i)
	}
	return b.String()
}

// resizeAfterRun reapplies the requested geometry after app.Run (which re-inits
// the tcell sim at 80x25) so width/height-sensitive assertions really run.
func resizeAfterRun(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, w, h int) {
	t.Helper()
	resizeSim(t, sim, w, h)
	waitForUI(t, app, "terminal resized", func() bool { return app.Root().Bounds.W == w && app.Root().Bounds.H == h })
}

func reasoningEntries(sh *Shell) []*Entry {
	var out []*Entry
	for _, e := range sh.entries {
		if e.Kind == EntryReasoning {
			out = append(out, e)
		}
	}
	return out
}

// --- A. Thinking -------------------------------------------------------------

// TestExpandedThinkingRendersMarkdown expands a thinking row on the real
// screen: emphasis and lists render as markdown (bold run, bullet markers,
// no literal ** or "- "), the body is not italicised as a whole block, and
// the next entry starts exactly one row height below it.
func TestExpandedThinkingRendersMarkdown(t *testing.T) {
	sim := newSim(t, 110, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventReasoning, Text: "Plan **bold** move\n\n- step one\n- step two\n"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "ANSWER"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "think-md", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	resizeAfterRun(t, app, sim, 110, 40)
	typeAndEnter(sim, "go")
	text := waitText(t, app, sim, "ANSWER")
	waitForUI(t, app, "turn completes", func() bool { return !sh.running })
	if strings.Contains(text, "step one") {
		t.Fatalf("thinking body must stay collapsed by default:\n%s", text)
	}

	y := rowContaining(text, "Thinking")
	if y < 0 {
		t.Fatalf("thinking header missing:\n%s", text)
	}
	clickCell(t, sim, 40, y)
	text = waitText(t, app, sim, "step one")
	for _, bad := range []string{"**", "- step"} {
		if strings.Contains(text, bad) {
			t.Fatalf("expanded thinking leaked markdown markup %q:\n%s", bad, text)
		}
	}
	for _, want := range []string{"bold move", "\u2022 step one", "\u2022 step two"} {
		if rowContaining(text, want) < 0 {
			t.Fatalf("expanded thinking missing %q:\n%s", want, text)
		}
	}
	boldStyle, ok := cellStyleAt(sim, rowContaining(text, "bold move"), "bold")
	if !ok {
		t.Fatalf("could not read the bold run style:\n%s", text)
	}
	_, _, boldAttrs := boldStyle.Decompose()
	stepStyle, okStep := cellStyleAt(sim, rowContaining(text, "step one"), "step one")
	if !okStep {
		t.Fatalf("could not read the step style:\n%s", text)
	}
	_, _, stepAttrs := stepStyle.Decompose()
	if boldAttrs&tcell.AttrBold == 0 {
		t.Fatalf("**bold** did not render bold (attrs=%v):\n%s", boldAttrs, text)
	}
	if stepAttrs&tcell.AttrItalic != 0 {
		t.Fatalf("thinking body rendered as an italic block (attrs=%v):\n%s", stepAttrs, text)
	}

	// Height: the assistant row starts exactly one thinking-row height below
	// the thinking body's first line, so nothing is clipped or overlapped.
	thinking := reasoningEntries(sh)[0]
	bodyY := rowContaining(text, "Plan bold move")
	answerY := rowContaining(text, "ANSWER")
	want := uiEval(t, app, func() int {
		return sh.entryHeight(sh.entryIndex(thinking), listInnerWidth(sh))
	})
	if bodyY < 0 || answerY != bodyY+want {
		t.Fatalf("assistant row at %d, want %d (body %d + height %d):\n%s", answerY, bodyY+want, bodyY, want, text)
	}
}

// TestThinkingHeaderTicksThenFreezes covers the duration lifecycle: while the
// block is open the 1s ticker (shortened here) refreshes a live elapsed
// suffix; the first assistant delta freezes it to ReasoningDuration and the
// header then reads exactly that frozen value.
func TestThinkingHeaderTicksThenFreezes(t *testing.T) {
	sim := newSim(t, 110, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventReasoning, Text: "considering the request"})
		select {
		case <-time.After(350 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "DONE"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "think-timer", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	resizeAfterRun(t, app, sim, 110, 30)
	uiEval(t, app, func() bool { sh.elapsedTickInterval = 40 * time.Millisecond; return true })
	typeAndEnter(sim, "go")

	// Live elapsed: the screen gains "Thinking 0.<x>s" without any new delta.
	text := waitText(t, app, sim, "Thinking 0.")
	blocks := uiEval(t, app, func() []*Entry { return reasoningEntries(sh) })
	if len(blocks) != 1 {
		t.Fatalf("reasoning entries = %d, want 1", len(blocks))
	}
	open := blocks[0]
	if open.ReasoningStarted.IsZero() || open.ReasoningDuration != 0 {
		t.Fatalf("open reasoning should have a start but no frozen duration: %+v", open)
	}
	if !strings.Contains(strings.Split(text, "\n")[rowContaining(text, "Thinking 0.")], "Thinking") {
		t.Fatalf("live header row malformed:\n%s", text)
	}

	waitText(t, app, sim, "DONE")
	waitForUI(t, app, "turn completes", func() bool { return !sh.running })
	if open.ReasoningDuration < 300*time.Millisecond {
		t.Fatalf("frozen reasoning duration = %v, want the measured ~350ms", open.ReasoningDuration)
	}
	want := "Thinking " + formatToolDuration(open.ReasoningDuration)
	if got := uiEval(t, app, func() string { return sh.entryHeader(open) }); got != want {
		t.Fatalf("frozen header = %q, want %q", got, want)
	}
	if strings.Contains(want, "chars") {
		t.Fatalf("timed thinking must not show the size fallback: %q", want)
	}
}

// TestThinkingFreezesWhenToolCallStarts: a tool call ends the open block, and
// reasoning that follows the tool result starts a second, separately timed
// block.
func TestThinkingFreezesWhenToolCallStarts(t *testing.T) {
	sim := newSim(t, 110, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventReasoning, Text: "first"})
		// Deltas are coalesced into one buffer per flush, so give the UI thread
		// a moment between the stages (a real stream has network gaps).
		pause := func() {
			select {
			case <-time.After(40 * time.Millisecond):
			case <-ctx.Done():
			}
		}
		pause()
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "t1", Name: "run_command", Arguments: []byte(`{"command":"true"}`)}})
		pause()
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{ID: "t1", Name: "run_command"}, Result: "ok"})
		pause()
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventReasoning, Text: "second"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "think-tool", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	resizeAfterRun(t, app, sim, 110, 30)
	typeAndEnter(sim, "go")
	// Wait for the stream itself rather than a bare "ok": the default screen
	// can already contain that substring, and the entries only exist once the
	// deltas have been flushed and the turn has finished.
	waitForUI(t, app, "turn starts", func() bool { return sh.running })
	waitForUI(t, app, "both reasoning blocks", func() bool { return len(reasoningEntries(sh)) == 2 })
	waitText(t, app, sim, "ok")
	waitForUI(t, app, "turn completes", func() bool { return !sh.running })
	blocks := uiEval(t, app, func() []*Entry { return reasoningEntries(sh) })
	if len(blocks) != 2 || blocks[0].Text != "first" || blocks[1].Text != "second" {
		t.Fatalf("reasoning blocks = %+v, want first/second around the tool call", blocks)
	}
	if blocks[0].ReasoningDuration <= 0 || blocks[1].ReasoningDuration <= 0 {
		t.Fatalf("both blocks should be frozen with a duration: %+v", blocks)
	}
	if blocks[1].ReasoningStarted.Before(blocks[0].ReasoningStarted) {
		t.Fatalf("second block started before the first: %v < %v", blocks[1].ReasoningStarted, blocks[0].ReasoningStarted)
	}
}

// TestRestoredThinkingHeaderUsesCharsAndLocalizes pins the no-timing fallback
// and its zh translation.
func TestRestoredThinkingHeaderUsesCharsAndLocalizes(t *testing.T) {
	sh := toolRowTestShell()
	e := &Entry{Kind: EntryReasoning, Text: "I should list the directory."}
	if got := sh.entryHeader(e); got != "Thinking \u00b7 28 chars" {
		t.Fatalf("restored thinking header = %q", got)
	}
	e.Text = "x"
	if got := sh.entryHeader(e); got != "Thinking \u00b7 1 char" {
		t.Fatalf("singular thinking header = %q", got)
	}
	sh.language = "zh"
	if got := sh.entryHeader(e); got != "\u601d\u8003 \u00b7 1 \u5b57\u7b26" {
		t.Fatalf("zh thinking header = %q", got)
	}
	sh.language = ""
	e.Text = "timed"
	e.ReasoningStarted = time.Now().Add(-250 * time.Millisecond)
	e.ReasoningDuration = 250 * time.Millisecond
	if got := sh.entryHeader(e); got != "Thinking 0.2s" {
		t.Fatalf("timed thinking header = %q", got)
	}
}

// --- B. Tool rows: 12-line preview --------------------------------------------

func itemHeightSum(sh *Shell, e *Entry, cw int) int {
	total := 0
	for _, item := range sh.toolBodyItems(e) {
		total += sh.toolItemHeight(item, cw)
	}
	return total
}

// TestToolPreviewCapsBodyAtTwelveLines is the unit contract: a collapsed row
// never measures more than toolPreviewLines, advertises the hidden lines
// with "+N lines · click", and expands to the full height without a suffix.
func TestToolPreviewCapsBodyAtTwelveLines(t *testing.T) {
	sh := toolRowTestShell()
	if toolPreviewLines != 12 {
		t.Fatalf("toolPreviewLines = %d, want 12", toolPreviewLines)
	}
	e := &Entry{Kind: EntryTool, Tool: ToolState{Name: "read_file", Args: `{"path":"big.txt"}`, Result: numberedLines(40, "line")}}
	full := itemHeightSum(sh, e, 100)
	if full <= toolPreviewLines {
		t.Fatalf("test body must exceed the preview: full height %d", full)
	}
	if got := sh.toolBodyHeight(e, 100); got != toolPreviewLines {
		t.Fatalf("collapsed body height = %d, want %d", got, toolPreviewLines)
	}
	wantSuffix := fmt.Sprintf(" \u00b7 +%d lines \u00b7 click", full-toolPreviewLines)
	if got := sh.entryHeader(e); got != "Read big.txt"+wantSuffix {
		t.Fatalf("collapsed header = %q, want %q", got, "Read big.txt"+wantSuffix)
	}
	if strings.Contains(sh.entryHeader(e), "click to expand") {
		t.Fatalf("header must use the compact click hint: %q", sh.entryHeader(e))
	}

	e.Tool.Expanded = true
	if got := sh.toolBodyHeight(e, 100); got != full {
		t.Fatalf("expanded body height = %d, want %d", got, full)
	}
	if got := sh.entryHeader(e); got != "Read big.txt" {
		t.Fatalf("expanded header = %q, want no suffix", got)
	}

	// A body that fits carries no hint at all.
	short := &Entry{Kind: EntryTool, Tool: ToolState{Name: "read_file", Args: `{"path":"README.md"}`, Result: "package tui2"}}
	if got := sh.toolBodyHeight(short, 100); got >= toolPreviewLines {
		t.Fatalf("short body height = %d", got)
	}
	if got := sh.entryHeader(short); got != "Read README.md" {
		t.Fatalf("short body header = %q, want no suffix", got)
	}

	// A failed long body keeps "failed" ahead of the preview summary.
	e.Tool.Expanded = false
	e.Tool.IsError = true
	if got := sh.entryHeader(e); got != "Read big.txt \u00b7 failed"+wantSuffix {
		t.Fatalf("failed collapsed header = %q", got)
	}
}

// TestToolPreviewFollowsResultAtConstantWidth pins the plan-cache rule: the
// projection is cached per (width, expanded), but a result or state change
// arriving afterwards must still replace the running placeholder at that same
// width - otherwise a finished tool row keeps saying "waiting for result".
func TestToolPreviewFollowsResultAtConstantWidth(t *testing.T) {
	sh := toolRowTestShell()
	e := &Entry{Kind: EntryTool, Tool: ToolState{Name: "run_command", Args: `{"command":"seq 30"}`, Running: true}}
	if got := strings.Join(toolBodyItemTexts(sh.toolBodyPlanFor(e, 100).items), "|"); !strings.Contains(got, sh.trUI("waiting for result\u2026")) {
		t.Fatalf("running preview = %q, want the waiting placeholder", got)
	}
	e.Tool.Running = false
	e.Tool.Result = numberedLines(30, "row")
	after := sh.toolBodyPlanFor(e, 100)
	got := strings.Join(toolBodyItemTexts(after.items), "|")
	if strings.Contains(got, "waiting for result") || !strings.Contains(got, "row-10") {
		t.Fatalf("finished preview = %q, want the output lines", got)
	}
	// label + 10 whole output rows + the ellipsis row fills the preview exactly.
	if after.height != toolPreviewLines {
		t.Fatalf("finished preview height = %d, want %d: %q", after.height, toolPreviewLines, got)
	}
	if after.hidden == 0 || !strings.Contains(sh.entryHeader(e), "+") {
		t.Fatalf("finished preview should advertise the hidden tail: hidden=%d header=%q", after.hidden, sh.entryHeader(e))
	}
	// A language switch rebuilds the chrome through the same path.
	sh.language = "zh"
	if got := sh.entryHeader(e); !strings.Contains(got, " \u00b7 +") || !strings.Contains(got, "\u884c \u00b7") {
		t.Fatalf("zh header should re-translate the summary: %q", got)
	}
}

// TestToolPreviewKeepsAtomicItemsWhole: checklist rows are atomic, so the
// preview shows as many whole rows as fit and hides the rest (no cut row,
// no ellipsis inside a checklist item).
func TestToolPreviewKeepsAtomicItemsWhole(t *testing.T) {
	sh := toolRowTestShell()
	var todos strings.Builder
	todos.WriteString(`{"todos":[`)
	for i := 1; i <= 15; i++ {
		if i > 1 {
			todos.WriteString(",")
		}
		fmt.Fprintf(&todos, `{"id":"t%d","content":"task %d","status":"pending"}`, i, i)
	}
	todos.WriteString(`]}`)
	e := &Entry{Kind: EntryTool, Tool: ToolState{Name: "todo_write", Args: todos.String(), Result: "Todos updated (15 total: 0 done, 0 in_progress, 15 pending)\n"}}
	plan := sh.toolBodyPlanFor(e, 100)
	checks := 0
	for _, item := range plan.items {
		if item.kind != toolBodyCheck {
			continue
		}
		checks++
		if strings.Contains(item.text, "\u2026") {
			t.Fatalf("checklist row was cut: %q", item.text)
		}
	}
	if checks != toolPreviewLines-1 {
		t.Fatalf("preview shows %d whole checklist rows, want %d (title + %d)", checks, toolPreviewLines-1, toolPreviewLines-1)
	}
	if plan.hidden != 15-checks {
		t.Fatalf("hidden lines = %d, want %d", plan.hidden, 15-checks)
	}
	if got := sh.toolBodyHeight(e, 100); got != plan.height || got != toolPreviewLines {
		t.Fatalf("preview height = %d (plan %d)", got, plan.height)
	}
}

// TestToolPreviewHeightMatchesRenderedLines drives the real screen with two
// long bodies whose truncation is width-sensitive (wrapping code lines and a
// text block) at two widths: the rendered rows between headers must equal
// entryBodyHeight for both, collapsed and expanded.
func TestToolPreviewHeightMatchesRenderedLines(t *testing.T) {
	var code strings.Builder
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&code, "func handler%02d(ctx context.Context, req *Request, opts ...Option) (*Response, error) { return nil, nil }\n", i)
	}
	for _, width := range []int{140, 84} {
		sim := newSim(t, width, 80)
		app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
		sh := New(Options{App: app, SessionName: "preview-height", Backend: &fakeBackend{}})
		startRun(t, app)
		waitText(t, app, sim, "Ask a question")
		resizeAfterRun(t, app, sim, width, 80)
		uiEval(t, app, func() bool {
			sh.appendEntry(&Entry{Kind: EntryTool, Tool: ToolState{
				Name: "read_file", Args: `{"path":"handlers.go","offset":1}`, Result: code.String(),
			}}, false)
			sh.appendEntry(&Entry{Kind: EntryTool, Tool: ToolState{
				Name: "grep", Args: `{"pattern":"needle"}`, Result: searchHits(20),
			}}, false)
			sh.appendEntry(&Entry{Kind: EntryAssistant, Text: "tail-marker", Done: true}, true)
			return true
		})
		text := waitText(t, app, sim, "tail-marker")
		lw := uiEval(t, app, func() int { return listInnerWidth(sh) })
		cw := uiEval(t, app, func() int { return sh.contentWidth(lw) })

		// parity scrolls row i to the top (an expanded row can be taller than
		// the viewport) and checks that the next header starts exactly one row
		// height below this one.
		parity := func(label string, i int, header, next string) {
			t.Helper()
			uiEval(t, app, func() bool { sh.list.ScrollToIndex(i); return true })
			screen := waitText(t, app, sim, header)
			a, b := rowContaining(screen, header), rowContaining(screen, next)
			if a < 0 || b < 0 {
				t.Fatalf("width %d %s: rows %q/%q missing:\n%s", width, label, header, next, screen)
			}
			want := uiEval(t, app, func() int { return sh.entryBodyHeight(sh.entries[i], cw) })
			if got := b - a - 2; got != want {
				t.Fatalf("width %d %s: entry %d rendered %d body rows, plan %d:\n%s", width, label, i, got, want, screen)
			}
		}
		uiEval(t, app, func() bool { sh.list.ScrollToIndex(0); return true })
		text = waitText(t, app, sim, "Read handlers.go")
		parity("collapsed", 0, "Read handlers.go", "Search needle")
		parity("collapsed", 1, "Search needle", "tail-marker")
		ellipsisRow := rowContaining(text, "\u2026")
		header := rowContaining(text, "Read handlers.go")
		if ellipsisRow < header || ellipsisRow > rowContaining(text, "Search needle") {
			t.Fatalf("width %d: truncated code preview should end with an ellipsis row:\n%s", width, text)
		}
		for i, header := range []string{"Read handlers.go", "Search needle"} {
			// The first expansion makes the list follow the bottom, so bring
			// the next header back into view before clicking it. Press and
			// release go in back to back: the list rebuilds its row nodes on
			// every layout, so a release after a frame no longer matches the
			// pressed node and go-opentui drops the click.
			uiEval(t, app, func() bool { sh.list.ScrollToIndex(i); return true })
			text = waitText(t, app, sim, header)
			clickCell(t, sim, 40, settledRowContaining(t, app, sim, header))
			waitForUI(t, app, fmt.Sprintf("width %d: click expands %q", width, header), func() bool { return sh.entries[i].Tool.Expanded })
		}
		waitText(t, app, sim, "needle hit-20")
		waitText(t, app, sim, "handler20")
		parity("expanded", 0, "Read handlers.go", "Search needle")
		parity("expanded", 1, "Search needle", "tail-marker")
	}
}

// TestToolPreviewClickExpandsAndReturns walks the click path on a restored
// command row: preview (hidden tail, ellipsis, "+N lines · click"), full body
// on click, preview again on the second click.
func TestToolPreviewClickExpandsAndReturns(t *testing.T) {
	sim := newSim(t, 120, 60)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "preview-click", Backend: &fakeBackend{},
		Messages: []Message{
			{Role: "tool", ToolID: "c1", ToolName: "run_command", ToolArgs: `{"command":"seq 30","description":"List numbers"}`, ToolResult: numberedLines(30, "row")},
			{Role: "assistant", Text: "tail-marker"},
		},
	})
	startRun(t, app)
	resizeSim(t, sim, 120, 60)
	waitForUI(t, app, "terminal resized", func() bool { return app.Root().Bounds.W == 120 })
	text := waitText(t, app, sim, "tail-marker")
	header := rowContaining(text, "List numbers")
	if header < 0 {
		t.Fatalf("command header missing:\n%s", text)
	}
	// The sidebar border shares the screen row, so match within the line.
	if line := strings.Split(text, "\n")[header]; !strings.Contains(line, " \u00b7 +") || !strings.Contains(line, " lines \u00b7 click") {
		t.Fatalf("collapsed command header should advertise hidden lines:\n%s", text)
	}
	if rowContaining(text, "row-30") >= 0 {
		t.Fatalf("output tail must stay behind the preview:\n%s", text)
	}
	ellipsis := rowContaining(text, "\u2026")
	searchRow := rowContaining(text, "tail-marker")
	if ellipsis < header || ellipsis >= searchRow {
		t.Fatalf("output preview should end with an ellipsis row:\n%s", text)
	}
	if got := searchRow - header - 2; got != toolPreviewLines {
		t.Fatalf("preview rendered %d body rows, want %d:\n%s", got, toolPreviewLines, text)
	}

	clickCell(t, sim, 40, header)
	text = waitText(t, app, sim, "row-30")
	if h := rowContaining(text, "List numbers"); h < 0 || strings.Contains(strings.Split(text, "\n")[h], " \u00b7 +") {
		t.Fatalf("expanded header must drop the preview suffix:\n%s", text)
	}
	full := uiEval(t, app, func() int {
		return sh.entryBodyHeight(sh.entries[0], sh.contentWidth(listInnerWidth(sh)))
	})
	if got := rowContaining(text, "tail-marker") - rowContaining(text, "List numbers") - 2; got != full {
		t.Fatalf("expanded rendered %d body rows, want %d:\n%s", got, full, text)
	}

	clickCell(t, sim, 40, settledRowContaining(t, app, sim, "List numbers"))
	waitNoText(t, app, sim, "row-30")
	waitText(t, app, sim, "row-09")
}

// --- C. Todos ----------------------------------------------------------------

// todoArgs builds a todo_write argument document from "status|content" items.
func todoArgs(items ...string) string {
	var b strings.Builder
	b.WriteString(`{"todos":[`)
	for i, item := range items {
		if i > 0 {
			b.WriteString(",")
		}
		status, content, _ := strings.Cut(item, "|")
		fmt.Fprintf(&b, `{"id":"t%d","content":%q,"status":%q}`, i, content, status)
	}
	b.WriteString(`]}`)
	return b.String()
}

// sidebarSections lists the sidebar column's children in draw order.
func sidebarSections(sh *Shell) []*core.Node {
	return append([]*core.Node(nil), sh.sidebarWrap.ChildNodes...)
}

// clickTodoRow clicks the sidebar TODO section row whose text contains marker.
// The cell comes from the node's own bounds and row list inside one UI turn:
// the inline transcript checklist shows the same "[x] item" text (so a plain
// screen-text lookup would hit the transcript), and the sidebar re-budgets
// once the turn ends, so a cell computed from an earlier frame goes stale.
func clickTodoRow(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, sh *Shell, marker string) {
	t.Helper()
	pos := uiEval(t, app, func() core.CellPos {
		b := sh.sidebarTodo.Bounds
		for i, row := range sh.sidebarTodoRows() {
			if strings.Contains(dashTexts([]sidebarDashRow{row})[0], marker) {
				return core.CellPos{X: b.X + 2, Y: b.Y + i}
			}
		}
		return core.CellPos{X: -1, Y: -1}
	})
	if pos.X < 0 || !sh.sidebarTodo.Bounds.Contains(pos.X, pos.Y) {
		t.Fatalf("sidebar todo row %q not clickable (bounds %+v):\n%s", marker, sh.sidebarTodo.Bounds, uiText(t, app, sim))
	}
	clickCell(t, sim, pos.X, pos.Y)
}

// TestSidebarTodoSectionFollowsTodoWrite drives a live turn: the section
// appears with the title count and checklist glyphs, a row click and the
// title click open the tasks panel, and an empty list clears it again.
func TestSidebarTodoSectionFollowsTodoWrite(t *testing.T) {
	sim := newSim(t, 110, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		args := todoArgs("done|done thing", "in_progress|live thing", "pending|later", "pending|more", "completed|even more")
		if prompt == "clear" {
			args = `{"todos":[]}`
		}
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "td", Name: "todo_write", Arguments: []byte(args)}})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{ID: "td", Name: "todo_write"}, Result: "Todos updated\n"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "todo-sidebar", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	resizeAfterRun(t, app, sim, 110, 40)
	if strings.Contains(uiText(t, app, sim), "TODO") {
		t.Fatalf("TODO section must stay hidden without todos:\n%s", uiText(t, app, sim))
	}

	typeAndEnter(sim, "first")
	text := waitText(t, app, sim, "TODO 2/5")
	for _, want := range []string{"[x] done thing", "[.] live thing", "[ ] later", "[ ] more", "[x] even more"} {
		if rowContaining(text, want) < 0 {
			t.Fatalf("sidebar todo row %q missing:\n%s", want, text)
		}
	}
	if !sh.sidebarTodo.Visible || sh.sidebarTodo.Style.Height != core.Px(6) {
		t.Fatalf("todo section visible=%v height=%v, want 6 rows", sh.sidebarTodo.Visible, sh.sidebarTodo.Style.Height)
	}

	// Clicking a row opens the tasks panel (see clickTodoRow for why the cell is
	// resolved from the node, not from a screen snapshot).
	waitForUI(t, app, "turn completes", func() bool { return !sh.running })
	waitForUI(t, app, "todo section settled on screen", func() bool {
		return rowContaining(screenText(sim), "TODO 2/5") == sh.sidebarTodo.Bounds.Y
	})
	clickTodoRow(t, app, sim, sh, "[.] live thing")
	waitForUI(t, app, "tasks panel opened by row click", func() bool { return sh.tasksPanel != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "tasks panel closed", func() bool { return sh.tasksPanel == nil })

	// Clicking the title opens it too.
	clickTodoRow(t, app, sim, sh, "TODO 2/5")
	waitForUI(t, app, "tasks panel opened by title click", func() bool { return sh.tasksPanel != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "tasks panel closed again", func() bool { return sh.tasksPanel == nil })
	waitForUI(t, app, "composer focused", func() bool { return app.Focused() == sh.composer.Node })

	// An empty list clears the section.
	typeAndEnter(sim, "clear")
	waitNoText(t, app, sim, "TODO 2/5")
	if got := uiEval(t, app, func() int { return len(sh.todos) }); got != 0 {
		t.Fatalf("todos after empty todo_write = %d, want 0", got)
	}
	if uiEval(t, app, func() bool { return sh.sidebarTodo.Visible }) {
		t.Fatal("todo section still visible after the list was cleared")
	}
}

// TestRestoredSessionReplaysLastTodoWrite restores a transcript with several
// todo_write calls, checks the summary row and the zh "+N more" string, and
// switches sessions to prove SetMessages replays too.
func TestRestoredSessionReplaysLastTodoWrite(t *testing.T) {
	sim := newSim(t, 110, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	messages := []Message{
		{Role: "user", Text: "plan"},
		{Role: "tool", ToolID: "t1", ToolName: "todo_write", ToolArgs: todoArgs("done|stale item", "pending|stale two", "pending|stale three"), ToolResult: "Todos updated\n"},
		{Role: "assistant", Text: "working"},
		{Role: "tool", ToolID: "t2", ToolName: "todo_write", ToolArgs: todoArgs("done|fresh item", "pending|fresh two"), ToolResult: "Todos updated\n"},
	}
	sh := New(Options{App: app, SessionName: "todo-restore", Backend: &fakeBackend{}, Messages: messages})
	startRun(t, app)
	resizeAfterRun(t, app, sim, 110, 40)
	text := waitText(t, app, sim, "TODO 1/2")
	if rowContaining(text, "[ ] fresh two") < 0 {
		t.Fatalf("restored sidebar should list the last todo_write:\n%s", text)
	}
	// The transcript still shows the first todo_write row; only the sidebar
	// follows the latest list.
	if rows := strings.Join(dashTexts(uiEval(t, app, func() []sidebarDashRow { return sh.sidebarTodoRows() })), "\n"); strings.Contains(rows, "stale") || !strings.Contains(rows, "[x] fresh item") {
		t.Fatalf("sidebar rows should follow the last todo_write only:\n%s", rows)
	}
	if got := uiEval(t, app, func() int { return len(sh.todos) }); got != 2 {
		t.Fatalf("restored todos = %d, want 2", got)
	}

	// SetMessages replays the new transcript's list, and the overflow summary
	// localizes.
	uiEval(t, app, func() bool {
		sh.SetMessages([]Message{{Role: "tool", ToolID: "t3", ToolName: "todo_write", ToolArgs: todoArgs(
			"pending|one", "pending|two", "pending|three", "pending|four", "pending|five", "pending|six", "pending|seven", "pending|eight"), ToolResult: "Todos updated\n"}})
		return true
	})
	text = waitText(t, app, sim, "TODO 0/8")
	if rowContaining(text, "+2 more") < 0 {
		t.Fatalf("eight todos should summarise the overflow:\n%s", text)
	}
	// The inline transcript preview lists every todo; the sidebar stops at six
	// rows and summarises the rest.
	if rows := strings.Join(dashTexts(uiEval(t, app, func() []sidebarDashRow { return sh.sidebarTodoRows() })), "\n"); strings.Count(rows, "[ ]") != 6 || strings.Contains(rows, "seven") {
		t.Fatalf("sidebar should list six rows only:\n%s", rows)
	}
	zh := uiEval(t, app, func() string {
		sh.languageMu.Lock()
		sh.language = "zh"
		sh.languageMu.Unlock()
		defer func() {
			sh.languageMu.Lock()
			sh.language = "en"
			sh.languageMu.Unlock()
		}()
		return dashTexts(sh.sidebarTodoRows())[len(sh.sidebarTodoRows())-1]
	})
	if zh != "+2 \u66f4\u591a" {
		t.Fatalf("zh overflow summary = %q, want %q", zh, "+2 \u66f4\u591a")
	}

	// Starting a fresh session drops the list together with the transcript.
	uiEval(t, app, func() bool { sh.NewSession(); return true })
	waitForUI(t, app, "new session cleared the todos", func() bool { return len(sh.todos) == 0 && !sh.sidebarTodo.Visible })
	waitNoText(t, app, sim, "TODO 0/8")
}

// TestSidebarTodoSectionFitsNarrowSidebarWithoutOverlap checks the height
// budget: at a narrow-but-visible width every sidebar section keeps disjoint
// bounds in column order, and the whole sidebar hides below the responsive
// threshold and comes back with the section intact.
func TestSidebarTodoSectionFitsNarrowSidebarWithoutOverlap(t *testing.T) {
	sim := newSim(t, 72, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "todo-narrow", Backend: &fakeBackend{},
		Messages: []Message{
			{Role: "user", Text: "plan"},
			{Role: "tool", ToolID: "t1", ToolName: "todo_write", ToolArgs: todoArgs("done|one", "pending|two", "pending|three", "pending|four", "pending|five", "pending|six", "pending|seven", "pending|eight"), ToolResult: "Todos updated\n"},
		},
	})
	startRun(t, app)
	resizeSim(t, sim, 72, 30)
	waitForUI(t, app, "terminal resized", func() bool { return app.Root().Bounds.W == 72 })
	waitText(t, app, sim, "TODO 1/8")
	overlap := uiEval(t, app, func() string {
		nodes := sidebarSections(sh)
		wrap := sh.sidebarWrap.Bounds
		prevBottom := wrap.Y
		for _, n := range nodes {
			b := n.Bounds
			if b.H <= 0 {
				continue
			}
			if b.Y < prevBottom {
				return fmt.Sprintf("%s starts at %d before the previous section ends at %d", n.ID, b.Y, prevBottom)
			}
			if b.Bottom() > wrap.Bottom() {
				return fmt.Sprintf("%s ends at %d beyond the sidebar bottom %d", n.ID, b.Bottom(), wrap.Bottom())
			}
			prevBottom = b.Bottom()
		}
		if !sh.sidebarTodo.Visible {
			return "todo section not visible"
		}
		return ""
	})
	if overlap != "" {
		t.Fatalf("narrow sidebar layout: %s", overlap)
	}

	// Below the responsive threshold the whole sidebar (and the section with
	// it) auto-hides; widening brings it back.
	resizeSim(t, sim, 60, 30)
	waitNoText(t, app, sim, "TODO 1/8")
	resizeSim(t, sim, 90, 30)
	waitText(t, app, sim, "TODO 1/8")
}
