package tui2

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// Owner request 2027-01-01 ("room 窗口的席位消息应该需要markdown渲染"): a seat's
// message in the Room stream renders as markdown - the transcript's renderer
// (widgets.Markdown through markdown_tables.go's table split) - while the
// human's own rows, system rows, task rows and LAN-relayed rows stay plain.

// roomMarkdownFixture carries one of every block the chat transcript renders.
const roomMarkdownFixture = "**bold** done\n\n```go\nfmt.Println(1)\n```\n\n- one\n- two"

// roomMarkdownSnapshot is the test snapshot with a seat row and a human row
// carrying the same markdown text side by side.
func roomMarkdownSnapshot() RoomSnapshot {
	snap := roomTestSnapshot()
	snap.Messages = []RoomRow{
		{From: "room", Text: "welcome to the room", Kind: peers.KindNotice},
		{From: "alpha", Text: roomMarkdownFixture, Kind: peers.KindPost},
		{From: "human", Text: roomMarkdownFixture, Kind: peers.KindPost},
	}
	return snap
}

// roomStreamInnerW is the stream's inner width (the list's bounds less its
// padding and scrollbar column), the width heightFor measures a row at.
func roomStreamInnerW(v *RoomView) int {
	return v.stream.Node.Bounds.Inset(v.stream.Node.Style.Padding).W
}

// roomRowNode returns the live stream row node of index (nil once evicted).
func roomRowNode(v *RoomView, index int) *core.Node {
	id := fmt.Sprintf("tui2.room.msg.%d", index)
	for _, c := range v.stream.Node.ChildNodes {
		if c.ID == id {
			return c
		}
	}
	return nil
}

// roomMarkdownRowGeometry reads the measured height of the row at index, its
// live node's bounds and its markdown body's bounds (UI thread only).
func roomMarkdownRowGeometry(v *RoomView, index int) (measured int, row, body core.Rect) {
	w := roomStreamInnerW(v)
	measured = v.heightFor(index, w)
	if n := roomRowNode(v, index); n != nil {
		row = n.Bounds
		if b := v.markdownBody(index); b != nil && b.body != nil {
			body = b.body.Bounds
		}
	}
	return measured, row, body
}

// roomStreamLine is screen row y cut at the stream's right edge, so a check on
// a stream row's text never reads the sidebar behind it.
func roomStreamLine(t *testing.T, v *RoomView, app *opentui.App, text string, y int) string {
	t.Helper()
	right := uiEval(t, app, func() int { return v.stream.Node.Bounds.Right() })
	line := []rune(strings.Split(text, "\n")[y])
	return strings.TrimSpace(string(line[:min(right, len(line))]))
}

// (1) A seat row with bold, a fenced code block and a list renders as blocks:
// the markers go, the bullet glyph and the code block's line-number gutter
// show, the bold run is bold, and the speaker label stays.
func TestRoomViewSeatRowRendersMarkdown(t *testing.T) {
	v, app, sim, _ := newRoomView(t, roomMarkdownSnapshot())
	text := roomWaitText(t, app, sim, "AGENTS")
	alpha := roomRowContaining(text, "alpha_dev")
	human := roomRowContaining(text, "human**bold**")
	if alpha < 0 || human <= alpha {
		t.Fatalf("the seat row must come before the human row: %d, %d:\n%s", alpha, human, text)
	}
	lines := strings.Split(text, "\n")
	seat := strings.Join(lines[alpha:human], "\n")
	roomWantAll(t, strings.ReplaceAll(seat, " ", ""),
		"alpha_devbolddone", // the ** markers are gone
		"•one", "•two",      // list items carry the bullet glyph
		"fmt.Println(1)", // the fenced block
	)
	if strings.Contains(seat, "**") || strings.Contains(seat, "```") {
		t.Fatalf("the seat row must not show the literal markers:\n%s", seat)
	}
	// The code block: its dim language label alone on a line, then the code
	// behind a line-number gutter.
	gutter := -1
	for i := alpha; i < human; i++ {
		if roomStreamLine(t, v, app, text, i) == "go" {
			if gutter >= 0 {
				t.Fatalf("two label lines:\n%s", seat)
			}
			gutter = i
		}
	}
	if gutter < 0 || gutter+1 >= human || roomStreamLine(t, v, app, text, gutter+1) != "1 fmt.Println(1)" {
		t.Fatalf("the code block must draw its label and gutter lines:\n%s", roomStreamLine(t, v, app, text, gutter+1))
	}
	// The list renders as its own block after the code block.
	one, two := roomRowContaining(text, "• one"), roomRowContaining(text, "• two")
	if one <= gutter+1 || two != one+1 {
		t.Fatalf("the list must follow the code block, one item per line:\n%s", seat)
	}
	// The speaker label keeps its palette colour and the row's first line is
	// the paragraph.
	if r, _ := roomCellColor(sim, 1, alpha); r != 'a' {
		t.Fatalf("speaker label cell = %q:\n%s", r, text)
	}
	// The bold run is bold on screen.
	boldStyle, ok := cellStyleAt(sim, alpha, "bold")
	if !ok {
		t.Fatalf("the bold run is not on the seat row's first line:\n%s", text)
	}
	if _, _, attrs := boldStyle.Decompose(); attrs&tcell.AttrBold == 0 {
		t.Fatalf("**bold** did not render bold (attrs=%v):\n%s", attrs, text)
	}
}

