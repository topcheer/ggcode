package tui2

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestCustomKeybindingOverridesDefault(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "keys", Backend: &fakeBackend{},
		Keybindings: map[string]string{
			// alt+p is the running tool's follow/pause key (PR-R1b); alt+g is free.
			"palette.open": "alt+g",
			"toasts.open":  "ctrl+p",
		},
	})
	startRun(t, app)

	// ctrl+p was moved to notification history, so it must not open the palette.
	sim.InjectKey(tcell.KeyRune, 'p', tcell.ModCtrl)
	waitText(t, app, sim, "Notification history")
	waitForUI(t, app, "old palette key does not open palette", func() bool { return !sh.paletteOpen })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Notification history")

	// alt+g is the new palette binding.
	sim.InjectKey(tcell.KeyRune, 'g', tcell.ModAlt)
	waitText(t, app, sim, "Commands")
	waitForUI(t, app, "alt+g opens palette", func() bool { return sh.paletteOpen })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Commands")

	// /keys lists the effective binding.
	typeAndEnter(sim, "/keys")
	waitText(t, app, sim, "Shortcuts")
	waitText(t, app, sim, "alt+g")
	waitForUI(t, app, "effective binding recorded", func() bool {
		return sh.keyBindings["palette.open"] == "alt+g" && sh.keyBindings["toasts.open"] == "ctrl+p"
	})
}

func TestKeybindingConflictIsSkipped(t *testing.T) {
	app, sh := newKeybindingShell(t, map[string]string{
		"palette.open": "alt+t", // alt+t belongs to toasts.open
	})
	waitForUI(t, app, "conflict warning recorded", func() bool {
		return len(sh.keybindingWarnings) == 1 && sh.keyBindings["palette.open"] == "ctrl+p"
	})
}

func newKeybindingShell(t *testing.T, keybindings map[string]string) (*opentui.App, *Shell) {
	t.Helper()
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "keys", Backend: &fakeBackend{}, Keybindings: keybindings})
	startRun(t, app)
	return app, sh
}
