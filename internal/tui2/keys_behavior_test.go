package tui2

import (
	"context"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestEscClearsDraftBeforeCancellingRun(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	cancelled := make(chan struct{}, 1)
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		<-ctx.Done()
		cancelled <- struct{}{}
		return ctx.Err()
	}
	sh := New(Options{App: app, SessionName: "esc-draft", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "long task")
	waitForUI(t, app, "turn running", func() bool { return sh.running })

	sim.InjectKeyBytes([]byte("draft"))
	waitForUI(t, app, "draft typed", func() bool { return sh.composer.Value() == "draft" })

	// Esc must clear the draft first, not cancel the running turn.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "draft cleared", func() bool { return sh.composer.Value() == "" })
	if !sh.Running() {
		t.Fatal("first Esc cancelled the run instead of clearing the draft")
	}
	select {
	case <-cancelled:
		t.Fatal("first Esc reached the backend cancel path")
	case <-time.After(150 * time.Millisecond):
	}

	// With an empty composer, the next Esc arms the two-step cancel.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitText(t, app, sim, "Press Esc or Ctrl+C again to stop")
	if !sh.Running() {
		t.Fatal("arming cancel stopped the run early")
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("second Esc did not cancel the run")
	}
	waitForUI(t, app, "turn cancelled after second Esc", func() bool { return !sh.running })
}

func TestEscChatModeClearsDraftBeforeExit(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "esc-chat", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	sim.InjectKey(tcell.KeyRune, '#', 0)
	waitForUI(t, app, "chat mode", func() bool { return sh.composerMode == composerChat })
	sim.InjectKeyBytes([]byte("draft"))
	waitForUI(t, app, "draft typed", func() bool { return sh.composer.Value() == "draft" })

	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "draft cleared", func() bool { return sh.composer.Value() == "" })
	waitForUI(t, app, "chat mode preserved", func() bool { return sh.composerMode == composerChat })

	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "chat mode exited", func() bool { return sh.composerMode == composerNormal })
}

func TestCtrlCQuitRequiresTwoPresses(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "quit", Backend: &fakeBackend{}})
	errCh := make(chan error, 1)
	go func() { errCh <- sh.Run() }()
	select {
	case <-app.Ready():
	case err := <-errCh:
		t.Fatalf("app exited early: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("app not ready")
	}
	t.Cleanup(func() { app.Quit() })
	waitText(t, app, sim, "Ask a question")

	sim.InjectKey(tcell.KeyCtrlC, 0, 0)
	waitText(t, app, sim, "Press Esc or Ctrl+C again to quit")
	select {
	case err := <-errCh:
		t.Fatalf("single ctrl+c exited the app: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	sim.InjectKey(tcell.KeyCtrlC, 0, 0)
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("app exit error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second ctrl+c did not exit the app")
	}
}

func TestCtrlCClosesOpenPanelInOnePress(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "panel", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	sim.InjectKey(tcell.KeyCtrlP, 0, 0)
	waitText(t, app, sim, "Commands")
	sim.InjectKey(tcell.KeyCtrlC, 0, 0)
	waitNoText(t, app, sim, "Commands")
	waitForUI(t, app, "composer focused after ctrl+c closed panel", func() bool {
		return app.Focused() == sh.composer.Node
	})
	if !sh.Running() {
		// still alive and usable
		typeAndEnter(sim, "after close")
		waitText(t, app, sim, "after close")
	}
}

func TestCtrlCCancelRequiresTwoPressesWhileRunning(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	cancelled := make(chan struct{}, 1)
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		<-ctx.Done()
		cancelled <- struct{}{}
		return ctx.Err()
	}
	sh := New(Options{App: app, SessionName: "run", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "long task")
	waitForUI(t, app, "turn running", func() bool { return sh.running })
	sim.InjectKey(tcell.KeyCtrlC, 0, 0)
	waitText(t, app, sim, "Press Esc or Ctrl+C again to stop")
	select {
	case <-cancelled:
		t.Fatal("single ctrl+c cancelled the run")
	case <-time.After(150 * time.Millisecond):
	}
	if !sh.Running() {
		t.Fatal("run should still be active after first ctrl+c")
	}
	sim.InjectKey(tcell.KeyCtrlC, 0, 0)
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("second ctrl+c did not cancel the run")
	}
	waitForUI(t, app, "turn cancelled after second ctrl+c", func() bool { return !sh.running })
}

// On the Room screen the home shell's turn is the Room host's wake, which the
// human does not see there: two Ctrl+C leave the TUI instead of spending the
// first pair on cancelling that hidden turn (owner request 2026-12-29).
func TestCtrlCQuitsFromTheRoomWhileTheHostRuns(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		<-ctx.Done()
		return ctx.Err()
	}
	sh := New(Options{App: app, SessionName: "room-quit", Backend: backend})
	sh.SetInterruptMeansQuit(func() bool { return true })
	errCh := make(chan error, 1)
	go func() { errCh <- sh.Run() }()
	select {
	case <-app.Ready():
	case err := <-errCh:
		t.Fatalf("app exited early: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("app not ready")
	}
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "a wake the Room does not show")
	waitForUI(t, app, "turn running", func() bool { return sh.running })

	sim.InjectKey(tcell.KeyCtrlC, 0, 0)
	waitText(t, app, sim, "Press Esc or Ctrl+C again to quit")
	select {
	case err := <-errCh:
		t.Fatalf("single ctrl+c exited the app: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	if !sh.Running() {
		t.Fatal("the first ctrl+c must neither cancel the run nor exit")
	}
	sim.InjectKey(tcell.KeyCtrlC, 0, 0)
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("app exit error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second ctrl+c did not exit the app from the Room")
	}
}
