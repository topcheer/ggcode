package tui2

import (
	"context"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

func TestTerminalTitleUsesWorkspaceAndModel(t *testing.T) {
	cases := []struct {
		workspace string
		model     string
		want      string
	}{
		{"/tmp/demo", "glm-5.4", "demo [glm-5.4]"},
		{"/tmp/demo", "  gpt-5.4  ", "demo [gpt-5.4]"},
		{"/tmp/demo", "", "demo"},
		{"", "glm-5.4", "ggcode [glm-5.4]"},
		{".", "glm-5.4", "ggcode [glm-5.4]"},
		{"", "", "ggcode"},
	}
	for _, tc := range cases {
		if got := TerminalTitle(tc.workspace, tc.model); got != tc.want {
			t.Fatalf("TerminalTitle(%q, %q) = %q, want %q", tc.workspace, tc.model, got, tc.want)
		}
	}
}

func TestShellUpdatesStaticTerminalTitle(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true, Title: "ggcode \u00b7 opentui"})
	backend := &fakeBackend{info: SessionInfo{Model: "glm-5.4", WorkingDir: "/tmp/demo", Mode: "supervised"}}
	sh := New(Options{App: app, SessionName: "title", Backend: backend})
	startRun(t, app)

	if got := uiEval(t, app, func() string { return sim.GetTitle() }); got != "demo [glm-5.4]" {
		t.Fatalf("initial terminal title = %q, want %q", got, "demo [glm-5.4]")
	}

	uiEval(t, app, func() bool {
		sh.running = true
		sh.updateInfo()
		return true
	})
	if got := uiEval(t, app, func() string { return sim.GetTitle() }); got != "> demo [glm-5.4]" {
		t.Fatalf("active terminal title = %q, want %q", got, "> demo [glm-5.4]")
	}

	uiEval(t, app, func() bool {
		backend.mu.Lock()
		backend.info.Model = "gpt-5.4"
		backend.mu.Unlock()
		sh.running = false
		sh.updateInfo()
		return true
	})
	if got := uiEval(t, app, func() string { return sim.GetTitle() }); got != "demo [gpt-5.4]" {
		t.Fatalf("updated terminal title = %q, want %q", got, "demo [gpt-5.4]")
	}
}

// The agent's working directory moves into a git worktree when enter_worktree
// runs; the terminal title and the sidebar's workspace label track the
// workspace the terminal is attached to, and the worktree shows up as the
// branch instead.
func TestTerminalTitleIgnoresAgentWorktreeSwitch(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "glm-5.4", WorkingDir: "/tmp/TailCoop", Mode: "bypass"}}
	sh := New(Options{App: app, SessionName: "tail", Backend: backend, ActiveWorkspace: "/tmp/TailCoop"})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	if got := uiEval(t, app, func() string { return sim.GetTitle() }); got != "TailCoop [glm-5.4]" {
		t.Fatalf("initial terminal title = %q, want %q", got, "TailCoop [glm-5.4]")
	}

	uiEval(t, app, func() bool {
		backend.mu.Lock()
		backend.info.WorkingDir = "/tmp/TailCoop/.ggcode/worktrees/split-tunnel-design"
		backend.mu.Unlock()
		sh.running = true
		sh.updateInfo()
		return true
	})
	if got := uiEval(t, app, func() string { return sim.GetTitle() }); got != "> TailCoop [glm-5.4]" {
		t.Fatalf("terminal title followed the agent into its worktree: %q", got)
	}
	if got := uiEval(t, app, func() string { return sh.workspaceText.Value }); got != displayWorkspacePath("/tmp/TailCoop") {
		t.Fatalf("sidebar workspace label = %q, want %q", got, displayWorkspacePath("/tmp/TailCoop"))
	}

	// Without an attached workspace the agent's directory is still the
	// fallback (the previous behaviour).
	uiEval(t, app, func() bool {
		sh.opts.ActiveWorkspace = ""
		sh.updateInfo()
		return true
	})
	if got := uiEval(t, app, func() string { return sim.GetTitle() }); got != "> split-tunnel-design [glm-5.4]" {
		t.Fatalf("fallback terminal title = %q, want the agent directory", got)
	}
}

func TestRunTurnMarksTerminalTitleActive(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	release := make(chan struct{})
	backend := &fakeBackend{info: SessionInfo{Model: "glm-5.4", WorkingDir: "/tmp/demo", Mode: "supervised"}}
	backend.runFn = func(ctx context.Context, _ string, _ TurnRequest) error {
		<-release
		return nil
	}
	_ = New(Options{App: app, SessionName: "title-run", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "hello")
	waitForUI(t, app, "active run terminal title", func() bool {
		return sim.GetTitle() == "> demo [glm-5.4]"
	})
	close(release)
	waitForUI(t, app, "idle terminal title after run", func() bool {
		return sim.GetTitle() == "demo [glm-5.4]"
	})
}
