package tui2

import (
	"context"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

// Queued follow-ups must be injected at the agent's LLM iteration boundary,
// not parked until the entire multi-step run finishes.
func TestShellQueuedPromptInjectedAtLLMTurnBoundary(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	release := make(chan struct{})
	injected := make(chan []provider.ContentBlock, 1)
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		if prompt == "first" {
			<-release
			if req.OnInterrupt != nil {
				injected <- req.OnInterrupt()
			}
		}
		return nil
	}
	sh := New(Options{App: app, SessionName: "queue-boundary", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "first")
	waitForUI(t, app, "first turn running", func() bool { return sh.running })
	typeAndEnter(sim, "second")
	waitForUI(t, app, "second queued", func() bool { return sh.queuedCount() == 1 })

	close(release)
	blocks := <-injected
	if len(blocks) != 1 || blocks[0].Type != "text" || blocks[0].Text != "second" {
		t.Fatalf("interrupt blocks = %+v, want one text block with second", blocks)
	}
	waitForUI(t, app, "queue drained without starting a second run", func() bool {
		return !sh.running && sh.queuedCount() == 0
	})
}
