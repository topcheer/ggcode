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

// Owner report 2027-01-01 ("room界面的用户体验需要做如下优化 1. 输入框回车自动滚动到底部
// 2. 当主界面不在底部的时候增加回到底部浮层，点击回到底部"): Enter in the composer returns
// the stream to its newest row at once, and a "↓ 回到底部" pill floats over the
// stream's bottom-right corner whenever the view is not at the bottom - a click
// on it (or Enter on an empty composer) scrolls back down and hides it.

// roomLongSnapshot is the test snapshot with an n-row stream ("line 00" to
// "line n-1"), more than the 120x30 viewport shows, so the stream can be
// scrolled away from its bottom.
func roomLongSnapshot(n int) RoomSnapshot {
	snap := roomTestSnapshot()
	snap.Messages = make([]RoomRow, n)
	for i := range snap.Messages {
		snap.Messages[i] = RoomRow{From: "room", Text: fmt.Sprintf("line %02d", i), Kind: peers.KindNotice}
	}
	return snap
}

// roomAtBottom reports whether the stream shows its newest row (the list's
// own definition of the bottom).
func roomAtBottom(v *RoomView) bool {
	return v.stream.MaxOffset() > 0 && v.stream.Offset() >= v.stream.MaxOffset()
}

// roomFirstVisible is the index of the stream's first visible row (-1 when
// none).
func roomFirstVisible(v *RoomView) int {
	idx := v.stream.VisibleIndices()
	if len(idx) == 0 {
		return -1
	}
	return idx[0]
}

// roomUpdate applies the snapshot on the UI thread (Update reloads the list,
// whose rows come back at the next layout) and waits for that layout.
func roomUpdate(t *testing.T, v *RoomView, app *opentui.App, snap RoomSnapshot) {
	t.Helper()
	uiEval(t, app, func() bool { v.Update(snap); return true })
	waitForUI(t, app, "the stream re-laid out after Update", func() bool {
		return v.stream.Count() == len(snap.Messages) && roomFirstVisible(v) >= 0
	})
}

// roomScrollUp wheels the stream away from its bottom like a reader does (one
// notch is three rows) and waits for the offset to leave MaxOffset; it returns
// the first visible row.
func roomScrollUp(t *testing.T, v *RoomView, app *opentui.App, sim tcell.SimulationScreen, notches int) int {
	t.Helper()
	if !uiEval(t, app, func() bool { return roomAtBottom(v) }) {
		t.Fatal("the test needs the stream at the bottom before scrolling up")
	}
	c := uiEval(t, app, func() [2]int {
		b := v.stream.Node.Bounds
		return [2]int{b.X + 10, b.Y + b.H/2}
	})
	for i := 0; i < notches; i++ {
		before := uiEval(t, app, func() int { return v.stream.Offset() })
		sim.InjectMouse(c[0], c[1], tcell.WheelUp, tcell.ModNone)
		waitForUI(t, app, "the wheel notch scrolled the stream up", func() bool {
			return v.stream.Offset() < before
		})
	}
	waitForUI(t, app, "the wheel scrolled the stream away from the bottom", func() bool {
		return v.stream.MaxOffset() > 0 && v.stream.Offset() < v.stream.MaxOffset()
	})
	// The rows catch up with the offset at the next layout (one-row-high rows:
	// the first visible row is the offset).
	waitForUI(t, app, "the visible rows follow the wheel", func() bool { return roomFirstVisible(v) == v.stream.Offset() })
	return uiEval(t, app, func() int { return roomFirstVisible(v) })
}

