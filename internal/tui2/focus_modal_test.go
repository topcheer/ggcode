package tui2

import (
	"context"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestTurnCompletionDoesNotStealModalFocus(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	release := make(chan struct{})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	sh := New(Options{App: app, SessionName: "focus", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "run in background")
	waitForUI(t, app, "turn running", func() bool { return sh.running })

	// Open the palette while the turn is in flight.
	sim.InjectKey(tcell.KeyCtrlP, 0, 0)
	waitText(t, app, sim, "Commands")
	waitForUI(t, app, "palette input focused", func() bool {
		return sh.paletteOpen && sh.paletteIn != nil && app.Focused() == sh.paletteIn.Node
	})

	// Completing the turn must not steal focus from the open modal.
	close(release)
	waitForUI(t, app, "turn completed while palette open", func() bool {
		return !sh.running && sh.paletteOpen
	})
	waitForUI(t, app, "palette keeps focus after turn completion", func() bool {
		return app.Focused() == sh.paletteIn.Node
	})
	if got := uiEval(t, app, func() string { return sh.paletteIn.Value() }); got != "" {
		t.Fatalf("palette filter unexpectedly changed: %q", got)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Commands")
	waitForUI(t, app, "composer focus restored after closing palette", func() bool {
		return app.Focused() == sh.composer.Node
	})
}
