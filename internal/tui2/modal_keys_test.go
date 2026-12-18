package tui2

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestGlobalShortcutsSuppressedBehindModal(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App:             app,
		SessionName:     "modal-guard",
		Backend:         &fakeBackend{},
		ActiveSessionID: "modal-guard",
	})
	stop := startRun(t, app)
	defer stop()

	uiEval(t, app, func() bool { sh.OpenHelp(); return true })
	waitForUI(t, app, "help open", func() bool { return sh.liveTopLayer() != nil })
	before := sh.sidebarShown
	sim.InjectKey(tcell.KeyCtrlB, 0, 0)
	waitForUI(t, app, "sidebar unchanged behind modal", func() bool { return sh.sidebarShown == before })
	if sh.sidebarShown != before {
		t.Fatalf("Ctrl+B toggled sidebar behind a modal")
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "help closed", func() bool { return sh.liveTopLayer() == nil })
}
