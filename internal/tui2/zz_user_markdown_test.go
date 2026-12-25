package tui2

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// User rows render through the markdown widget (owner request, 2026-12-25):
// a user turn is markdown whatever its source - typed, queued, restored
// history, mobile/IM/LAN-chat/cron-injected - and the row's height model is
// the markdown height, so the transcript never clips or over-spaces a user
// row at any width. e.Text stays the raw message for export, /find and the
// transcript tail; only the rendering changed.

// userMarkdownFixture carries every markdown shape a user may paste: a
// bulleted list, fenced code, a GFM table and a link whose URL is long enough
// that the raw text wraps at narrow widths while the rendered link text does
// not - so the plain-text and the markdown height models disagree on it (a
// wrappedHeight revert cannot pass the height pins by coincidence).
const userMarkdownFixture = "Please review:\n\n" +
	"- `entry.go` renders the row\n" +
	"- `shell.go` builds it\n\n" +
	"```go\nfmt.Println(\"hi\")\n```\n\n" +
	"| File | Lines |\n|:-----|------:|\n| a.go | 12 |\n| b.go | 345 |\n\n" +
	"See [the guide](https://example.com/a/very/long/url/that/wraps/around/at/narrow/widths)."

// userMarkdownNoTableFixture is the same shapes without the table, so the row
// body is a single markdown node whose measure can be compared directly with
// widgets.MarkdownHeight.
const userMarkdownNoTableFixture = "Please review:\n\n" +
	"- `entry.go` renders the row\n" +
	"- `shell.go` builds it\n\n" +
	"```go\nfmt.Println(\"hi\")\n```\n\n" +
	"See [the guide](https://example.com/a/very/long/url/that/wraps/around/at/narrow/widths)."

type bodyMeasure struct {
	ok     bool
	width  int
	height int
}

// measureEntryBody builds the row like the list does and runs the body
// node's own measure function at avail: the number the layout engine gets.
func measureEntryBody(t *testing.T, app *opentui.App, sh *Shell, index, avail int) bodyMeasure {
	t.Helper()
	return uiEval(t, app, func() bodyMeasure {
		body := findNode(sh.buildEntryRow(index), fmt.Sprintf("tui2.entry.%d.body", index))
		if body == nil || body.MeasureFunc == nil {
			return bodyMeasure{}
		}
		w, h := body.MeasureFunc(body, avail)
		return bodyMeasure{ok: true, width: w, height: h}
	})
}

func entryIndexFor(t *testing.T, app *opentui.App, sh *Shell, kind EntryKind, text string) int {
	t.Helper()
	return uiEval(t, app, func() int {
		for i, e := range sh.entries {
			if e.Kind == kind && (text == "" || e.Text == text) {
				return i
			}
		}
		return -1
	})
}

// TestUserRowRendersMarkdownThroughWidget drives the real flow: a typed
// markdown prompt through Submit with a backend that answers, rendered on the
// simulation screen. The user row must show the markdown shapes (bullets, the
// fenced block's line gutter, the table, the link text) and never the raw
// markers (table separator, link URL, fence lines, backticks); and the next
// row must start exactly one blank row below the user row's last line, which
// only holds when entryHeight predicts the rendered height. Mutations: render
// EntryUser with widgets.NewText -> RED at the raw markers; measure with
// wrappedHeight -> RED at the row gap (the model over-counts the link line).
func TestUserRowRendersMarkdownThroughWidget(t *testing.T) {
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(_ context.Context, _ string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "AFTER-MARK"})
		return nil
	}
	sh := New(Options{App: app, SessionName: "user-markdown", Backend: backend})
	startRun(t, app)
	resizeAfterRun(t, app, sim, 120, 30)
	uiEval(t, app, func() bool { sh.Submit(userMarkdownFixture); return true })
	screen := waitText(t, app, sim, "AFTER-MARK")
	for _, want := range []string{"• entry.go renders the row", "• shell.go builds it", `1 fmt.Println("hi")`, "a.go", "b.go", "See the guide."} {
		if !strings.Contains(screen, want) {
			t.Fatalf("user row missing rendered %q:\n%s", want, screen)
		}
	}
	for _, raw := range []string{"|:-----|", "|------:|", "https://example.com", "```", "- `entry.go`"} {
		if strings.Contains(screen, raw) {
			t.Fatalf("user row leaked raw markdown %q:\n%s", raw, screen)
		}
	}
	last := rowContaining(screen, "See the guide.")
	next := rowContaining(screen, "AFTER-MARK")
	if last < 0 || next < 0 || next-last != 2 {
		t.Fatalf("row after the user row starts at %d, last user line at %d (want exactly one blank row between):\n%s", next, last, screen)
	}
	// The user row's height model is the markdown height at the list's width.
	listW := uiEval(t, app, func() int { return sh.list.Node.Bounds.Inset(sh.list.Node.Style.Padding).W })
	idx := entryIndexFor(t, app, sh, EntryUser, userMarkdownFixture)
	cw := sh.contentWidth(listW)
	wantMD := sh.markdownHeightWithTables(userMarkdownFixture, cw)
	wantWrap := wrappedHeight(userMarkdownFixture, cw, textutil.WrapWord)
	if wantMD == wantWrap {
		t.Fatalf("fixture does not discriminate at width %d: markdown %d, wrap %d", cw, wantMD, wantWrap)
	}
	if got := sh.entryBodyHeight(sh.entries[idx], cw); got != wantMD {
		t.Fatalf("entryBodyHeight = %d, want markdown height %d (wrap would be %d)", got, wantMD, wantWrap)
	}
}

