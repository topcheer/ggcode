package tui2

import (
	"fmt"
	"strings"
	"testing"
)

// newBareTeammateShell is a shell without a running UI loop: the pins below
// drive applyAgentUpdate synchronously and inspect the state maps directly
// (a running app would race the UI goroutine's draws).
func newBareTeammateShell() *Shell {
	return &Shell{}
}

// A teammate is persistent: finishing a task parks it at idle (result kept,
// never done), the panels show idle with the task's duration, and the next
// task shows it working again.
func TestTeammateIdleWithResultStaysIdleAndWorksAgain(t *testing.T) {
	sh := newBareTeammateShell()
	sh.applyAgentUpdate(AgentUpdate{ID: "tm-1", Name: "coder", Kind: "teammate", TeamID: "t-1", Status: "working", CurrentTool: "run_command"})
	if sh.activeAgentCount() != 1 {
		t.Fatalf("active = %d, want the working teammate counted", sh.activeAgentCount())
	}
	sh.applyAgentUpdate(AgentUpdate{ID: "tm-1", Kind: "teammate", Status: "idle", Result: "task ok"})
	st := sh.agents["tm-1"]
	if st.Done || statusWord(st) != "idle" {
		t.Fatalf("after the task: done=%v status=%q, want a parked idle teammate", st.Done, statusWord(st))
	}
	if st.Result != "task ok" {
		t.Fatalf("result = %q, want the task result kept", st.Result)
	}
	if agentIsActive(st) || sh.activeAgentCount() != 0 {
		t.Fatal("an idle teammate must not count as active")
	}
	if st.Duration <= 0 {
		t.Fatal("the finished task's duration was not recorded")
	}
	// The sidebar section's rows are rebuilt from the state maps (no node
	// needed for rebuild itself).
	sh.agentSidebar = &agentSidebarState{hover: -1, sel: -1}
	sh.agentSidebar.rebuild(sh)
	var row *agentSidebarRow
	for i := range sh.agentSidebar.rows {
		if sh.agentSidebar.rows[i].agentID == "tm-1" {
			row = &sh.agentSidebar.rows[i]
		}
	}
	sh.agentSidebar = nil // node-less: no further refresh may touch it
	if row == nil || row.running || !strings.HasSuffix(row.right, "idle") {
		t.Fatalf("sidebar row = %+v, want a parked (not running) row ending in idle", row)
	}
	if line := agentOverviewLine(st); !strings.HasPrefix(line, "idle") || strings.Contains(line, "run_command") {
		t.Fatalf("overview line = %q, want idle and no stale tool", line)
	}
	sh.applyAgentUpdate(AgentUpdate{ID: "tm-1", Kind: "teammate", Status: "working", CurrentTool: "read_file"})
	st = sh.agents["tm-1"]
	if st.Done || statusWord(st) != "working" || st.CurrentTool != "read_file" || !agentIsActive(st) {
		t.Fatalf("next task: done=%v status=%q tool=%q, want working again", st.Done, statusWord(st), st.CurrentTool)
	}
	if st.Duration != 0 {
		t.Fatal("the new task must start with a fresh duration")
	}
}

// A failed task shows on the parked teammate only until its next task.
func TestTeammateTaskErrorClearsOnNextTask(t *testing.T) {
	sh := newBareTeammateShell()
	sh.applyAgentUpdate(AgentUpdate{ID: "tm-1", Name: "coder", Kind: "teammate", Status: "working"})
	sh.applyAgentUpdate(AgentUpdate{ID: "tm-1", Kind: "teammate", Status: "idle", Result: "boom", IsError: true})
	st := sh.agents["tm-1"]
	if !st.IsError || st.Done || statusWord(st) != "idle" {
		t.Fatalf("after a failed task: err=%v done=%v status=%q", st.IsError, st.Done, statusWord(st))
	}
	sh.applyAgentUpdate(AgentUpdate{ID: "tm-1", Kind: "teammate", Status: "working"})
	st = sh.agents["tm-1"]
	if st.IsError || statusWord(st) != "working" {
		t.Fatalf("next task: err=%v status=%q, want the error flag cleared", st.IsError, statusWord(st))
	}
}