// (2) The same text from the human stays plain: the markers show literally,
// one row per line, no bullet glyph, no gutter.
func TestRoomViewHumanRowStaysPlain(t *testing.T) {
	_, app, sim, _ := newRoomView(t, roomMarkdownSnapshot())
	text := roomWaitText(t, app, sim, "AGENTS")
	human := roomRowContaining(text, "human**bold**")
	if human < 0 {
		t.Fatalf("the human row is missing:\n%s", text)
	}
	lines := strings.Split(text, "\n")
	end := min(human+8, len(lines))
	n := roomRowContaining(strings.Join(lines[human:end], "\n"), "- two")
	if n < 0 {
		t.Fatalf("the human row's raw lines are missing:\n%s", text)
	}
	end = human + n + 1
	plain := strings.Join(lines[human:end], "\n")
	roomWantAll(t, strings.ReplaceAll(plain, " ", ""),
		"human**bold**done", "```go", "fmt.Println(1)", "```", "-one", "-two",
	)
	if strings.Contains(plain, "•") {
		t.Fatalf("the human row must not render bullet glyphs:\n%s", plain)
	}
	if strings.Contains(strings.ReplaceAll(plain, " ", ""), "1fmt.Println(1)") {
		t.Fatalf("the human row must not render a code gutter:\n%s", plain)
	}
}

// (3) An @mentioned seat row keeps the warning colour on its body text, inside
// the rendered markdown (the base style the inline runs derive from).
func TestRoomViewMentionHighlightInMarkdownRow(t *testing.T) {
	snap := roomTestSnapshot()
	snap.Messages = []RoomRow{
		{From: "alpha", Text: "hey **there**, @human look", Kind: peers.KindPost, Mentioned: true},
	}
	_, app, sim, _ := newRoomView(t, snap)
	text := roomWaitText(t, app, sim, "there")
	y := roomRowContaining(text, "hey")
	if y < 0 {
		t.Fatalf("the mentioned row is missing:\n%s", text)
	}
	line := strings.Split(text, "\n")[y]
	for _, word := range []string{"hey", "there", "look"} {
		x := strings.Index(line, word)
		if x < 0 {
			t.Fatalf("%q not on the row:\n%s", word, text)
		}
		if r, fg := roomCellColor(sim, x, y); r == 0 || fg != tcell.PaletteColor(220) {
			t.Fatalf("%q cell fg %v, want the warning colour:\n%s", word, fg, text)
		}
	}
	there, ok := cellStyleAt(sim, y, "there")
	if !ok {
		t.Fatalf("**there** is not on the row:\n%s", text)
	}
	if _, _, attrs := there.Decompose(); attrs&tcell.AttrBold == 0 {
		t.Fatalf("**there** must stay bold inside the mentioned row:\n%s", text)
	}
}