// TestUserRowBodyIsMarkdownWidget checks the widget itself: the built row's
// body node measures exactly widgets.MarkdownHeight at the width it is given
// and not the plain word-wrap height. Mutations: widgets.NewText for the
// body -> RED (it measures the wrap height).
func TestUserRowBodyIsMarkdownWidget(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "user-markdown-widget", Backend: &fakeBackend{},
		Messages: []Message{{Role: "user", Text: userMarkdownNoTableFixture}}})
	startRun(t, app)
	idx := entryIndexFor(t, app, sh, EntryUser, userMarkdownNoTableFixture)
	got := measureEntryBody(t, app, sh, idx, 60)
	if !got.ok {
		t.Fatal("user row body has no measure function")
	}
	wantMD := widgets.MarkdownHeight(userMarkdownNoTableFixture, got.width, sh.markdownOpts(userMarkdownNoTableFixture))
	wantWrap := wrappedHeight(userMarkdownNoTableFixture, got.width, textutil.WrapWord)
	if got.height != wantMD {
		t.Fatalf("user body measures %d at width %d, want markdown height %d (wrap height %d)", got.height, got.width, wantMD, wantWrap)
	}
	if got.height == wantWrap {
		t.Fatalf("fixture does not discriminate at width %d", got.width)
	}
}

// TestRestoredUserRowMatchesLiveUserRow: the same markdown prompt restored
// from history (entryFromMessage) and typed live (Submit) builds rows of the
// same height and the same body measure - both the markdown height at the
// width - at two widths. Mutations: NewText for either path -> RED;
// wrappedHeight for either -> RED.
func TestRestoredUserRowMatchesLiveUserRow(t *testing.T) {
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "user-markdown-parity", Backend: &fakeBackend{},
		Messages: []Message{{Role: "user", Text: userMarkdownFixture}}})
	startRun(t, app)
	resizeAfterRun(t, app, sim, 120, 30)
	uiEval(t, app, func() bool { sh.Submit(userMarkdownFixture); return true })
	waitForUI(t, app, "live turn finished", func() bool { return !sh.running })
	restored := entryIndexFor(t, app, sh, EntryUser, userMarkdownFixture)
	live := uiEval(t, app, func() int {
		for i := len(sh.entries) - 1; i >= 0; i-- {
			if sh.entries[i].Kind == EntryUser && sh.entries[i].Text == userMarkdownFixture {
				return i
			}
		}
		return -1
	})
	if restored < 0 || live < 0 || restored == live {
		t.Fatalf("restored index %d, live index %d", restored, live)
	}
	for _, cw := range []int{24, 60, 100} {
		want := sh.markdownHeightWithTables(userMarkdownFixture, cw)
		for _, idx := range []int{restored, live} {
			if got := sh.entryBodyHeight(sh.entries[idx], cw); got != want {
				t.Fatalf("entry %d: entryBodyHeight(%d) = %d, want markdown height %d", idx, cw, got, want)
			}
			m := measureEntryBody(t, app, sh, idx, cw-2)
			if !m.ok {
				continue // the table fixture builds a segment container; its model is checked above
			}
			if m.height != widgets.MarkdownHeight(userMarkdownFixture, m.width, sh.markdownOpts(userMarkdownFixture)) {
				t.Fatalf("entry %d: body measures %d at width %d, want markdown height", idx, m.height, m.width)
			}
		}
	}
}

// TestUserRowHeightFollowsMarkdownAtWidths: the height model equals the
// markdown height at every width and shrinks as the width grows (the long
// link stops wrapping), while the plain wrap height would be larger at each
// width. Mutations: wrappedHeight -> RED at every width.
func TestUserRowHeightFollowsMarkdownAtWidths(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "user-markdown-widths", Backend: &fakeBackend{},
		Messages: []Message{{Role: "user", Text: userMarkdownFixture}}})
	startRun(t, app)
	idx := entryIndexFor(t, app, sh, EntryUser, userMarkdownFixture)
	prev := 0
	first := 0
	for _, cw := range []int{20, 30, 40, 90} {
		want := sh.markdownHeightWithTables(userMarkdownFixture, cw)
		wrap := wrappedHeight(userMarkdownFixture, cw, textutil.WrapWord)
		got := sh.entryBodyHeight(sh.entries[idx], cw)
		if got != want {
			t.Fatalf("entryBodyHeight(%d) = %d, want markdown height %d", cw, got, want)
		}
		if got == wrap {
			t.Fatalf("width %d does not discriminate: markdown and wrap height are both %d", cw, wrap)
		}
		if prev != 0 && got > prev {
			t.Fatalf("height grew with width: %d at width %d after %d", got, cw, prev)
		}
		if first == 0 {
			first = got
		}
		prev = got
	}
	// The long link stops wrapping once the row is wide enough: the narrow
	// height is strictly larger than the wide one.
	if prev >= first {
		t.Fatalf("heights %d -> %d: the narrow width did not wrap more", first, prev)
	}
}