// (a) Enter in the composer scrolls the stream to the bottom: the message goes
// to OnSay and the view is at its newest row at once, the host's next snapshot
// (carrying the sent row) keeps it there, and Enter on an empty line is the
// keyboard way back down.
func TestRoomViewEnterScrollsStreamToBottom(t *testing.T) {
	v, app, sim, cb := newRoomView(t, roomLongSnapshot(40))
	roomWaitText(t, app, sim, "line 39")
	roomScrollUp(t, v, app, sim, 3)
	roomWaitNoText(t, app, sim, "line 39")

	// A message sent from up there: OnSay fires and the stream is at the
	// bottom immediately - before the host's snapshot with the new row.
	sim.InjectKeyBytes([]byte("hello from up here"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "OnSay received the text", func() bool { return cb.has("say", "hello from up here") })
	waitForUI(t, app, "Enter must scroll the stream to the bottom at once", func() bool { return roomAtBottom(v) })
	roomWaitText(t, app, sim, "line 39")
	if roomRowContaining(uiText(t, app, sim), "line 00") >= 0 {
		t.Fatalf("the oldest rows must be scrolled out after Enter:\n%s", uiText(t, app, sim))
	}

	// The host's next snapshot carries the sent row: the view follows it.
	snap := roomLongSnapshot(40)
	snap.Messages = append(snap.Messages, RoomRow{From: "human", Text: "hello from up here", Kind: peers.KindPost})
	roomUpdate(t, v, app, snap)
	roomWaitText(t, app, sim, "hello from up here")
	if got := uiEval(t, app, func() bool { return roomAtBottom(v) }); !got {
		t.Fatal("the sent row must keep the view at the bottom")
	}

	// Enter on an empty composer: nothing is sent, the view still returns to
	// the bottom (the keyboard path to the pill's action).
	roomScrollUp(t, v, app, sim, 3)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "Enter on an empty line scrolls to the bottom", func() bool { return roomAtBottom(v) })
	if got := cb.says(); got != 1 {
		t.Fatalf("an empty Enter must not send: OnSay fired %d time(s)", got)
	}
	// The composer keeps the focus and stays empty throughout.
	if got := uiEval(t, app, func() string {
		if app.Focused() != v.composer.Node {
			return "focus elsewhere"
		}
		return v.composer.Value()
	}); got != "" {
		t.Fatalf("Enter must leave the focus on the composer and the composer empty: %q", got)
	}
}

// (b) The pill: hidden at the bottom, shown once the reader scrolled up, drawn
// over the stream's bottom edge but never over the composer; a click scrolls
// to the bottom, hides it and leaves the keyboard on the composer.
func TestRoomViewBackToBottomPillTracksTheBottom(t *testing.T) {
	v, app, sim, _ := newRoomView(t, roomLongSnapshot(40))
	roomWaitText(t, app, sim, "line 39")
	if got := uiEval(t, app, func() bool { return v.backToBottom.Node.Visible }); got {
		t.Fatal("the pill must be hidden while the stream is at the bottom")
	}
	if strings.Contains(roomStripped(t, app, sim), "回到底部") {
		t.Fatalf("the pill must not render at the bottom:\n%s", uiText(t, app, sim))
	}

	roomScrollUp(t, v, app, sim, 3)
	waitForUI(t, app, "the pill shows once the reader scrolled up", func() bool { return v.backToBottom.Node.Visible })
	roomWaitText(t, app, sim, "↓ 回到底部")
	// Anchored to the stream's bottom edge inside its horizontal bounds, so it
	// never covers the composer below the stream.
	rects := uiEval(t, app, func() [3]core.Rect {
		return [3]core.Rect{v.backToBottom.Node.Bounds, v.stream.Node.Bounds, v.composer.Node.Bounds}
	})
	btn, stream, composer := rects[0], rects[1], rects[2]
	if btn.W <= 0 || btn.H <= 0 {
		t.Fatalf("the pill must be laid out: %v", btn)
	}
	if btn.Y+btn.H != stream.Y+stream.H || btn.X < stream.X || btn.X+btn.W > stream.X+stream.W {
		t.Fatalf("the pill %v must sit on the stream's bottom edge %v", btn, stream)
	}
	if btn.Y+btn.H > composer.Y {
		t.Fatalf("the pill %v must not cover the composer %v", btn, composer)
	}

	// A real click on it: back at the bottom, the pill is gone, and the
	// keyboard stays in the composer.
	center := uiEval(t, app, func() [2]int {
		b := v.backToBottom.Node.Bounds
		return [2]int{b.X + b.W/2, b.Y + b.H/2}
	})
	clickCell(t, sim, center[0], center[1])
	waitForUI(t, app, "the click returns the stream to the bottom", func() bool { return roomAtBottom(v) })
	waitForUI(t, app, "the pill hides after the click", func() bool { return !v.backToBottom.Node.Visible })
	roomWaitNoText(t, app, sim, "回到底部")
	roomWaitText(t, app, sim, "line 39")
	if got := uiEval(t, app, func() bool { return app.Focused() == v.composer.Node }); !got {
		t.Fatal("a click on the pill must not take the keyboard from the composer")
	}
	// Following resumed: a later row keeps the view at the bottom.
	snap := roomLongSnapshot(40)
	snap.Messages = append(snap.Messages, RoomRow{From: "alpha", Text: "after the jump", Kind: peers.KindPost})
	roomUpdate(t, v, app, snap)
	roomWaitText(t, app, sim, "after the jump")
	if got := uiEval(t, app, func() bool { return roomAtBottom(v) && !v.backToBottom.Node.Visible }); !got {
		t.Fatal("the view must keep following the bottom after the jump")
	}
}

