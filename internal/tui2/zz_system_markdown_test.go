package tui2

import (
	"context"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// Free-text system rows render as markdown in the muted system tone (owner
// addendum, 2026-12-25): the autopilot end-of-run summary, turn digests, skill
// previews and verification lines may carry lists, fenced code and links.
// Transient notices (appendSystemNotice) stay plain status lines. The
// autopilot summary arrives as a StreamEventSystem with SystemRich set
// (internal/agent chat_response_processing.go / agent_autopilot.go); until
// this change the TUI filed every system event as a notice, so the summary
// was flattened to plain text and the next status line rewrote it in place.

// autopilotSummaryFixture is shaped like the strategist's completion message:
// the bracketed verdict, then the summary the model wrote.
const autopilotSummaryFixture = "[Strategist: goal achieved - autopilot complete.] Summary:\n\n" +
	"- shipped `entry.go`\n" +
	"- ran the tests\n\n" +
	"```go\nfmt.Println(1)\n```\n\n" +
	"See [the notes](https://example.com/a/very/long/url/that/wraps/around/at/narrow/widths)."

// TestAutopilotSummarySystemRowRendersMarkdown drives the real flow: a backend
// run emits the autopilot summary (SystemRich), then an assistant text, then
// a plain status notice. The summary must land as a durable EntrySystem row
// (not a notice) that renders through the markdown widget - bullets and the
// code gutter on screen, no link URL, the next row exactly one blank row
// below - and the later status notice must neither overwrite it nor turn it
// into a notice. Mutations: render EntrySystem with widgets.NewText -> RED
// (URL leaks, measure mismatch); file rich events as notices -> RED (the
// summary row disappears into the status line).
func TestAutopilotSummarySystemRowRendersMarkdown(t *testing.T) {
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(_ context.Context, _ string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventSystem, Text: autopilotSummaryFixture, SystemRich: true})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "AFTER-SUMMARY"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventSystem, Text: "STATUS-LINE-MARK"})
		return nil
	}
	sh := New(Options{App: app, SessionName: "system-markdown", Backend: backend})
	startRun(t, app)
	resizeAfterRun(t, app, sim, 120, 30)
	uiEval(t, app, func() bool { sh.Submit("go"); return true })
	screen := waitText(t, app, sim, "STATUS-LINE-MARK")
	for _, want := range []string{"• shipped entry.go", "• ran the tests", "1 fmt.Println(1)", "the notes."} {
		if !strings.Contains(screen, want) {
			t.Fatalf("summary row missing rendered %q:\n%s", want, screen)
		}
	}
	for _, raw := range []string{"https://example.com", "```", "- `entry.go`", "[the notes]"} {
		if strings.Contains(screen, raw) {
			t.Fatalf("summary row leaked raw markdown %q:\n%s", raw, screen)
		}
	}
	if last, next := rowContaining(screen, "the notes."), rowContaining(screen, "AFTER-SUMMARY"); last < 0 || next-last != 2 {
		t.Fatalf("row after the summary starts at %d, summary's last line at %d (want one blank row between):\n%s", next, last, screen)
	}
	summary := uiEval(t, app, func() int {
		for i, e := range sh.entries {
			if e.Kind == EntrySystem && e.Text == autopilotSummaryFixture {
				return i
			}
		}
		return -1
	})
	if summary < 0 {
		t.Fatalf("no system row carries the autopilot summary:\n%s", screen)
	}
	if e := sh.entries[summary]; e.notice || !e.Done {
		t.Fatalf("autopilot summary filed as notice=%v done=%v, want a durable row", e.notice, e.Done)
	}
	if e := sh.entries[summary]; sh.systemStatusEntry == e {
		t.Fatal("autopilot summary is the rewritable status notice")
	}
	// The body is the markdown widget in the muted tone: it measures as
	// widgets.MarkdownHeight with the muted options, not the wrap height.
	m := measureEntryBody(t, app, sh, summary, 60)
	if !m.ok {
		t.Fatal("summary row body has no measure function")
	}
	wantMD := widgets.MarkdownHeight(autopilotSummaryFixture, m.width, sh.mutedMarkdownOpts(autopilotSummaryFixture))
	if m.height != wantMD {
		t.Fatalf("summary body measures %d at width %d, want markdown height %d (wrap %d)", m.height, m.width, wantMD, wrappedHeight(autopilotSummaryFixture, m.width, textutil.WrapWord))
	}
	if m.height == wrappedHeight(autopilotSummaryFixture, m.width, textutil.WrapWord) {
		t.Fatalf("fixture does not discriminate at width %d", m.width)
	}
	// Durable rows reach the transcript tail (late joiners / mobile share).
	if item, ok := transcriptTailItem(sh.entries[summary]); !ok || item.Role != "system" || item.Text != strings.TrimSpace(autopilotSummaryFixture) {
		t.Fatalf("summary transcript tail item = %+v ok=%v, want the raw system text", item, ok)
	}
	// The later status notice is its own plain row after the assistant text,
	// and did not rewrite the summary.
	notice := uiEval(t, app, func() int {
		for i, e := range sh.entries {
			if e.Kind == EntrySystem && e.Text == "STATUS-LINE-MARK" {
				return i
			}
		}
		return -1
	})
	if notice < 0 || !sh.entries[notice].notice {
		t.Fatalf("status notice row = %d notice=%v, want a plain notice row", notice, sh.entries[notice].notice)
	}
	if got := sh.entryBodyHeight(sh.entries[notice], 40); got != wrappedHeight("STATUS-LINE-MARK", 40, textutil.WrapWord) {
		t.Fatalf("plain notice height = %d, want the wrap height", got)
	}
	// Restored history renders the same: a system message of the same text
	// (entryFromMessage's default branch) is a durable row with the same
	// height at every width.
	uiEval(t, app, func() bool { sh.AppendMessage(Message{Role: "system", Text: autopilotSummaryFixture}); return true })
	restored := uiEval(t, app, func() int {
		for i := len(sh.entries) - 1; i >= 0; i-- {
			if sh.entries[i].Kind == EntrySystem && sh.entries[i].Text == autopilotSummaryFixture && i != summary {
				return i
			}
		}
		return -1
	})
	if restored < 0 || sh.entries[restored].notice {
		t.Fatalf("restored summary row = %d notice=%v", restored, sh.entries[restored].notice)
	}
	for _, cw := range []int{20, 40, 90} {
		a, b := sh.entryBodyHeight(sh.entries[summary], cw), sh.entryBodyHeight(sh.entries[restored], cw)
		want := sh.markdownHeightWithTablesOpts(autopilotSummaryFixture, cw, sh.mutedMarkdownOpts)
		if a != want || b != want {
			t.Fatalf("width %d: live summary height %d, restored %d, want markdown height %d", cw, a, b, want)
		}
	}
}

