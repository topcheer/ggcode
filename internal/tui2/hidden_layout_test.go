package tui2

import (
	"context"
	"fmt"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// hiddenLayoutFixture is two shells on their own frames under one App and a
// screen switcher, the fleet's shape (cmd/ggcode peer seats): one panel shown,
// the other hidden - its frame detached from the root, as Screens leaves it.
type hiddenLayoutFixture struct {
	app     *opentui.App
	sim     tcell.SimulationScreen
	screens *Screens
	frames  []*core.Node
	shells  []*Shell
}

func newHiddenLayoutFixture(t *testing.T, visible int) *hiddenLayoutFixture {
	t.Helper()
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	screens := NewScreens(app)
	backend := &fakeBackend{info: SessionInfo{WorkingDir: t.TempDir(), SessionID: "hidden-layout", Model: "m1"}}
	backend.runFn = func(_ context.Context, _ string, _ TurnRequest) error { return nil }
	f := &hiddenLayoutFixture{app: app, sim: sim, screens: screens}
	for i := 0; i < 2; i++ {
		frame := core.NewNode(fmt.Sprintf("tui2.frame.hidden-layout.%d", i))
		f.frames = append(f.frames, frame)
		f.shells = append(f.shells, New(Options{App: app, FrameHost: frame, NoFocus: i != visible,
			SessionName: fmt.Sprintf("shell-%d", i), Backend: backend, StatusLine: config.StatusLineConfig{}}))
		screens.Register(frame)
	}
	startRun(t, app)
	f.show(t, visible)
	return f
}

// show switches the screen on the UI goroutine, as the fleet does (app.Post).
func (f *hiddenLayoutFixture) show(t *testing.T, i int) {
	t.Helper()
	frame := f.frames[i]
	uiEval(t, f.app, func() bool { f.screens.Show(frame); return true })
}

// TestHiddenShellDefersLayoutUntilShown pins the Room-host profile fix
// (2027-01-02: wrapWord/glyphsFromText/layoutTextTable allocated ~43 GB in 3 h
// across 35 seats): a shell whose frame is off screen keeps its content model
// current but does no transcript layout - no row measure (entryHeight is where
// the wrap and table layout happen), no row build - and lays out exactly once,
// with the current content, when its frame is shown again.
func TestHiddenShellDefersLayoutUntilShown(t *testing.T) {
	f := newHiddenLayoutFixture(t, 0)
	hidden := f.shells[1]
	if !hidden.hidden() {
		t.Fatal("the second shell's frame is detached: it must read as hidden")
	}
	if f.shells[0].hidden() {
		t.Fatal("the shown shell must not read as hidden")
	}
	layoutMeasures.Store(0)
	layoutBuilds.Store(0)

	const lines = 200
	uiEval(t, f.app, func() bool {
		for i := 0; i < lines; i++ {
			hidden.AppendMessage(Message{Role: "user", Text: fmt.Sprintf("hidden line %d", i)})
		}
		return true
	})
	// Renders still happen (the shown screen); the hidden shell must not be
	// measured or built by any of them.
	uiEval(t, f.app, func() bool { f.app.RenderFrame(); f.app.RenderFrame(); return true })
	if got := len(hidden.entries); got != lines {
		t.Fatalf("hidden shell lost content: %d entries, want %d", got, lines)
	}
	if m, b := layoutMeasures.Load(), layoutBuilds.Load(); m != 0 || b != 0 {
		t.Fatalf("hidden shell laid out while off screen: %d row measures, %d row builds; want 0/0", m, b)
	}

	f.show(t, 1)
	want := fmt.Sprintf("hidden line %d", lines-1)
	waitText(t, f.app, f.sim, want)
	if off, max := hidden.list.Offset(), hidden.list.MaxOffset(); off != max {
		t.Fatalf("stale scroll position after show: offset %d, bottom %d", off, max)
	}
	if m := layoutMeasures.Load(); m != lines {
		t.Fatalf("shown shell measured %d rows, want exactly the %d pending rows", m, lines)
	}
	if b := layoutBuilds.Load(); b == 0 || b >= lines {
		t.Fatalf("shown shell built %d rows, want the visible rows only (1..%d)", b, lines-1)
	}
	// Nothing else is pending: further frames add no measure.
	uiEval(t, f.app, func() bool { f.app.RenderFrame(); return true })
	if m := layoutMeasures.Load(); m != lines {
		t.Fatalf("a settled shown shell kept measuring: %d rows, want %d", m, lines)
	}
}

// TestHiddenShellSkipsStreamingRowMeasures pins the hot path itself: a seat
// the human watched and then left (its rows were measured) keeps streaming -
// every delta used to re-measure the growing row through VirtualList.Refresh
// while the panel was off screen. Now the row is measured once when shown.
func TestHiddenShellSkipsStreamingRowMeasures(t *testing.T) {
	f := newHiddenLayoutFixture(t, 1)
	hidden := f.shells[1]
	uiEval(t, f.app, func() bool {
		hidden.appendAssistantText("streamed answer:")
		return true
	})
	waitText(t, f.app, f.sim, "streamed answer:")

	// The human switches to the other panel; the seat keeps streaming.
	f.show(t, 0)
	layoutMeasures.Store(0)
	layoutBuilds.Store(0)
	const deltas = 20
	uiEval(t, f.app, func() bool {
		for i := 0; i < deltas; i++ {
			hidden.appendAssistantText(" tail")
		}
		hidden.refreshRunningToolRows()
		hidden.refreshOpenReasoningRows()
		return true
	})
	uiEval(t, f.app, func() bool { f.app.RenderFrame(); return true })
	if m, b := layoutMeasures.Load(), layoutBuilds.Load(); m != 0 || b != 0 {
		t.Fatalf("streaming into a hidden shell laid out: %d row measures, %d row builds; want 0/0", m, b)
	}

	f.show(t, 1)
	waitText(t, f.app, f.sim, "tail tail tail")
	if m := layoutMeasures.Load(); m != 1 {
		t.Fatalf("shown shell measured %d rows, want exactly the one changed row", m)
	}
	if b := layoutBuilds.Load(); b != 1 {
		t.Fatalf("shown shell built %d rows, want the one changed row", b)
	}
}
