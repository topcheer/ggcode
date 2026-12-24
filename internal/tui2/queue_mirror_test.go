package tui2

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// D4 (S3#54 S4#48 S6#50): a hosted WebUI mirrors the prompt queue from the
// shell. These tests drive a real shell on the sim screen and record what the
// shell hands to the queue sink a host installs via SetQueueEventSink.

// queueMirrorRecorder collects the queue events the shell emits. The sink
// runs on the UI goroutine; the mutex guards the test goroutine's reads.
type queueMirrorRecorder struct {
	mu     sync.Mutex
	events []string
}

func (r *queueMirrorRecorder) sink(event, text string, count int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, fmt.Sprintf("%s|%s|%d", event, text, count))
}

func (r *queueMirrorRecorder) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...)
}

// newQueueMirrorShell starts a real shell with the recorder installed as the
// queue sink. runFn decides how each backend turn behaves.
func newQueueMirrorShell(t *testing.T, rec *queueMirrorRecorder, runFn func(ctx context.Context, prompt string) error) (*Shell, *opentui.App, tcell.SimulationScreen, func()) {
	t.Helper()
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{runFn: func(ctx context.Context, prompt string, _ TurnRequest) error {
		return runFn(ctx, prompt)
	}}
	sh := New(Options{App: app, SessionName: "queue-mirror", Backend: backend})
	sh.SetQueueEventSink(rec.sink)
	stop := startRun(t, app)
	return sh, app, sim, stop
}

func TestShellQueueMirrorAnnouncesAppendAndDequeue(t *testing.T) {
	rec := &queueMirrorRecorder{}
	release := make(chan struct{})
	var mu sync.Mutex
	var prompts []string
	sh, app, sim, stop := newQueueMirrorShell(t, rec, func(ctx context.Context, prompt string) error {
		mu.Lock()
		prompts = append(prompts, prompt)
		mu.Unlock()
		if prompt == "first" {
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	})
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "first")
	waitForUI(t, app, "first turn running", func() bool { return sh.running })
	typeAndEnter(sim, "second")
	waitForUI(t, app, "second queued", func() bool { return sh.queuedCount() == 1 })
	typeAndEnter(sim, "third")
	waitForUI(t, app, "third queued", func() bool { return sh.queuedCount() == 2 })

	// Each append is announced with the queued display text and the queue length.
	want := []string{"append|second|1", "append|third|2"}
	if got := rec.list(); !slices.Equal(got, want) {
		t.Fatalf("queue events after two appends = %q, want %q", got, want)
	}

	// The snapshot lists the visible prompts oldest first and is a private
	// copy: mutating it must not leak into the next snapshot.
	snap := sh.QueueSnapshot()
	if !slices.Equal(snap, []string{"second", "third"}) {
		t.Fatalf("QueueSnapshot = %q, want [second third]", snap)
	}
	snap[0] = "mutated"
	snap[1] = "mutated"
	if again := sh.QueueSnapshot(); !slices.Equal(again, []string{"second", "third"}) {
		t.Fatalf("QueueSnapshot after mutating the previous result = %q, want [second third]", again)
	}

	close(release)
	waitForUI(t, app, "queued prompts started in FIFO order", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(prompts) == 3 && prompts[1] == "second" && prompts[2] == "third" &&
			!sh.running && sh.queuedCount() == 0
	})
	want = append(want, "dequeue|second|1", "dequeue|third|0")
	if got := rec.list(); !slices.Equal(got, want) {
		t.Fatalf("queue events after the turn finished = %q, want %q", got, want)
	}
	if got := sh.QueueSnapshot(); len(got) != 0 {
		t.Fatalf("QueueSnapshot after the queue drained = %q, want empty", got)
	}
}

func TestShellQueueMirrorAnnouncesClearOnCancel(t *testing.T) {
	rec := &queueMirrorRecorder{}
	sh, app, sim, stop := newQueueMirrorShell(t, rec, func(ctx context.Context, prompt string) error {
		<-ctx.Done()
		return ctx.Err()
	})
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "first")
	waitForUI(t, app, "first turn running", func() bool { return sh.running })
	typeAndEnter(sim, "second")
	waitForUI(t, app, "second queued", func() bool { return sh.queuedCount() == 1 })

	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitText(t, app, sim, "Press Esc or Ctrl+C again to stop")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "cancel cleared the queue", func() bool { return !sh.running && sh.queuedCount() == 0 })

	// A cancel restores the typed follow-ups to the composer instead of
	// dequeuing them, so the browser sees a single clear.
	want := []string{"append|second|1", "clear||0"}
	if got := rec.list(); !slices.Equal(got, want) {
		t.Fatalf("queue events after cancel = %q, want %q", got, want)
	}
	if got := sh.QueueSnapshot(); len(got) != 0 {
		t.Fatalf("QueueSnapshot after cancel = %q, want empty", got)
	}
	if got := uiEval(t, app, func() string { return sh.composer.Value() }); got != "second" {
		t.Fatalf("cancelled prompt not restored to the composer: %q", got)
	}
}

