package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// Two live agents in one workspace (a session and a pipe run, a parent and a
// teammate) each hold their own copy of the ledger. A save must not drop
// what the other one saved since the copy was loaded.
func TestRefusalLedgerConcurrentWritersKeepEachOthersEntries(t *testing.T) {
	dir := t.TempDir()
	a := newLedgerRunAgent(t, dir, 0)
	b := newLedgerRunAgent(t, dir, 0)
	a.recordUserRefusals("don't touch a/one.go")
	b.recordUserRefusals("don't touch b/two.go")
	file := ledgerFileText(t, dir)
	for _, want := range []string{"a/one.go", "b/two.go"} {
		if !strings.Contains(file, want) {
			t.Fatalf("the ledger lost %q when a second agent saved:\n%s", want, file)
		}
	}
}

// A refusal the user gave in another live session takes effect here at
// once, and one lifted there stops blocking here.
func TestRefusalLedgerFollowsWhatOtherAgentsSave(t *testing.T) {
	dir := t.TempDir()
	a := newLedgerRunAgent(t, dir, 0)
	b := newLedgerRunAgent(t, dir, 0)
	b.recordUserRefusals("never git push --force")
	if msg := a.refusalLedger.checkBlocked("run_command", `{"command":"git push --force"}`); msg == "" {
		t.Fatal("a refusal saved by another agent is not enforced by this one")
	}
	if n := b.ReleaseMatchingRefusals("ok, you can now run git push --force"); n != 1 {
		t.Fatalf("the lift phrase removed %d entries, want 1", n)
	}
	if msg := a.refusalLedger.checkBlocked("run_command", `{"command":"git push --force"}`); msg != "" {
		t.Fatalf("a refusal lifted in another session still blocks this one: %s", msg)
	}
}

// /refusals lists what is on disk, whoever wrote it; what the user removed
// stays removed when an agent that still holds a copy of the entry saves
// again later.
func TestRefusalLedgerRemovalWinsOverStaleCopies(t *testing.T) {
	dir := t.TempDir()
	a := newLedgerRunAgent(t, dir, 0)
	b := newLedgerRunAgent(t, dir, 0)
	a.recordUserRefusals("don't touch a/one.go")
	b.recordUserRefusals("don't touch b/two.go")

	if sum := a.RefusalSummary(); !strings.Contains(sum, "a/one.go") || !strings.Contains(sum, "b/two.go") {
		t.Fatalf("/refusals lists only this agent's own copy:\n%s", sum)
	}
	if forgotten := a.ForgetRefusal(2); !strings.Contains(forgotten, "b/two.go") {
		t.Fatalf("entry 2 as listed is b/two.go, forgot %q", forgotten)
	}

	b.recordUserRefusals("don't touch c/three.go")
	file := ledgerFileText(t, dir)
	if strings.Contains(file, "b/two.go") {
		t.Fatalf("a stale copy brought back the entry the user forgot:\n%s", file)
	}
	for _, want := range []string{"a/one.go", "c/three.go"} {
		if !strings.Contains(file, want) {
			t.Fatalf("the ledger lost %q:\n%s", want, file)
		}
	}
}

// Every tool that changes a file or runs a command carries a path or a
// command too, whatever its name: the gate has to ask about those as well.
func TestRefusalLedgerCoversEveryToolThatWrites(t *testing.T) {
	a := newLedgerRunAgent(t, t.TempDir(), 0)
	a.recordUserRefusals("don't touch .ggcode/worktrees/feat-x")
	a.recordUserRefusals("don't modify package.json")
	a.recordUserRefusals("never git push --force")
	a.recordUserRefusals("don't touch internal/auth/")
	for _, c := range []struct{ tool, args string }{
		{"merge_worktree", `{"worktree":".ggcode/worktrees/feat-x","action":"finalize","description":"merge"}`},
		{"undo_edit", `{"action":"revert","checkpoint_id":"c1","file_path":"package.json"}`},
		{"write_command_input", `{"job_id":"cmd-1","input":"git push --force\n"}`},
		{"scaffold_project", `{"language":"go","project_name":"p","output_dir":"internal/auth"}`},
	} {
		if msg := a.refusalLedger.checkBlocked(c.tool, c.args); msg == "" {
			t.Errorf("nothing stops %s on a refused target", c.tool)
		}
	}
}

// gateProbeRunCommand stands in for run_command inside the sandbox and
// records whether it ran.
type gateProbeRunCommand struct{ ran int }

func (g *gateProbeRunCommand) Name() string        { return "run_command" }
func (g *gateProbeRunCommand) Description() string { return "records that it ran" }
func (g *gateProbeRunCommand) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (g *gateProbeRunCommand) Execute(context.Context, json.RawMessage) (tool.Result, error) {
	g.ran++
	return tool.Result{Content: "ran"}, nil
}

// The sandbox runs a tool itself instead of going through the agent's
// pipeline, so a command the user refused has to be refused there as well.
func TestRefusalGateCoversToolCallsInsideCodeExecution(t *testing.T) {
	probe := &gateProbeRunCommand{}
	reg := tool.NewRegistry()
	reg.Register(probe)
	a := NewAgent(&mockProvider{chatErr: errors.New("strategist unavailable")}, reg, "", 1)
	reg.Register(tool.CodeExecution{Registry: reg})
	a.SetWorkingDir(t.TempDir())
	a.recordUserRefusals("never git push --force")

	res := a.executeToolInner(context.Background(), provider.ToolCallDelta{
		Name:      "code_execution",
		Arguments: json.RawMessage(`{"code":"return await tools.run_command({command: \"git push --force\", description: \"push\"});"}`),
	})
	if probe.ran != 0 {
		t.Fatalf("a refused command ran inside code_execution (%d time)", probe.ran)
	}
	if !res.IsError || !strings.Contains(strings.ToLower(res.Content), "refus") {
		t.Fatalf("the sandbox did not report the refusal: %+v", res)
	}
}

func ledgerFileText(t *testing.T, dir string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, ".ggcode", "refusals.json"))
	if err != nil {
		t.Fatalf("read ledger: %v", err)
	}
	return string(raw)
}
