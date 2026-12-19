package tui2

import (
	"context"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

// Slash and shell commands are submitted through Submit but do not start an
// agent turn; remote status projectors must key off the real turn boundary.
func TestOnTurnStartSkipsSlashCommands(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	starts := make(chan struct{}, 4)
	backend := &fakeBackend{info: SessionInfo{WorkingDir: t.TempDir(), SessionID: "turn-start"}}
	backend.runFn = func(_ context.Context, _ string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{
		App: app, SessionName: "turn-start", Backend: backend,
		OnTurnStart: func() { starts <- struct{}{} },
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/help")
	waitForUI(t, app, "help panel", func() bool { return sh.helpOpen })
	select {
	case <-starts:
		t.Fatal("OnTurnStart fired for a slash command")
	case <-time.After(150 * time.Millisecond):
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "help closed", func() bool { return !sh.helpOpen })

	typeAndEnter(sim, "hello")
	select {
	case <-starts:
	case <-time.After(2 * time.Second):
		t.Fatal("OnTurnStart did not fire for a normal prompt")
	}
}
