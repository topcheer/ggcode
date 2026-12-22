package tui2

import (
	"context"
	"testing"
	"time"

	"github.com/topcheer/go-opentui/opentui"
)

// RequestQuit is the SIGHUP entry point (cmd/ggcode startTUI2SignalQuit). It
// must take the same path as Ctrl+Q and /quit (Shell.Quit): cancel the
// in-flight turn, stop the event loop so Run returns to the runtime's exit
// cleanup, and let WaitTurnDone observe the backend returning (tui2-retirement
// S2#109/S6#75).
func TestRequestQuitCancelsRunAndStopsLoop(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	cancelled := make(chan struct{}, 1)
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		<-ctx.Done()
		cancelled <- struct{}{}
		return ctx.Err()
	}
	sh := New(Options{App: app, SessionName: "sighup", Backend: backend})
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
	typeAndEnter(sim, "long task")
	waitForUI(t, app, "turn running", func() bool { return sh.running })

	// Off the UI thread, like the signal handler goroutine.
	go sh.RequestQuit()

	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("quit did not cancel the running turn")
	}
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Run returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after the quit request")
	}
	// Whether finishTurn still ran is ordering dependent: the backend
	// goroutine posts it right before returning and the app may or may not
	// process that post before Quit takes effect (observed ~1/3 under -race),
	// so Running() may be true or false here. The exit cleanup therefore waits
	// on WaitTurnDone, which must observe the cancelled turn returning in
	// either ordering.
	if !sh.WaitTurnDone(2 * time.Second) {
		t.Fatal("WaitTurnDone did not observe the cancelled turn returning")
	}
}

// A quit while idle must not touch the backend and the turn wait is a no-op.
func TestQuitWhileIdleSkipsBackendAndWaitIsImmediate(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		t.Fatal("backend must not run")
		return nil
	}
	sh := New(Options{App: app, SessionName: "quit-idle", Backend: backend})
	if !sh.WaitTurnDone(time.Second) {
		t.Fatal("no turn in flight must report done")
	}
	(*Shell)(nil).RequestQuit()
	if !(*Shell)(nil).WaitTurnDone(time.Second) {
		t.Fatal("nil shell must report done")
	}

	start := time.Now()
	errCh := make(chan error, 1)
	go func() { errCh <- sh.Run() }()
	select {
	case <-app.Ready():
	case err := <-errCh:
		t.Fatalf("app exited early: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("app not ready")
	}
	sh.Quit()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Run returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after Quit")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("idle quit took %s", elapsed)
	}
	if !sh.WaitTurnDone(time.Second) {
		t.Fatal("no turn was started, wait must be done")
	}
}
