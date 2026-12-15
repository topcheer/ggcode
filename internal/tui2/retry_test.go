package tui2

import (
	"context"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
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

func TestSlashEditLoadsLastPromptForEditing(t *testing.T) {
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
	sh := New(Options{App: app, SessionName: "edit", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/edit")
	waitText(t, app, sim, "Nothing to edit yet.")

	typeAndEnter(sim, "original prompt")
	waitForUI(t, app, "first prompt done", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(prompts) == 1 && !sh.running
	})
	waitForUI(t, app, "composer focused before /edit", func() bool {
		return app.Focused() == sh.composer.Node
	})
	typeAndEnter(sim, "/edit")
	waitForUI(t, app, "/edit loads last prompt into composer", func() bool {
		return sh.composer.Value() == "original prompt" && app.Focused() == sh.composer.Node
	})
	waitText(t, app, sim, "Editing last prompt")
	sim.InjectKeyBytes([]byte(" revised"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "edited prompt sent", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(prompts) == 2 && prompts[1] == "original prompt revised" && !sh.running
	})
}

func TestSetMessagesResetsLastPromptForSessionSwitch(t *testing.T) {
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
	sh := New(Options{App: app, SessionName: "switch", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "old session prompt")
	waitForUI(t, app, "old prompt done", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(prompts) == 1 && !sh.running
	})
	waitForUI(t, app, "composer focused", func() bool { return app.Focused() == sh.composer.Node })

	// Switching to a session with messages seeds /retry from its newest user prompt.
	uiEval(t, app, func() bool {
		sh.SetMessages([]Message{
			{Role: "user", Text: "loaded session prompt"},
			{Role: "assistant", Text: "loaded reply"},
		})
		return true
	})
	waitForUI(t, app, "composer focused after load", func() bool { return app.Focused() == sh.composer.Node })
	typeAndEnter(sim, "/retry")
	waitForUI(t, app, "retry uses loaded session prompt", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(prompts) == 2 && prompts[1] == "loaded session prompt" && !sh.running
	})

	// A fresh empty session clears lastPrompt so /retry reports nothing to retry.
	waitForUI(t, app, "composer focused after retry", func() bool { return app.Focused() == sh.composer.Node })
	uiEval(t, app, func() bool { sh.SetMessages(nil); return true })
	waitForUI(t, app, "composer focused after clear", func() bool { return app.Focused() == sh.composer.Node })
	typeAndEnter(sim, "/retry")
	waitText(t, app, sim, "Nothing to retry yet.")
	mu.Lock()
	if len(prompts) != 2 {
		t.Fatalf("retry after reset started extra turns: %v", prompts)
	}
	mu.Unlock()
}
