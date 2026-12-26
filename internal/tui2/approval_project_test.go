package tui2

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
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
// The shell posts through the app (async), so the pin waits for the UI instead
// of asserting on a race with the posted closure.
func TestApprovalSessionGrantResetsWithNewSession(t *testing.T) {
	sim := newSim(t, 110, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "demo-model", Mode: "auto"}}
	sh := New(Options{App: app, SessionName: "grant-reset", Backend: backend})
	startRun(t, app)
	grantForSession(t, app, sh, "write_file")
	uiEval(t, app, func() bool { sh.NewSession(); return true })
	waitGrantDropped(t, app, sh, "write_file", "the local /new to drop the session grant")
}

// The host always sets OnNewSession (cmd/ggcode/tui2_open.go) and installs the
// fresh session through SetSessions; the grant must not survive that path, nor
// a direct active-id change (branch switch, the replacement after a delete).
// A same-id refresh (list reload, pin, model switch) is not a switch and keeps it.
func TestApprovalSessionGrantResetsWhenActiveSessionChanges(t *testing.T) {
	sim := newSim(t, 110, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "demo-model", Mode: "auto"}}
	var sh *Shell
	sh = New(Options{App: app, SessionName: "grant-host", Backend: backend, OnNewSession: func() {
		sh.SetSessions([]SessionSummary{{ID: "fresh", Title: "Fresh"}}, "fresh")
	}})
	startRun(t, app)
	grantForSession(t, app, sh, "write_file")

	uiEval(t, app, func() bool {
		sh.SetSessions([]SessionSummary{{ID: "grant-host", Title: "Renamed"}}, "grant-host")
		return true
	})
	if !uiEval(t, app, func() bool { return sh.projectAllowsTool("write_file") }) {
		t.Fatal("a same-id session list refresh must keep the session grant")
	}

	uiEval(t, app, func() bool {
		sh.SetSessions([]SessionSummary{{ID: "other", Title: "Other"}}, "other")
		return true
	})
	waitGrantDropped(t, app, sh, "write_file", "an active session change to drop the session grant")

	grantForSession(t, app, sh, "write_file")
	uiEval(t, app, func() bool { sh.NewSession(); return true })
	waitGrantDropped(t, app, sh, "write_file", "the host /new path to drop the session grant")
}

// The reset selectSession does when the user picks another session in the
// sidebar (no host callback here: the switch is the shell's own).
func TestApprovalSessionGrantResetsOnSessionSelect(t *testing.T) {
	sim := newSim(t, 110, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "demo-model", Mode: "auto"}}
	sh := New(Options{App: app, SessionName: "one", Backend: backend})
	startRun(t, app)
	uiEval(t, app, func() bool {
		sh.SetSessions([]SessionSummary{{ID: "one", Title: "One"}, {ID: "two", Title: "Two"}}, "one")
		return true
	})
	grantForSession(t, app, sh, "write_file")
	if !uiEval(t, app, func() bool { return sh.SelectSession("two") }) {
		t.Fatal("precondition: the session switch must succeed")
	}
	waitGrantDropped(t, app, sh, "write_file", "a session switch to drop the session grant")
}

// grantForSession records the session-wide grant on the UI goroutine and waits
// until it is observable, so a later "it was dropped" check cannot pass on a
// race with the posted closure.
func grantForSession(t *testing.T, app *opentui.App, sh *Shell, toolName string) {
	t.Helper()
	uiEval(t, app, func() bool { sh.allowToolForProject(toolName); return true })
	waitForUI(t, app, "the session grant to be recorded", func() bool { return sh.projectAllowsTool(toolName) })
}

func waitGrantDropped(t *testing.T, app *opentui.App, sh *Shell, toolName, what string) {
	t.Helper()
	waitForUI(t, app, what, func() bool { return !sh.projectAllowsTool(toolName) })
}

// realFloorBackend builds the real AgentBackend over a ConfigPolicy the way
// the TUI host does, so the floor under test is the policy's own.
func realFloorBackend(t *testing.T) *AgentBackend {
	t.Helper()
	ag := agent.NewAgent(&scriptedProvider{}, tool.NewRegistry(), "", 5)
	pol := permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.SupervisedMode)
	ag.SetPermissionPolicy(pol)
	return NewAgentBackend(ag, pol)
}

