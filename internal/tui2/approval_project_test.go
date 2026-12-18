package tui2

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

func TestApprovalProjectAlwaysSkipsNextPrompt(t *testing.T) {
	sim := newSim(t, 110, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	decisions := make(chan permission.Decision, 2)
	backend := &fakeBackend{info: SessionInfo{Model: "demo-model", Mode: "auto"}}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		decisions <- req.OnApproval(ctx, "write_file", `{"path":"a.txt","content":"x"}`)
		decisions <- req.OnApproval(ctx, "write_file", `{"path":"b.txt","content":"y"}`)
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "project allow done"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "project-allow", Backend: backend})
	startRun(t, app)

	typeAndEnter(sim, "write files")
	text := waitText(t, app, sim, "Permission required")

	if !containsAll(text, "Always allow tool", "Always allow project") {
		t.Fatalf("approval buttons missing:\n%s", text)
	}
	sim.InjectKey(tcell.KeyRune, 'p', 0)
	for i := 0; i < 2; i++ {
		select {
		case got := <-decisions:
			if got != permission.Allow {
				t.Fatalf("decision %d = %v, want allow", i, got)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("approval decision %d not received", i)
		}
	}
	waitText(t, app, sim, "Always allowing write_file in this project")
	if got := backend.allowedTools(); len(got) != 0 {
		t.Fatalf("project allow should not call AllowToolAlways: %v", got)
	}
	waitForUI(t, app, "turn done", func() bool { return !sh.Running() })
}

func containsAll(s string, wants ...string) bool {
	for _, w := range wants {
		if !strings.Contains(s, w) {
			return false
		}
	}
	return true
}
