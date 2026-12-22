package tui2

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

// A cancelled run must not auto-start a queued (hidden) prompt: the prompt
// stays queued for the user's next submission, as in the legacy TUI
// (update_done.go: `!wasCanceled && !wasFailed`). PR-R2 made hidden prompts
// survive a cancel; without this gate they fired on their own right after.
func TestCancelledRunDoesNotAutoStartQueuedPrompt(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim})
	backend := &fakeBackend{}
	var runs atomic.Int32
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		runs.Add(1)
		<-ctx.Done()
		return ctx.Err()
	}
	sh := New(Options{App: app, SessionName: "cancel-queue", Backend: backend})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "go")
	waitForUI(t, app, "turn running", func() bool { return sh.running })
	uiEval(t, app, func() bool {
		hidden := sh.appendEntry(&Entry{Kind: EntryUser, Text: "", Queued: true}, true)
		sh.queued = append(sh.queued, queuedPrompt{text: "scheduled digest", entry: hidden, hidden: true, origin: "cron"})
		sh.CancelRun()
		return true
	})
	// Either the cancelled turn settles (correct) or the queued prompt fires
	// on its own (the regression); do not wait on the first alone, or the
	// regression shows up as a timeout instead of the assertion below.
	waitForUI(t, app, "turn settles or queued prompt fires", func() bool { return !sh.running || runs.Load() > 1 })
	if got := runs.Load(); got != 1 {
		t.Fatalf("the queued prompt must not auto-start after a cancel: backend ran %d time(s)", got)
	}
	if sh.running {
		t.Fatalf("a new turn must not be running after the cancel")
	}

	if n := sh.queuedCount(); n != 1 {
		t.Fatalf("the hidden prompt must stay queued after a cancel, count = %d", n)
	}
	cronStarts := uiEval(t, app, func() int {
		n := 0
		for _, e := range sh.entries {
			if strings.Contains(e.Text, "[cron] firing") {
				n++
			}
		}
		return n
	})
	if cronStarts != 0 {
		t.Fatalf("the queued prompt must not be announced as firing, saw %d cron start(s)", cronStarts)
	}
}
