package tui2

import (
	"context"
	"sync"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

func TestSlashRetryResendsLastPrompt(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	var mu sync.Mutex
	var prompts []string
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		mu.Lock()
		prompts = append(prompts, prompt)
		mu.Unlock()
		return nil
	}
	sh := New(Options{App: app, SessionName: "retry", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	// No prompt yet: /retry reports instead of erroring.
	typeAndEnter(sim, "/retry")
	waitText(t, app, sim, "Nothing to retry yet.")
	mu.Lock()
	if len(prompts) != 0 {
		t.Fatalf("retry with no prompt started turns: %v", prompts)
	}
	mu.Unlock()

	typeAndEnter(sim, "hello retry")
	waitForUI(t, app, "first prompt completed", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(prompts) == 1 && prompts[0] == "hello retry" && !sh.running
	})
	waitForUI(t, app, "composer focused before retry", func() bool {
		return app.Focused() == sh.composer.Node
	})

	typeAndEnter(sim, "/retry")
	waitForUI(t, app, "retry resends last prompt", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(prompts) == 2 && prompts[1] == "hello retry" && !sh.running
	})
	waitForUI(t, app, "retry shows a second user row", func() bool {
		users := 0
		for _, e := range sh.entries {
			if e.Kind == EntryUser && e.Text == "hello retry" {
				users++
			}
		}
		return users == 2
	})
}