// TestUserRowHeadersUnchanged: the queued and cancelled headers, their role
// colours and the accent gutter marker are exactly what they were before the
// body became markdown, and the body under them still measures as markdown.
// Mutations: drop the queued/cancelled header -> RED; change the marker or
// the colours -> RED.
func TestUserRowHeadersUnchanged(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "user-markdown-headers", Backend: &fakeBackend{}})
	startRun(t, app)
	idxs := uiEval(t, app, func() [3]int {
		var out [3]int
		out[0] = sh.entryIndex(sh.appendEntry(&Entry{Kind: EntryUser, Text: userMarkdownNoTableFixture, Queued: true}, false))
		out[1] = sh.entryIndex(sh.appendEntry(&Entry{Kind: EntryUser, Text: userMarkdownNoTableFixture, Cancelled: true}, false))
		out[2] = sh.entryIndex(sh.appendEntry(&Entry{Kind: EntryUser, Text: userMarkdownNoTableFixture}, false))
		return out
	})
	q, c, plain := idxs[0], idxs[1], idxs[2]
	checks := []struct {
		idx          int
		header, want string
		color        func(*Shell, *Entry) core.Color
	}{
		{q, "queued \u00b7 sends after this LLM turn", "queued", func(s *Shell, e *Entry) core.Color { return s.theme.Warning }},
		{c, "cancelled", "cancelled", func(s *Shell, e *Entry) core.Color { return s.theme.Muted }},
		{plain, "", "plain", func(s *Shell, e *Entry) core.Color { return s.theme.Accent }},
	}
	for _, ck := range checks {
		e := sh.entries[ck.idx]
		if got := sh.entryHeader(e); got != ck.header {
			t.Fatalf("%s user row header = %q, want %q", ck.want, got, ck.header)
		}
		if got := sh.entryRoleColor(e); got != ck.color(sh, e) {
			t.Fatalf("%s user row role colour = %v, want %v", ck.want, got, ck.color(sh, e))
		}
		if got := sh.entryMarkerGlyph(e); got != "\u276f" {
			t.Fatalf("%s user row marker = %q, want the accent arrow", ck.want, got)
		}
		m := measureEntryBody(t, app, sh, ck.idx, 60)
		if !m.ok || m.height != widgets.MarkdownHeight(userMarkdownNoTableFixture, m.width, sh.markdownOpts(userMarkdownNoTableFixture)) {
			t.Fatalf("%s user row body is not the markdown widget: %+v", ck.want, m)
		}
		wantH := sh.markdownHeightWithTables(userMarkdownNoTableFixture, 60)
		if ck.header != "" {
			wantH++
		}
		if got := sh.entryHeight(ck.idx, 64); got != wantH+1 {
			t.Fatalf("%s user row entryHeight = %d, want %d (header + markdown body + blank row)", ck.want, got, wantH+1)
		}
	}
}

// TestExportFindAndTailSeeRawUserText: only the rendering changed. Export,
// /find and the transcript tail read e.Text and must still see the raw
// markdown (link syntax, table separator, fence, backticks) byte for byte.
// Mutations: make export (or the search text) read the rendered widget or
// strip markdown -> RED.
func TestExportFindAndTailSeeRawUserText(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "user-markdown-raw", Backend: &fakeBackend{},
		Messages: []Message{{Role: "user", Text: userMarkdownFixture}}})
	startRun(t, app)
	idx := entryIndexFor(t, app, sh, EntryUser, userMarkdownFixture)
	if idx < 0 {
		t.Fatal("user row missing")
	}
	exported := uiEval(t, app, func() string { return sh.transcriptMarkdown() })
	for _, raw := range []string{"## You", "[the guide](https://example.com/a/very/long/url/that/wraps/around/at/narrow/widths)", "|:-----|------:|", "```go", "- `entry.go` renders the row"} {
		if !strings.Contains(exported, raw) {
			t.Fatalf("export lost raw user markdown %q:\n%s", raw, exported)
		}
	}
	if got := sh.entrySearchText(sh.entries[idx]); got != userMarkdownFixture {
		t.Fatalf("/find text = %q, want the raw user message", got)
	}
	item, ok := transcriptTailItem(sh.entries[idx])
	if !ok || item.Role != "user" || strings.TrimSpace(item.Text) != strings.TrimSpace(userMarkdownFixture) {
		t.Fatalf("transcript tail item = %+v ok=%v, want the raw user message", item, ok)
	}
}
