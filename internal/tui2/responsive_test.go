package tui2

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func resizeSim(t *testing.T, sim tcell.SimulationScreen, w, h int) {
	t.Helper()
	sim.SetSize(w, h)
	if err := sim.PostEvent(tcell.NewEventResize(w, h)); err != nil {
		t.Fatalf("post resize event: %v", err)
	}
}

func TestSidebarAutoHidesOnNarrowResizeAndRestores(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "responsive", Backend: &fakeBackend{},
		Messages: []Message{{Role: "user", Text: "hello responsive"}},
	})
	startRun(t, app)
	waitText(t, app, sim, "SESSIONS")

	// Narrowing below the threshold auto-hides the sidebar and gives the
	// transcript the full width.
	resizeSim(t, sim, 52, 24)
	waitForUI(t, app, "sidebar auto-hidden on narrow terminal", func() bool {
		return !sh.sidebarShown && !sh.sidebarWrap.Visible && sh.autoSidebarHidden
	})
	waitNoText(t, app, sim, "SESSIONS")
	waitForUI(t, app, "main pane uses requested width", func() bool {
		return app.Root().Bounds.W == 52 && sh.list.Node.Bounds.W >= 40
	})

	// Widening restores the automatically hidden sidebar.
	resizeSim(t, sim, 100, 28)
	waitForUI(t, app, "sidebar restored on wide terminal", func() bool {
		return sh.sidebarShown && sh.sidebarWrap.Visible && !sh.autoSidebarHidden
	})
	waitText(t, app, sim, "SESSIONS")

	// A manual toggle overrides auto-hide while the terminal stays narrow.
	resizeSim(t, sim, 52, 24)
	waitForUI(t, app, "sidebar auto-hidden again", func() bool {
		return !sh.sidebarShown && sh.autoSidebarHidden
	})
	sim.InjectKey(tcell.KeyCtrlB, 0, 0)
	waitForUI(t, app, "manual toggle reopens narrow sidebar", func() bool {
		return sh.sidebarShown && sh.sidebarWrap.Visible && !sh.autoSidebarHidden
	})
	// A further narrow resize must not override the user's choice.
	resizeSim(t, sim, 54, 24)
	time.Sleep(30 * time.Millisecond)
	if got := uiEval(t, app, func() bool { return sh.sidebarShown }); !got {
		t.Fatal("manual narrow sidebar was auto-hidden by another resize")
	}
	resizeSim(t, sim, 100, 28)
	waitForUI(t, app, "user choice preserved after widening", func() bool {
		return sh.sidebarShown && sh.sidebarWrap.Visible
	})
	if text := uiText(t, app, sim); !strings.Contains(text, "SESSIONS") {
		t.Fatalf("sidebar missing after resize sequence:\n%s", text)
	}
}
