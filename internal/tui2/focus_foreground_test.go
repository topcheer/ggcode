package tui2

import (
	"context"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/go-opentui/opentui"
)

// A hidden panel (IsForeground false: the human looks at the Room) never
// takes the keyboard - not at construction, not when its turn finishes. The
// UX journey found the home agent's finished turn pulling the focus off the
// Room into the hidden panel's composer (2026-12-29).
func TestHiddenShellNeverTakesTheKeyboard(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{WorkingDir: t.TempDir(), SessionID: "focus", Model: "m1"}}
	backend.runFn = func(_ context.Context, _ string, _ TurnRequest) error { return nil }
	// A remote-bound seat: foreground for approvals, but not on display.
	hidden := New(Options{App: app, SessionName: "focus", Backend: backend,
		StatusLine: config.StatusLineConfig{}, IsForeground: func() bool { return true }, IsVisible: func() bool { return false }})
	if app.Focused() != nil {
		t.Fatalf("a hidden shell took the keyboard at construction: %v", app.Focused())
	}
	stop := startRun(t, app)
	defer stop()
	uiEval(t, app, func() bool {
		hidden.startTurnAs("hidden work", nil, "")
		hidden.finishTurn(int(hidden.nextTurn), nil)
		return true
	})
	if f := app.Focused(); f != nil {
		t.Fatalf("a hidden shell took the keyboard when its turn finished: %v", f)
	}
	// The foreground shell does take it back, as before.
	front := New(Options{App: app, SessionName: "front", Backend: backend,
		StatusLine: config.StatusLineConfig{}, NoFocus: true, IsForeground: func() bool { return true }})
	uiEval(t, app, func() bool {
		front.startTurnAs("front work", nil, "")
		front.finishTurn(int(front.nextTurn), nil)
		return true
	})
	if f := app.Focused(); f == nil || f != front.composer.Node {
		t.Fatalf("the foreground shell must take the keyboard back after a turn: %v", f)
	}
}
