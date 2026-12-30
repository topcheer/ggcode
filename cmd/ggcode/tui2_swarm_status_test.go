package main

import (
	"errors"
	"testing"

	"github.com/topcheer/ggcode/internal/swarm"
)

// Teammates are persistent: an idle-with-result event parks the teammate at
// idle (never Done); only shutdown and errors are terminal.
func TestSwarmEventAgentUpdateKeepsTeammatesAlive(t *testing.T) {
	up, ok := swarmEventAgentUpdate(swarm.Event{Type: "teammate_idle", TeammateID: "tm-1", TeamID: "t-1", Result: "task ok"})
	if !ok || up.Status != "idle" || up.Done || up.Result != "task ok" || up.Kind != "teammate" || up.TeamID != "t-1" {
		t.Fatalf("idle with result -> %+v ok=%v, want a parked idle teammate", up, ok)
	}
	up, _ = swarmEventAgentUpdate(swarm.Event{Type: "teammate_idle", TeammateID: "tm-1", Result: "boom", Error: errors.New("task failed")})
	if up.Status != "idle" || up.Done || !up.IsError || up.Result != "boom" {
		t.Fatalf("idle after a failed task -> %+v", up)
	}
	up, _ = swarmEventAgentUpdate(swarm.Event{Type: "teammate_idle", TeammateID: "tm-1"})
	if up.Status != "idle" || up.Done || up.IsError || up.Result != "" {
		t.Fatalf("idle without a result -> %+v", up)
	}
	up, _ = swarmEventAgentUpdate(swarm.Event{Type: "teammate_working", TeammateID: "tm-1"})
	if up.Status != "working" || up.Done {
		t.Fatalf("working -> %+v", up)
	}
	up, _ = swarmEventAgentUpdate(swarm.Event{Type: "teammate_tool_call", TeammateID: "tm-1", CurrentTool: "read_file"})
	if up.Status != "working" || up.CurrentTool != "read_file" || up.Done {
		t.Fatalf("tool call -> %+v", up)
	}
	up, _ = swarmEventAgentUpdate(swarm.Event{Type: "teammate_error", TeammateID: "tm-1", Error: errors.New("dead")})
	if up.Status != "failed" || !up.Done || !up.IsError || up.Result != "dead" {
		t.Fatalf("error -> %+v, want a terminal failed update", up)
	}
	up, _ = swarmEventAgentUpdate(swarm.Event{Type: "teammate_shutdown", TeammateID: "tm-1"})
	if up.Status != "shutdown" || !up.Done {
		t.Fatalf("shutdown -> %+v, want a terminal shutdown update", up)
	}
	if _, ok := swarmEventAgentUpdate(swarm.Event{Type: "teammate_working"}); ok {
		t.Fatal("an event without identity must be dropped")
	}
}

// The startup snapshot keeps an idle teammate idle (last result kept) instead
// of restoring it as done.
func TestTeammateRestoreUpdateKeepsIdleTeammatesIdle(t *testing.T) {
	up := teammateRestoreUpdate("t-1", "docs-overhaul", swarm.TeammateStatusInfo{ID: "tm-2", Name: "coder", Status: swarm.TeammateIdle, LastResult: "done earlier"})
	if up.Status != "idle" || up.Done || up.Result != "done earlier" || up.TeamID != "t-1" || up.TeamName != "docs-overhaul" || up.Kind != "teammate" {
		t.Fatalf("restore -> %+v, want idle with the last result kept and the team name carried", up)
	}
	up = teammateRestoreUpdate("t-1", "docs-overhaul", swarm.TeammateStatusInfo{ID: "tm-3", Status: swarm.TeammateWorking, CurrentTask: "build"})
	if up.Status != "working" || up.CurrentTool != "build" || up.Done {
		t.Fatalf("restore working -> %+v", up)
	}
}
