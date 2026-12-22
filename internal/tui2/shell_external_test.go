package tui2

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

// TestRevCancelRunFromTunnelGoroutineRace mirrors the tunnel relay reader
// (tui2_open.go OnInterrupt) cancelling a running turn with a follow-up
// queued from a goroutine that is not the UI thread. CancelRun mutates
// cancelRequested, the entry state and the status widget, so it has to be
// marshalled through CancelRunExternal; under -race the direct call reported
// SetText vs layout.measure.
func TestRevCancelRunFromTunnelGoroutineRace(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "streaming " + prompt})
		<-ctx.Done()
		return ctx.Err()
	}
	sh := New(Options{App: app, SessionName: "race", Backend: backend})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "first")
	waitForUI(t, app, "first turn running", func() bool { return sh.running })
	typeAndEnter(sim, "second")
	waitForUI(t, app, "second queued", func() bool { return len(sh.queued) == 1 })
	waitText(t, app, sim, "1 queued")

	// Tunnel broker: OnCommand runs on the relay read goroutine.
	done := make(chan struct{})
	go func() {
		defer close(done)
		sh.CancelRunExternal()
	}()
	<-done
	waitForUI(t, app, "cancelled", func() bool { return !sh.running && len(sh.queued) == 0 })
}

// TestRevTranscriptMarkdownFromStreamGoroutineRace mirrors stream.Manager's
// frameLoop, which calls the /stream view function on its own goroutine at
// FPS rate while the UI thread appends streamed text (appendAssistantText).
// The view function renders through TranscriptMarkdownSync so the snapshot
// is produced on the UI thread; under -race the direct TranscriptMarkdown
// call reported a read of Entry.Text vs the UI-thread write.
func TestRevTranscriptMarkdownFromStreamGoroutineRace(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	stopStream := make(chan struct{})
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		for i := 0; ; i++ {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-stopStream:
				req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
				return nil
			default:
			}
			req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "chunk " + string(rune('a'+i%26)) + " "})
			time.Sleep(2 * time.Millisecond)
		}
	}
	sh := New(Options{App: app, SessionName: "stream", Backend: backend})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "stream me")
	waitForUI(t, app, "turn running", func() bool { return sh.running })

	var snapshot string // written by the frame-loop stand-in, read after <-done
	empty := 0
	done := make(chan struct{})
	go func() { // stream.Manager.frameLoop stand-in
		defer close(done)
		deadline := time.Now().Add(300 * time.Millisecond)
		for time.Now().Before(deadline) {
			md := sh.TranscriptMarkdownSync()
			if md == "" {
				empty++
			} else {
				snapshot = md
			}
			time.Sleep(time.Millisecond)
		}
	}()
	<-done
	close(stopStream)
	waitForUI(t, app, "turn finished", func() bool { return !sh.running })

	if !strings.Contains(snapshot, "stream me") {
		t.Fatalf("snapshot rendered off the UI thread never contained the prompt: %q", snapshot)
	}
	if empty > 0 {
		t.Logf("%d of the frame-loop snapshots timed out waiting for the UI thread", empty)
	}
}

// Once the shell's loop has exited (Run closes s.closed) s.ui drops the
// callback; the sync snapshot must then return "" immediately instead of
// sitting out the whole timeout on every frame during shutdown.
func TestRevTranscriptMarkdownSyncReturnsPromptlyWhenClosed(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "closed"})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")
	uiEval(t, app, func() string { close(sh.closed); return "" })

	start := time.Now()
	if got := sh.TranscriptMarkdownSync(); got != "" {
		t.Fatalf("snapshot after close = %q, want empty", got)
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("snapshot after close took %v, want an immediate return", took)
	}
}

// Post is the notification timer's way onto the loop: the callback runs on the
// UI thread, is dropped once the shell is closed (nothing rings after a quit)
// and a nil shell is a no-op.
func TestPostRunsOnLoopAndDropsAfterClose(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "post"})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	ran := make(chan struct{}, 1)
	sh.Post(func() { ran <- struct{}{} })
	select {
	case <-ran:
	case <-time.After(2 * time.Second):
		t.Fatal("Post callback did not run on the loop")
	}

	uiEval(t, app, func() string { close(sh.closed); return "" })
	sh.Post(func() { t.Error("Post ran after the shell closed") })
	// Give the loop a chance to (not) run it.
	uiEval(t, app, func() string { return "" })

	var nilShell *Shell
	nilShell.Post(func() { t.Error("Post on a nil shell ran") })
	nilShell.Post(nil)
}
