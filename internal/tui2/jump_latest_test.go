package tui2

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// newJumpShell builds a shell whose transcript overflows the viewport and
// returns a helper that re-renders a frame and returns the screen text.
func newJumpShell(t *testing.T, rows int) (*Shell, func() string) {
	t.Helper()
	sim := newSim(t, 80, 24)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "jump", Backend: &fakeBackend{}})
	for i := 0; i < rows; i++ {
		sh.appendEntry(&Entry{Kind: EntrySystem, Text: fmt.Sprintf("line %d", i), Done: true}, false)
	}
	app.RenderFrame()
	return sh, func() string {
		app.RenderFrame()
		return screenText(sim)
	}
}

func TestJumpLatestHotspotTracksScroll(t *testing.T) {
	sh, text := newJumpShell(t, 80)
	if sh.list.MaxOffset() <= 0 {
		t.Fatalf("expected an overflowing transcript, maxOffset=%d", sh.list.MaxOffset())
	}
	if sh.jumpBottom.Node.Visible {
		t.Fatal("hotspot must be hidden while the list follows the bottom")
	}
	if strings.Contains(text(), "Latest") {
		t.Fatal("hotspot must not render while at the bottom")
	}

	// Wheel and scrollbar drags are handled inside the list; the shell syncs
	// the hotspot afterwards (ticker in the app, direct call here).
	sh.list.ScrollBy(-5)
	sh.syncJumpBottom()
	if !sh.jumpBottom.Node.Visible {
		t.Fatal("hotspot must show once the user scrolled away from the bottom")
	}
	if !strings.Contains(text(), "Latest") {
		t.Fatalf("hotspot should render over the transcript:\n%s", text())
	}

	// Anchored to the transcript's bottom edge, inside its horizontal bounds.
	btn, list := sh.jumpBottom.Node.Bounds, sh.list.Node.Bounds
	if btn.Y+btn.H != list.Y+list.H || btn.X < list.X || btn.X+btn.W > list.X+list.W {
		t.Fatalf("hotspot bounds %v should sit on the list's bottom edge %v", btn, list)
	}

	// New output while reading history keeps the hotspot visible and must not
	// yank the view back down.
	before := sh.list.Offset()
	sh.appendEntry(&Entry{Kind: EntryAssistant, Text: "streamed", Done: true}, false)
	text()
	sh.syncJumpBottom()
	if !sh.jumpBottom.Node.Visible || sh.list.Offset() != before {
		t.Fatalf("view must stay put while reading history: offset=%d want %d visible=%v", sh.list.Offset(), before, sh.jumpBottom.Node.Visible)
	}

	// Clicking returns to the newest row and resumes following.
	sh.jumpToLatest()
	if sh.jumpBottom.Node.Visible {
		t.Fatal("hotspot must hide after jumping to the latest row")
	}
	if sh.list.Offset() != sh.list.MaxOffset() {
		t.Fatalf("offset=%d want maxOffset=%d", sh.list.Offset(), sh.list.MaxOffset())
	}
	if strings.Contains(text(), "Latest") {
		t.Fatal("hotspot must disappear from the screen after the jump")
	}

	// Following resumed: appended rows keep the view pinned to the bottom.
	sh.appendEntry(&Entry{Kind: EntryAssistant, Text: "more", Done: true}, false)
	text()
	sh.syncJumpBottom()
	if sh.jumpBottom.Node.Visible || sh.list.Offset() != sh.list.MaxOffset() {
		t.Fatalf("list should keep following the bottom: offset=%d max=%d visible=%v", sh.list.Offset(), sh.list.MaxOffset(), sh.jumpBottom.Node.Visible)
	}
}

func TestJumpLatestHotspotHiddenWithoutTranscript(t *testing.T) {
	sh, _ := newJumpShell(t, 3)
	sh.entries = nil
	sh.list.Reload(0)
	sh.updateTranscriptVisibility()
	sh.syncJumpBottom()
	if sh.jumpBottom.Node.Visible || sh.list.Node.Visible {
		t.Fatalf("hotspot and list must both hide with an empty transcript: hotspot=%v list=%v", sh.jumpBottom.Node.Visible, sh.list.Node.Visible)
	}
}

func TestJumpLatestHotspotLabelFollowsLanguage(t *testing.T) {
	sh, _ := newJumpShell(t, 3)
	if got := sh.jumpBottom.Label; got != "↓ Latest" {
		t.Fatalf("en label = %q", got)
	}
	sh.SetLanguage("zh")
	if got := sh.jumpBottom.Label; got != "↓ 最新" {
		t.Fatalf("zh label = %q", got)
	}
}

// Real path with the app loop running: a mouse wheel scroll over the
// transcript is handled inside the list, the ticker-synced hotspot appears,
// and a real click on it returns to the newest row and resumes following.
func TestJumpLatestHotspotWheelAndClick(t *testing.T) {
	sim := newSim(t, 80, 24)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "jump", Backend: &fakeBackend{}})
	for i := 0; i < 80; i++ {
		sh.appendEntry(&Entry{Kind: EntrySystem, Text: fmt.Sprintf("line %d", i), Done: true}, false)
	}
	stop := startRun(t, app)
	defer stop()
	waitForUI(t, app, "transcript layout", func() bool { return sh.list.MaxOffset() > 0 })

	listCenter := uiEval(t, app, func() [2]int {
		b := sh.list.Node.Bounds
		return [2]int{b.X + 10, b.Y + b.H/2}
	})
	for i := 0; i < 3; i++ {
		sim.InjectMouse(listCenter[0], listCenter[1], tcell.WheelUp, tcell.ModNone)
	}
	waitForUI(t, app, "hotspot visible after wheel scroll", func() bool { return sh.jumpBottom.Node.Visible })
	if atBottom := uiEval(t, app, func() bool { return sh.list.Offset() == sh.list.MaxOffset() }); atBottom {
		t.Fatal("wheel scroll should leave the bottom")
	}
	rendered := uiEval(t, app, func() string { app.RenderFrame(); return screenText(sim) })
	if !strings.Contains(rendered, "Latest") {
		t.Fatalf("hotspot should render over the transcript:\n%s", rendered)
	}

	center := uiEval(t, app, func() [2]int {
		b := sh.jumpBottom.Node.Bounds
		return [2]int{b.X + b.W/2, b.Y + b.H/2}
	})
	clickCell(t, sim, center[0], center[1])
	waitForUI(t, app, "back at the newest row", func() bool { return sh.list.Offset() == sh.list.MaxOffset() })
	waitForUI(t, app, "hotspot hidden after the click", func() bool { return !sh.jumpBottom.Node.Visible })
}
