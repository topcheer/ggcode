package agent

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// Production wiring of the crash-window replay guard (#6179 review, blocking
// item): the guard is constructed on first use (NewAgent and bare agents
// alike), executeTool consults it before running a call, and
// GGCODE_TOOL_DEDUP=0 really turns it off.

type fakeCommitTool struct{ runs int }

func (f *fakeCommitTool) Name() string                { return "git_commit" }
func (f *fakeCommitTool) Description() string         { return "fake commit" }
func (f *fakeCommitTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (f *fakeCommitTool) Execute(context.Context, json.RawMessage) (tool.Result, error) {
	f.runs++
	return tool.Result{Content: "committed"}, nil
}

func newCrashGuardWiringAgent(t *testing.T, sessionID string) (*Agent, *fakeCommitTool) {
	t.Helper()
	t.Setenv("GGCODE_TOOL_DEDUP", "")
	reg := tool.NewRegistry()
	fake := &fakeCommitTool{}
	if err := reg.Register(fake); err != nil {
		t.Fatalf("register fake tool: %v", err)
	}
	a := NewAgent(&mockProvider{}, reg, "sys", 1)
	if a == nil {
		t.Fatal("NewAgent returned nil")
	}
	a.sessionID = sessionID
	a.toolSearch.initAt(reg.ToDefinitions(), reg.Generation())
	return a, fake
}

func TestCrashReplayGuard_ConstructedOnFirstUse(t *testing.T) {
	t.Setenv("GGCODE_TOOL_DEDUP", "")
	a := &Agent{}
	g := a.crashReplayGuard()
	if g == nil {
		t.Fatal("guard must be constructed lazily, not left nil")
	}
	if a.crashReplayGuard() != g {
		t.Fatal("guard must be constructed once")
	}
	na, _ := newCrashGuardWiringAgent(t, "crash-lazy-newagent")
	if na.crashReplayGuard() == nil {
		t.Fatal("a NewAgent-built agent must have a guard")
	}
}

func TestCrashReplayGuard_ExecuteToolRefusesReplayAfterCrash(t *testing.T) {
	withCrashSidecarDir(t)
	sid := "crash-wiring"
	writeSidecar(t, sid, []crashMutatingCall{
		{Name: "git_commit", Args: `{"message":"x"}`, At: time.Now().Add(-2 * time.Minute)},
	})
	a, fake := newCrashGuardWiringAgent(t, sid)
	if n := SeedCrashDedup(a, sid); n != 1 {
		t.Fatalf("seeded = %d, want 1", n)
	}

	// The identical side-effecting call that already ran before the crash is
	// refused by executeTool itself - the tool never runs a second time.
	res := a.executeTool(context.Background(), provider.ToolCallDelta{
		ID: "call-1", Name: "git_commit", Arguments: json.RawMessage(`{"message":"x"}`),
	})
	if fake.runs != 0 {
		t.Fatalf("replayed call must not run the tool, runs = %d", fake.runs)
	}
	if res.IsError || !strings.Contains(res.Content, "[crash-window dedup]") {
		t.Fatalf("expected the crash-window advisory, got: %+v", res)
	}

	// A different call is not a replay and runs normally.
	res = a.executeTool(context.Background(), provider.ToolCallDelta{
		ID: "call-2", Name: "git_commit", Arguments: json.RawMessage(`{"message":"y"}`),
	})
	if fake.runs != 1 || res.Content != "committed" {
		t.Fatalf("a non-replayed call must run, runs = %d, res = %+v", fake.runs, res)
	}
}

func TestCrashReplayGuard_KillSwitch(t *testing.T) {
	withCrashSidecarDir(t)
	sid := "crash-killed"
	a, fake := newCrashGuardWiringAgent(t, sid)
	t.Setenv("GGCODE_TOOL_DEDUP", "0") // the helper enables the guard; switch it off before first use
	if a.crashReplayGuard() != nil {
		t.Fatal("GGCODE_TOOL_DEDUP=0 must disable the guard")
	}
	a.appendCrashSidecar("git_commit", `{"message":"x"}`)
	if _, err := os.Stat(crashSidecarPath(sid)); !os.IsNotExist(err) {
		t.Fatal("a disabled guard must not write a sidecar")
	}
	// Even with a sidecar left by an earlier run, nothing is seeded or refused.
	writeSidecar(t, sid, []crashMutatingCall{
		{Name: "git_commit", Args: `{"message":"x"}`, At: time.Now().Add(-time.Minute)},
	})
	if n := SeedCrashDedup(a, sid); n != 0 {
		t.Fatalf("a disabled guard must seed nothing, got %d", n)
	}
	res := a.executeTool(context.Background(), provider.ToolCallDelta{
		ID: "call-1", Name: "git_commit", Arguments: json.RawMessage(`{"message":"x"}`),
	})
	if fake.runs != 1 || res.Content != "committed" {
		t.Fatalf("a disabled guard must not refuse, runs = %d, res = %+v", fake.runs, res)
	}
}

// The shell predicate is the fail-closed read-only classifier: a poll that is
// positively read-only re-runs after a crash restore, anything unknown stays
// guarded (docker ps, make) and a workspace-rewriting command is refused.
func TestCrashReplayGuard_ShellPredicateIsFailClosed(t *testing.T) {
	for _, c := range []struct {
		cmd  string
		want bool
	}{
		{"cat build.log", false},
		{"git status", false},
		{"go test ./internal/agent/ -count=1", false},
		{"docker ps", true},
		{"make verify-ci", true},
		{"sed -i s/a/b/ x.go", true},
		{"git push", true},
	} {
		if got := isSideEffectTool("run_command", crashShellArgs(t, c.cmd)); got != c.want {
			t.Errorf("isSideEffectTool(%q) = %v, want %v", c.cmd, got, c.want)
		}
	}
	if isSideEffectTool("read_file", `{"path":"x"}`) {
		t.Fatal("read_file is not a side effect")
	}
	if !isSideEffectTool("mcp__srv__tool", `{}`) {
		t.Fatal("MCP calls are guarded (unknown side effects)")
	}
}

func crashShellArgs(t *testing.T, cmd string) string {
	t.Helper()
	b, err := json.Marshal(map[string]string{"command": cmd})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