// TestPlainSystemNoticeStaysPlain pins the other half of the rule: a
// transient notice is a plain text row measured as word-wrapped lines, even
// when its text carries markdown - a block construct (a list marker on the
// second line: the markdown model would set the item off with a blank row and
// a bullet glyph) or inline markers (the markdown model strips them, so at a
// width where the markers are the overflow it wraps one row less). Both the
// height model and the drawn widget are checked at widths where the plain and
// the markdown heights differ, and the screen shows the raw words on
// consecutive rows. Mutations: render notices as markdown (height + draw) ->
// RED for both fixtures at the widget measure, the height model and the screen.
func TestPlainSystemNoticeStaysPlain(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "system-notice-plain", Backend: &fakeBackend{}})
	startRun(t, app)
	cases := []struct {
		name   string
		notice string
		lines  []string // the raw lines as the screen must show them, in order
		widths []int
	}{
		{"block construct", "Reconnecting\u2026\n- attempt one",
			[]string{"Reconnecting\u2026", "- attempt one"}, []int{20, 40, 60}},
		{"inline markers", "Reconnecting\u2026 2/5 *attempt* with `code` and _underscores_",
			[]string{"*attempt*", "`code`"}, []int{20}},
	}
	for _, tc := range cases {
		idx := uiEval(t, app, func() int {
			sh.appendSystemNotice(tc.notice)
			return sh.entryIndex(sh.systemStatusEntry)
		})
		if idx < 0 || !sh.entries[idx].notice {
			t.Fatalf("%s: notice row = %d", tc.name, idx)
		}
		for _, w := range tc.widths {
			want := wrappedHeight(tc.notice, w, textutil.WrapWord)
			if md := sh.markdownHeightWithTablesOpts(tc.notice, w, sh.mutedMarkdownOpts); md == want {
				t.Fatalf("%s: width %d does not discriminate (plain and markdown both %d)", tc.name, w, want)
			}
			if got := sh.entryBodyHeight(sh.entries[idx], w); got != want {
				t.Fatalf("%s: notice height model = %d at %d, want the wrap height %d", tc.name, got, w, want)
			}
			m := measureEntryBody(t, app, sh, idx, w)
			if !m.ok {
				t.Fatalf("%s: notice row body has no measure function", tc.name)
			}
			if want := wrappedHeight(tc.notice, m.width, textutil.WrapWord); m.height != want {
				t.Fatalf("%s: notice body measures %d at %d, want the wrap height %d", tc.name, m.height, m.width, want)
			}
		}
		screen := waitText(t, app, sim, tc.lines[len(tc.lines)-1])
		prev := -1
		for _, line := range tc.lines {
			row := rowContaining(screen, line)
			if row < 0 {
				t.Fatalf("%s: notice line %q not on screen:\n%s", tc.name, line, screen)
			}
			if prev >= 0 && row != prev+1 {
				t.Fatalf("%s: notice line %q at row %d, previous at %d (want consecutive rows):\n%s", tc.name, line, row, prev, screen)
			}
			prev = row
		}
	}
	// A rewrite in place keeps the plain model.
	idx := uiEval(t, app, func() int {
		sh.appendSystemNotice("Reconnected")
		return sh.entryIndex(sh.systemStatusEntry)
	})
	if got := sh.entryBodyHeight(sh.entries[idx], 40); sh.entries[idx].Text != "Reconnected" || got != 1 {
		t.Fatalf("rewritten notice text=%q height=%d", sh.entries[idx].Text, got)
	}
}