// (c) New rows while the reader is up there: the view stays on its rows (no
// jump), the newest rows stay out of view and the pill stays up; PgDn pages
// back down and the pill hides exactly when the bottom is reached.
func TestRoomViewBackToBottomPillStaysAcrossNewRows(t *testing.T) {
	v, app, sim, _ := newRoomView(t, roomLongSnapshot(100))
	roomWaitText(t, app, sim, "line 99")
	first := roomScrollUp(t, v, app, sim, 8)
	if first < 0 || first > 50 {
		t.Fatalf("the reader must be far enough up that one PgDn stays off the bottom: first=%d", first)
	}

	snap := roomLongSnapshot(100)
	for i := 0; i < 5; i++ {
		snap.Messages = append(snap.Messages, RoomRow{From: "alpha", Text: fmt.Sprintf("arrived %d", i), Kind: peers.KindPost})
	}
	roomUpdate(t, v, app, snap)
	roomWaitText(t, app, sim, "↓ 回到底部")
	if got := uiEval(t, app, func() int { return roomFirstVisible(v) }); got != first {
		t.Fatalf("new rows must not move the reader: first visible %d, want %d", got, first)
	}
	roomWaitNoText(t, app, sim, "line 99")
	text := roomWaitNoText(t, app, sim, "arrived")
	if roomRowContaining(text, fmt.Sprintf("line %02d", first)) < 0 {
		t.Fatalf("the reader's rows must still be in view:\n%s", text)
	}
	if got := uiEval(t, app, func() bool { return v.backToBottom.Node.Visible }); !got {
		t.Fatal("the pill must stay up while the reader is away from the bottom")
	}

	// PgDn pages down; the pill stays up until the bottom is reached.
	sim.InjectKey(tcell.KeyPgDn, 0, 0)
	waitForUI(t, app, "PgDn moved the stream down", func() bool { return roomFirstVisible(v) > first })
	if got := uiEval(t, app, func() bool { return v.backToBottom.Node.Visible }); !got {
		t.Fatal("the pill must stay up while PgDn has not reached the bottom")
	}
	for i := 0; i < 3; i++ {
		sim.InjectKey(tcell.KeyPgDn, 0, 0)
	}
	waitForUI(t, app, "PgDn reaches the bottom", func() bool { return roomAtBottom(v) })
	waitForUI(t, app, "the pill hides at the bottom", func() bool { return !v.backToBottom.Node.Visible })
	roomWaitNoText(t, app, sim, "回到底部")
	roomWaitText(t, app, sim, "arrived 4")
}

// The pill's label is catalog text: English key, zh "↓ 回到底部", and routed
// through Tr like every other fixed Room string.
func TestRoomViewBackToBottomPillLabelFollowsLanguage(t *testing.T) {
	sim := newSim(t, roomTestW, roomTestH)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	seen := map[string]bool{}
	v := NewRoomView(RoomViewOptions{
		App: app,
		Tr: func(s string) string {
			seen[s] = true
			return trUILang("zh", s)
		},
		OnSay: func(string) {},
	})
	v.Update(roomLongSnapshot(40))
	NewScreens(app).Show(v.Frame())
	roomRunAtSize(t, app, sim, v.Frame())
	if !seen[roomBackToBottomLabel] {
		t.Fatalf("the pill label %q never went through Tr", roomBackToBottomLabel)
	}
	if got := v.backToBottom.Label; got != "↓ 回到底部" {
		t.Fatalf("zh pill label = %q", got)
	}
	bare := NewRoomView(RoomViewOptions{OnSay: func(string) {}})
	if got := bare.backToBottom.Label; got != roomBackToBottomLabel {
		t.Fatalf("a nil Tr must keep the English label: %q", got)
	}
}
