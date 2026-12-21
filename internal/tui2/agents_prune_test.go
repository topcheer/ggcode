package tui2

import (
	"fmt"
	"testing"
)

// Workstream 5a: the UI agent map is capped for finished agents so a long
// session cannot grow it without bound. Running agents are never pruned and
// manager records (wait_agent/list_agents) are not touched.

func TestAgentOrderPrunesOldTerminalAgents(t *testing.T) {
	sh := &Shell{}
	total := maxTrackedTerminalAgents + 10
	for i := 0; i < total; i++ {
		sh.applyAgentUpdate(AgentUpdate{
			ID: fmt.Sprintf("sa-done-%d", i), Name: "worker", Status: "done", Done: true, Result: "r",
		})
	}
	if got := len(sh.agentOrder); got != maxTrackedTerminalAgents {
		t.Fatalf("tracked agents = %d, want cap %d", got, maxTrackedTerminalAgents)
	}
	if _, ok := sh.agents["sa-done-0"]; ok {
		t.Fatal("oldest terminal agent must be pruned first")
	}
	if _, ok := sh.agentEntries["sa-done-0"]; ok {
		t.Fatal("pruned agent's entry must not stay in the UI map")
	}
	newest := fmt.Sprintf("sa-done-%d", total-1)
	if _, ok := sh.agents[newest]; !ok {
		t.Fatalf("newest terminal agent %s must survive the prune", newest)
	}
}

func TestAgentOrderNeverPrunesRunningAgents(t *testing.T) {
	sh := &Shell{}
	sh.applyAgentUpdate(AgentUpdate{ID: "sa-active", Name: "active", Status: "working"})
	for i := 0; i < maxTrackedTerminalAgents+5; i++ {
		sh.applyAgentUpdate(AgentUpdate{
			ID: fmt.Sprintf("sa-done-%d", i), Name: "worker", Status: "done", Done: true,
		})
	}
	if _, ok := sh.agents["sa-active"]; !ok {
		t.Fatal("a running agent must never be pruned")
	}
	if got := len(sh.agentOrder); got != maxTrackedTerminalAgents+1 {
		t.Fatalf("tracked agents = %d, want %d", got, maxTrackedTerminalAgents+1)
	}
}

func TestResetAgentsClearsTrackedAgents(t *testing.T) {
	sh := &Shell{}
	sh.applyAgentUpdate(AgentUpdate{ID: "sa-1", Name: "one", Status: "working"})
	sh.applyAgentUpdate(AgentUpdate{ID: "tm-1", Name: "team", Kind: "teammate", Status: "done", Done: true})
	sh.resetAgents()
	if len(sh.agentOrder) != 0 || len(sh.agents) != 0 || len(sh.agentEntries) != 0 {
		t.Fatalf("reset must clear agent state, order=%d agents=%d entries=%d",
			len(sh.agentOrder), len(sh.agents), len(sh.agentEntries))
	}
}