// (4) A narrow stream wraps the body to its width: the measured height, the
// row's slot and the rendered body agree, the last line is on screen and the
// next row starts right below it; a resize re-lays out the same way.
func TestRoomViewMarkdownRowWrapsToTheStreamWidth(t *testing.T) {
	snap := roomTestSnapshot()
	snap.Messages = []RoomRow{
		{From: "alpha", Text: "the quick brown fox jumps over the lazy dog again and again until the paragraph wraps around", Kind: peers.KindPost},
		{From: "human", Text: "after the wrapped row", Kind: peers.KindPost},
	}
	v, app, sim, _ := newRoomViewAt(t, snap, 64, 24)
	roomWaitText(t, app, sim, "after the wrapped row")
	check := func(stage string, minLines int) {
		t.Helper()
		g := uiEval(t, app, func() [4]int {
			m, r, b := roomMarkdownRowGeometry(v, 0)
			return [4]int{m, r.H, b.H, r.Y}
		})
		measured, slot, rendered, y := g[0], g[1], g[2], g[3]
		if measured < minLines {
			t.Fatalf("%s: the paragraph must wrap to at least %d lines, measured %d", stage, minLines, measured)
		}
		if measured != slot || rendered != measured {
			t.Fatalf("%s: measured %d, row slot %d, rendered body %d - they must agree", stage, measured, slot, rendered)
		}
		now := uiText(t, app, sim)
		if alphaY := roomRowContaining(now, "alpha_dev"); alphaY != y {
			t.Fatalf("%s: the row draws at y %d, want its slot %d:\n%s", stage, alphaY, y, now)
		}
		if last := roomRowContaining(now, "wraps around"); last != y+measured-1 {
			t.Fatalf("%s: the last wrapped line must be the row's last line (row y %d, height %d, last at %d):\n%s", stage, y, measured, last, now)
		}
		if next := roomRowContaining(now, "after the wrapped row"); next != y+measured {
			t.Fatalf("%s: the next row must start right below the wrapped row (want y %d, got %d):\n%s", stage, y+measured, next, now)
		}
	}
	check("64 cols", 3)

	// Wider: fewer lines, the same agreement, nothing clipped.
	uiEval(t, app, func() bool {
		sim.SetSize(100, 24)
		sim.Clear()
		sim.Show()
		app.RequestRender()
		return true
	})
	waitForUI(t, app, "frame laid out at 100 cols", func() bool { return v.Frame().Bounds.W == 100 })
	roomWaitText(t, app, sim, "after the wrapped row")
	if got := uiEval(t, app, func() int { m, _, _ := roomMarkdownRowGeometry(v, 0); return m }); got != 2 {
		t.Fatalf("at 100 cols the paragraph wraps to 2 lines, measured %d", got)
	}
	check("100 cols", 2)
}

// (5) The parse cache: the list re-measures every row at every Update (Reload),
// so an unchanged row keeps its rendered body - the same widgets, re-attached
// to the fresh row node - and nothing is parsed again. There is no clean
// counter seam in the renderer (the parse lives inside widgets.Markdown), so
// this is the structural check: the cached body's identity across a refresh.
func TestRoomViewMarkdownParseCachedAcrossRefreshes(t *testing.T) {
	snap := roomMarkdownSnapshot()
	v, app, sim, _ := newRoomView(t, snap)
	roomWaitText(t, app, sim, "• two")
	first := uiEval(t, app, func() *roomMarkdown { return v.markdownBody(1) })
	if first == nil {
		t.Fatal("the seat row has no markdown body")
	}
	nodes := uiEval(t, app, func() []*core.Node { return first.nodes() })

	// A second Update with the same snapshot (what every roster refresh does).
	roomUpdate(t, v, app, snap)
	roomWaitText(t, app, sim, "• two")
	if got := uiEval(t, app, func() *roomMarkdown { return v.markdownBody(1) }); got != first {
		t.Fatal("an unchanged row must keep its parsed body across Update")
	}
	if problem := uiEval(t, app, func() string {
		row := roomRowNode(v, 1)
		if row == nil {
			return "the row node is missing"
		}
		if first.body.ParentNode != row {
			return "the cached body is not attached to the live row"
		}
		for i, n := range first.nodes() {
			if n != nodes[i] {
				return fmt.Sprintf("widget %d was rebuilt", i)
			}
		}
		return ""
	}); problem != "" {
		t.Fatal(problem)
	}

	// A changed text rebuilds that row's body.
	changed := roomMarkdownSnapshot()
	changed.Messages[1].Text = "now **different**"
	roomUpdate(t, v, app, changed)
	roomWaitText(t, app, sim, "different")
	if got := uiEval(t, app, func() *roomMarkdown { return v.markdownBody(1) }); got == first {
		t.Fatal("a changed row must rebuild its body")
	}
}