func TestShellQueueMirrorKeepsHiddenCronPromptsOutOfSnapshot(t *testing.T) {
	rec := &queueMirrorRecorder{}
	release := make(chan struct{})
	sh, app, sim, stop := newQueueMirrorShell(t, rec, func(ctx context.Context, prompt string) error {
		if prompt == "first" {
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	})
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "first")
	waitForUI(t, app, "first turn running", func() bool { return sh.running })

	// A scheduler prompt queued behind a busy agent is announced (the count
	// moves) but its text never leaves the TUI.
	sh.SubmitCronJob("secret cron prompt", true, CronTurnInfo{JobID: "job-1"})
	waitForUI(t, app, "cron prompt queued hidden", func() bool { return sh.queuedCount() == 1 })
	if got := sh.QueueSnapshot(); len(got) != 0 {
		t.Fatalf("QueueSnapshot exposes a hidden cron prompt: %q", got)
	}
	if got := rec.list(); !slices.Equal(got, []string{"append||1"}) {
		t.Fatalf("queue events after hidden enqueue = %q, want [append||1]", got)
	}

	// A visible prompt queued behind it is still mirrored with its text.
	typeAndEnter(sim, "second")
	waitForUI(t, app, "second queued", func() bool { return sh.queuedCount() == 2 })
	if got := sh.QueueSnapshot(); !slices.Equal(got, []string{"second"}) {
		t.Fatalf("QueueSnapshot with a hidden prompt first = %q, want [second]", got)
	}
	want := []string{"append||1", "append|second|2"}
	if got := rec.list(); !slices.Equal(got, want) {
		t.Fatalf("queue events after visible append = %q, want %q", got, want)
	}

	// At the turn boundary the hidden prompt is dequeued first, again without
	// its text, then the visible one.
	close(release)
	waitForUI(t, app, "queue drained after the turn", func() bool { return !sh.running && sh.queuedCount() == 0 })
	want = append(want, "dequeue||1", "dequeue|second|0")
	if got := rec.list(); !slices.Equal(got, want) {
		t.Fatalf("queue events after the queue drained = %q, want %q", got, want)
	}
	for _, ev := range rec.list() {
		if strings.Contains(ev, "secret cron prompt") {
			t.Fatalf("hidden cron prompt text leaked to the queue sink: %q", ev)
		}
	}
}

// TestShellQueueSnapshotIsPrivatePerCall is the -race counterpart of the copy
// check above: several goroutines mutate the slices QueueSnapshot hands them
// while another enqueues and dequeues under queuedMu, exactly as the shell's
// own mutation sites do. A snapshot that aliased shell state (a cached slice
// rebuilt in place, or a slice shared with the queue) races here. Every
// goroutine runs a fixed number of iterations so the accesses overlap
// regardless of scheduling order.
func TestShellQueueSnapshotIsPrivatePerCall(t *testing.T) {
	app := opentui.New(opentui.Options{})
	sh := New(Options{App: app, SessionName: "queue-snapshot-race"})
	const readers = 4
	const rounds = 300
	start := make(chan struct{})
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < rounds; i++ {
			text := fmt.Sprintf("prompt-%d", i)
			sh.queuedMu.Lock()
			sh.queued = append(sh.queued, queuedPrompt{text: text, display: text})
			if i%3 == 2 {
				sh.queued = sh.queued[1:]
			}
			if i%5 == 4 {
				sh.queued = append(sh.queued, queuedPrompt{text: "hidden", display: "hidden", hidden: true})
			}
			sh.queuedMu.Unlock()
		}
	}()

	for g := 0; g < readers; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := 0; i < rounds*4; i++ {
				snap := sh.QueueSnapshot()
				for i := range snap {
					if snap[i] == "hidden" {
						t.Errorf("QueueSnapshot exposed a hidden prompt: %q", snap)
						return
					}
					snap[i] = "mutated"
				}
			}
		}()
	}
	close(start)
	wg.Wait()

	// With the writer stopped every snapshot must be pristine.
	final := sh.QueueSnapshot()
	for _, got := range final {
		if got == "mutated" || got == "hidden" || !strings.HasPrefix(got, "prompt-") {
			t.Fatalf("QueueSnapshot after concurrent mutation = %q, want untouched prompt-* texts", final)
		}
	}
	if len(final) == 0 {
		t.Fatal("QueueSnapshot is empty after enqueueing prompts")
	}
}

// D7 (D4 M2 pin gap, PR #6233 review rounds 1-2): emitQueueEvent copies the
// sink under queueEventMu and calls it after Unlock (shell.go), while
// SetQueueEventSink takes the same mutex. A host sink that re-enters the shell
// from inside the callback - SetQueueEventSink(nil) and QueueSnapshot() - must
// therefore never deadlock; with the call moved back under the Lock this
// hangs until the timeout.
func TestQueueEventSinkRunsOutsideQueueEventMu(t *testing.T) {
	rec := &queueMirrorRecorder{}
	sh, _, _, stop := newQueueMirrorShell(t, rec, func(context.Context, string) error { return nil })
	defer stop()

	var invoked bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		sh.SetQueueEventSink(func(event, text string, count int) {
			invoked = true
			// Re-enter the shell from inside the sink: the first takes
			// queueEventMu, the second queuedMu.
			sh.SetQueueEventSink(nil)
			_ = sh.QueueSnapshot()
		})
		sh.emitQueueEvent("append", "queued prompt")
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("sink invoked under queueEventMu: SetQueueEventSink / QueueSnapshot from inside the sink deadlocked")
	}
	if !invoked {
		t.Fatal("the sink was never invoked")
	}
	// The sink cleared itself; a later mutation emits nothing.
	sh.emitQueueEvent("dequeue", "")
	if got := rec.list(); len(got) != 0 {
		t.Fatalf("the mirror recorder must not have been reinstalled, got %v", got)
	}
}
