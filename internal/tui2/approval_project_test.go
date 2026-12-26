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

	if !containsAll(text, "Always allow [a]", "Allow for this session [p]") {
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
	waitText(t, app, sim, "Allowing write_file for this session")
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

// A session-wide grant (`p`) is keyed on the tool name only; the policy's
// dangerous floor must still get its dialog for a later call of the same tool
// (one `p` on `run_command ls` must not let `rm -rf /` run silently), and the
// dialog must not offer the grant for such a call.
func TestApprovalSessionGrantRespectsDangerousFloor(t *testing.T) {
	sim := newSim(t, 110, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	decisions := make(chan permission.Decision, 3)
	backend := &fakeBackend{info: SessionInfo{Model: "demo-model", Mode: "auto"}}
	backend.floor = func(toolName, input string) bool { return strings.Contains(input, "rm -rf") }
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		decisions <- req.OnApproval(ctx, "run_command", `{"command":"ls -la"}`)
		decisions <- req.OnApproval(ctx, "run_command", `{"command":"rm -rf /tmp/x"}`)
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "floor done"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "approval-floor", Backend: backend})
	startRun(t, app)

	typeAndEnter(sim, "run ls")
	text := waitText(t, app, sim, "Permission required")
	if !strings.Contains(text, "Allow for this session [p]") {
		t.Fatalf("an ordinary call must offer the session grant:\n%s", text)
	}
	sim.InjectKey(tcell.KeyRune, 'p', 0)
	waitDecision(t, decisions, permission.Allow, 1)
	waitText(t, app, sim, "Allowing run_command for this session")

	// The gated call must still ask (no silent Allow) and must not offer `p`.
	text = waitText(t, app, sim, "rm -rf /tmp/x")
	if strings.Contains(text, "Allow for this session [p]") {
		t.Fatalf("the session grant must not be offered for a dangerous-floor call:\n%s", text)
	}
	select {
	case d := <-decisions:
		t.Fatalf("the dangerous-floor call was answered without the user: %v", d)
	case <-time.After(400 * time.Millisecond):
	}
	sim.InjectKey(tcell.KeyRune, 'p', 0)
	select {
	case d := <-decisions:
		t.Fatalf("p must be inert for a dangerous-floor call, got %v", d)
	case <-time.After(400 * time.Millisecond):
	}
	sim.InjectKey(tcell.KeyRune, 'y', 0)
	waitDecision(t, decisions, permission.Allow, 2)
	waitForUI(t, app, "turn done", func() bool { return !sh.Running() })
	if got := backend.allowedTools(); len(got) != 0 {
		t.Fatalf("no always-allow rule may be recorded here: %v", got)
	}
}

// The grant is promised "until the session ends": a new session starts clean.
func TestApprovalSessionGrantResetsWithNewSession(t *testing.T) {
	sim := newSim(t, 110, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "demo-model", Mode: "auto"}}
	sh := New(Options{App: app, SessionName: "grant-reset", Backend: backend})
	startRun(t, app)
	sh.ui(func() {
		sh.allowToolForProject("write_file")
		sh.NewSession()
	})
	if sh.projectAllowsTool("write_file") {
		t.Fatal("a new session must not inherit the previous session's grants")
	}
}

func waitDecision(t *testing.T, decisions <-chan permission.Decision, want permission.Decision, n int) {
	t.Helper()
	select {
	case got := <-decisions:
		if got != want {
			t.Fatalf("decision %d = %v, want %v", n, got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("approval decision %d not received", n)
	}
}