// (6) A link in a seat row is clickable like in the transcript: a click copies
// the URL and the strip says so, in the interface language.
func TestRoomViewMarkdownLinkClickCopies(t *testing.T) {
	snap := roomTestSnapshot()
	snap.Messages = []RoomRow{
		{From: "alpha", Text: "see [the docs](https://example.com/x) here", Kind: peers.KindPost},
	}
	v, app, sim, _ := newRoomView(t, snap)
	text := roomWaitText(t, app, sim, "the docs")
	y := roomRowContaining(text, "the docs")
	line := strings.Split(text, "\n")[y]
	clickCell(t, sim, strings.Index(line, "docs"), y)
	waitForUI(t, app, "the link click copied the URL", func() bool { return v.copiedURL == "https://example.com/x" })
	roomWaitText(t, app, sim, "已复制 https://example.com/x")
	if got := uiEval(t, app, func() bool { return app.Focused() == v.composer.Node }); !got {
		t.Fatal("a link click must not take the keyboard from the composer")
	}
}

// The rule: a post from a seat (a roster agent, the Room host, or a seat that
// has since closed) is markdown; everything else is plain.
func TestRoomRowIsMarkdown(t *testing.T) {
	for _, tc := range []struct {
		row  RoomRow
		want bool
	}{
		{RoomRow{From: "alpha", Kind: peers.KindPost}, true},
		{RoomRow{From: "room", Kind: peers.KindPost}, true},
		{RoomRow{From: "gone-seat", Kind: peers.KindPost}, true},
		{RoomRow{From: peers.Human, Kind: peers.KindPost}, false},
		{RoomRow{From: peers.SystemFrom, Kind: peers.KindPost}, false},
		{RoomRow{From: "", Kind: peers.KindPost}, false},
		{RoomRow{From: "room", Kind: peers.KindNotice}, false},
		{RoomRow{From: "room", Kind: peers.KindJoin}, false},
		{RoomRow{From: "room", Kind: peers.KindLeave}, false},
		{RoomRow{From: "alpha", Kind: peers.KindAssignment}, false},
		{RoomRow{From: "alpha", Kind: peers.KindDeclination}, false},
		{RoomRow{From: peers.RemoteName("nick", "agent"), Kind: peers.KindPost}, false},
		{RoomRow{From: peers.RemoteName("nick", peers.Human), Kind: peers.KindPost}, false},
	} {
		if got := roomRowIsMarkdown(tc.row); got != tc.want {
			t.Errorf("roomRowIsMarkdown(%q %q) = %v, want %v", tc.row.From, tc.row.Kind, got, tc.want)
		}
	}
}

// Two rows with the same text never share widgets (a node has one parent),
// and the view's cache drops the rows that left the snapshot.
func TestRoomViewMarkdownBodiesArePerRow(t *testing.T) {
	snap := roomMarkdownSnapshot()
	snap.Messages = append(snap.Messages, RoomRow{From: "beta", Text: roomMarkdownFixture, Kind: peers.KindPost})
	v, app, sim, _ := newRoomView(t, snap)
	roomWaitText(t, app, sim, "• two")
	pair := uiEval(t, app, func() [2]*roomMarkdown { return [2]*roomMarkdown{v.markdownBody(1), v.markdownBody(3)} })
	a, b := pair[0], pair[1]
	if a == nil || b == nil || a == b {
		t.Fatalf("two rows with the same text must have their own bodies: %p %p", a, b)
	}
	roomUpdate(t, v, app, roomMarkdownSnapshot())
	roomWaitText(t, app, sim, "• two")
	// Only the seat rows have bodies: alpha's stays, beta's (index 3) is gone.
	if got := uiEval(t, app, func() int { return len(v.mdRows) }); got != 1 {
		t.Fatalf("the cache must drop rows that left the snapshot: %d entries", got)
	}
	if got := uiEval(t, app, func() bool { _, ok := v.mdRows[3]; return ok }); got {
		t.Fatal("the beta row's body must be dropped with its row")
	}
}