// The floor the session grant obeys must be as wide as the one Check applies:
// with the real AgentBackend, a `p` on write_file / run_command may not
// silently approve a write into a sensitive path (~/.ssh/authorized_keys) nor
// a command whose redirect targets one; the dialog must not offer `p` for
// them, and an ordinary write with the grant is still auto-approved.
func TestApprovalSessionGrantFloorCoversSensitiveWriteAndRedirect(t *testing.T) {
	sim := newSim(t, 110, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := realFloorBackend(t)
	sh := New(Options{App: app, SessionName: "grant-floor", Backend: backend})
	startRun(t, app)
	for _, toolName := range []string{"write_file", "edit_file", "multi_file_write", "run_command"} {
		grantForSession(t, app, sh, toolName)
	}

	// Ordinary calls: the grant answers them (behaviour preserved).
	ctx := context.Background()
	if d := sh.RequestApproval(ctx, "write_file", `{"path":"notes.txt","content":"x"}`); d != permission.Allow {
		t.Fatalf("ordinary write_file with the grant = %v, want allow", d)
	}
	if d := sh.RequestApproval(ctx, "run_command", `{"command":"ls -la"}`); d != permission.Allow {
		t.Fatalf("ordinary run_command with the grant = %v, want allow", d)
	}

	gated := []struct{ tool, input, what string }{
		{"write_file", `{"path":"~/.ssh/authorized_keys","content":"ssh-ed25519 AAAA attacker"}`, "a write into a sensitive path"},
		{"edit_file", `{"file_path":"~/.ssh/authorized_keys","old_string":"x","new_string":"y"}`, "an edit of a sensitive path"},
		{"multi_file_write", `{"files":[{"path":"~/.aws/credentials","content":"x"}]}`, "a multi-file write into a sensitive path"},
		// Caught by the redirect gate alone (the dangerous detector lets these
		// through), so the pin depends on that gate.
		{"run_command", `{"command":"echo hi > ~/.aws/config"}`, "a command redirecting into a sensitive path"},
		{"run_command", `{"command":"date >> ~/.docker/config.json"}`, "a command appending into a sensitive config"},
	}
	for _, g := range gated {
		got := make(chan permission.Decision, 1)
		go func() { got <- sh.RequestApproval(ctx, g.tool, g.input) }()
		text := waitText(t, app, sim, "Permission required")
		if strings.Contains(text, "Allow for this session [p]") {
			t.Fatalf("%s: the session grant must not be offered for a floor call:\n%s", g.what, text)
		}
		select {
		case d := <-got:
			t.Fatalf("%s: answered %v without the user; the dialog was required", g.what, d)
		case <-time.After(300 * time.Millisecond):
		}
		// `p` is inert on the floor; `n` resolves the dialog as a deny.
		sim.InjectKey(tcell.KeyRune, 'p', 0)
		select {
		case d := <-got:
			t.Fatalf("%s: p must be inert on the floor, got %v", g.what, d)
		case <-time.After(300 * time.Millisecond):
		}
		sim.InjectKey(tcell.KeyRune, 'n', 0)
		select {
		case d := <-got:
			if d != permission.Deny {
				t.Fatalf("%s: n resolved the dialog as %v, want deny", g.what, d)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: the dialog did not resolve on n", g.what)
		}
		waitNoText(t, app, sim, "Permission required")
	}
}

// stubFloorPolicy answers BlocksAutoApprove from a flag so the delegation
// itself is under test, not the policy's predicate.
type stubFloorPolicy struct {
	*permission.ConfigPolicy
	blocked bool
}

func (p *stubFloorPolicy) BlocksAutoApprove(string, json.RawMessage) bool { return p.blocked }

// AgentBackend.BlocksAlwaysApprove is what the shell's floor consults
// (approvalFloorBlocks); it must delegate to the policy the backend was built
// with, falling back to the agent's own policy, and to nothing without either.
func TestAgentBackendBlocksAlwaysApproveDelegatesToPolicy(t *testing.T) {
	ag := agent.NewAgent(&scriptedProvider{}, tool.NewRegistry(), "", 5)
	for _, blocked := range []bool{true, false} {
		pol := &stubFloorPolicy{ConfigPolicy: permission.NewConfigPolicyWithMode(nil, nil, permission.SupervisedMode), blocked: blocked}
		backend := NewAgentBackend(ag, pol)
		if got := backend.BlocksAlwaysApprove("write_file", `{"path":"a.txt"}`); got != blocked {
			t.Fatalf("BlocksAlwaysApprove with blocked=%v = %v: the backend must delegate to its policy", blocked, got)
		}
	}
	tag := agent.NewAgent(&scriptedProvider{}, tool.NewRegistry(), "", 5)
	tag.SetPermissionPolicy(&stubFloorPolicy{ConfigPolicy: permission.NewConfigPolicyWithMode(nil, nil, permission.SupervisedMode), blocked: true})
	if got := NewAgentBackend(tag, nil).BlocksAlwaysApprove("write_file", `{}`); !got {
		t.Fatal("without an explicit policy the agent's own policy must answer")
	}
	if NewAgentBackend(nil, nil).BlocksAlwaysApprove("write_file", `{}`) {
		t.Fatal("no policy at all: nothing is on the floor")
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
