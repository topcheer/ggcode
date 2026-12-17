package tui2

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

func TestBusyPlaceholderAnimatesSpinner(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	started := make(chan struct{})
	release := make(chan struct{})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		close(started)
		<-release
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "busy", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "hello")
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("turn did not start")
	}
	waitForUI(t, app, "busy placeholder", func() bool {
		return sh.running && strings.Contains(sh.composer.Placeholder, "Follow-up")
	})
	first := sh.composer.Placeholder
	if !strings.ContainsAny(first[:min(3, len(first))], "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏") {
		t.Fatalf("busy placeholder has no spinner frame: %q", first)
	}
	waitForUI(t, app, "spinner advances", func() bool {
		return sh.composer.Placeholder != first
	})
	uiEval(t, app, func() bool {
		sh.SetLanguage("zh")
		return true
	})
	waitForUI(t, app, "zh busy placeholder", func() bool {
		return strings.Contains(sh.composer.Placeholder, "继续输入")
	})
	close(release)
	waitForUI(t, app, "idle placeholder restored", func() bool {
		return !sh.running && strings.Contains(sh.composer.Placeholder, "输入消息")
	})
}