// TestSystemRowHeightFollowsMarkdownAtWidths: a durable system row's height
// model equals the markdown height (muted options) at every width, differs
// from the wrap height, and shrinks as the width grows. Mutations: measure
// with wrappedHeight -> RED at every width.
func TestSystemRowHeightFollowsMarkdownAtWidths(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "system-markdown-widths", Backend: &fakeBackend{},
		Messages: []Message{{Role: "system", Text: autopilotSummaryFixture}}})
	startRun(t, app)
	idx := uiEval(t, app, func() int {
		for i, e := range sh.entries {
			if e.Kind == EntrySystem && e.Text == autopilotSummaryFixture {
				return i
			}
		}
		return -1
	})
	if idx < 0 || sh.entries[idx].notice {
		t.Fatalf("restored system row = %d", idx)
	}
	first, prev := 0, 0
	for _, cw := range []int{20, 30, 40, 90} {
		want := sh.markdownHeightWithTablesOpts(autopilotSummaryFixture, cw, sh.mutedMarkdownOpts)
		wrap := wrappedHeight(autopilotSummaryFixture, cw, textutil.WrapWord)
		got := sh.entryBodyHeight(sh.entries[idx], cw)
		if got != want {
			t.Fatalf("entryBodyHeight(%d) = %d, want markdown height %d", cw, got, want)
		}
		if got == wrap {
			t.Fatalf("width %d does not discriminate: both heights %d", cw, wrap)
		}
		if prev != 0 && got > prev {
			t.Fatalf("height grew with width: %d at %d after %d", got, cw, prev)
		}
		if first == 0 {
			first = got
		}
		prev = got
		m := measureEntryBody(t, app, sh, idx, cw)
		if !m.ok || m.height != widgets.MarkdownHeight(autopilotSummaryFixture, m.width, sh.mutedMarkdownOpts(autopilotSummaryFixture)) {
			t.Fatalf("width %d: system body is not the markdown widget: %+v", cw, m)
		}
	}
	if prev >= first {
		t.Fatalf("heights %d -> %d: the narrow width did not wrap more", first, prev)
	}
}