// The old host mapping parked a teammate as done after a task; a live update
// revives it instead of leaving a frozen "done" row while it works. A
// one-shot subagent stays done.
func TestTeammateDoneIsRevivedByALiveUpdate(t *testing.T) {
	sh := newBareTeammateShell()
	sh.applyAgentUpdate(AgentUpdate{ID: "tm-1", Name: "coder", Kind: "teammate", Status: "done", Result: "old", IsError: true, Done: true})
	if statusWord(sh.agents["tm-1"]) != "failed" {
		t.Fatal("precondition: the legacy mapping parks the teammate as failed/done")
	}
	sh.applyAgentUpdate(AgentUpdate{ID: "tm-1", Kind: "teammate", Status: "working"})
	st := sh.agents["tm-1"]
	if st.Done || st.IsError || statusWord(st) != "working" || !agentIsActive(st) {
		t.Fatalf("revived: done=%v err=%v status=%q", st.Done, st.IsError, statusWord(st))
	}
	sh.applyAgentUpdate(AgentUpdate{ID: "sa-1", Kind: "subagent", Status: "done", Done: true})
	sh.applyAgentUpdate(AgentUpdate{ID: "sa-1", Kind: "subagent", Status: "working"})
	if !sh.agents["sa-1"].Done {
		t.Fatal("a finished subagent must stay done")
	}
}

// Finished subagents are pruned past the cap; teammates never are.
func TestPruneKeepsTeammates(t *testing.T) {
	sh := newBareTeammateShell()
	sh.applyAgentUpdate(AgentUpdate{ID: "tm-9", Name: "ops", Kind: "teammate", TeamID: "t-1", Status: "shutdown", Done: true})
	for i := 0; i < maxTrackedTerminalAgents+3; i++ {
		sh.applyAgentUpdate(AgentUpdate{ID: fmt.Sprintf("sa-%d", i), Kind: "subagent", Status: "done", Done: true})
	}
	if sh.agents["tm-9"] == nil {
		t.Fatal("a parked teammate was pruned like a finished subagent")
	}
	if n := sh.trackedAgentCount(); n != maxTrackedTerminalAgents+1 {
		t.Fatalf("tracked = %d, want %d subagents + the teammate", n, maxTrackedTerminalAgents+1)
	}
}

// The stream batcher's trailing text (<=500 ms old) arrives after
// teammate_shutdown as a live-looking update; a shutdown is terminal, so it
// must not revive the teammate (#6334 review) - team_delete / CancelAll shut
// every streaming teammate down at once and would leave N "working" ghosts.
func TestTeammateShutdownIsNotRevivedByLateStreamText(t *testing.T) {
	sh := newBareTeammateShell()
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("tm-%d", i)
		sh.applyAgentUpdate(AgentUpdate{ID: id, Name: "coder", Kind: "teammate", TeamID: "t-1", Status: "shutdown", Done: true})
		// One flush delivers text then reasoning for the same id: two late
		// events. The shutdown is sticky - neither may change anything.
		sh.applyAgentUpdate(AgentUpdate{ID: id, Kind: "teammate", Status: "working", Text: "late text", StreamKind: "text"})
		sh.applyAgentUpdate(AgentUpdate{ID: id, Kind: "teammate", Status: "working", Text: "late reasoning", StreamKind: "reasoning", IsError: true, CurrentTool: "run_command"})
		st := sh.agents[id]
		if !st.Done || agentIsActive(st) || st.Status != "shutdown" || st.IsError || st.Text != "" || st.Reasoning != "" || st.CurrentTool != "" {
			t.Fatalf("%s revived by late stream text: done=%v status=%q err=%v text=%q reasoning=%q tool=%q", id, st.Done, statusWord(st), st.IsError, st.Text, st.Reasoning, st.CurrentTool)
		}
	}
	if n := sh.activeAgentCount(); n != 0 {
		t.Fatalf("active = %d, want no ghost after a team-wide shutdown", n)
	}
}
