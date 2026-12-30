package main

import (
	"testing"

	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/tui2"
)

// The team's human-readable name rides along with the id into the TUI update,
// both for live swarm events and for the startup restore snapshot, and into
// the WebUI agent snapshot.
func TestSwarmEventAgentUpdateCarriesTeamName(t *testing.T) {
	up, ok := swarmEventAgentUpdate(swarm.Event{Type: "teammate_spawned", TeamID: "team-6e8f0d", TeamName: "docs-overhaul", TeammateID: "tm-1", TeammateName: "readme"})
	if !ok || up.TeamID != "team-6e8f0d" || up.TeamName != "docs-overhaul" {
		t.Fatalf("spawned event -> %+v ok=%v, want the team name carried", up, ok)
	}
	restored := teammateRestoreUpdate("team-6e8f0d", "docs-overhaul", swarm.TeammateStatusInfo{ID: "tm-2", Name: "guide"})
	if restored.TeamID != "team-6e8f0d" || restored.TeamName != "docs-overhaul" {
		t.Fatalf("restore update -> %+v, want the team name carried", restored)
	}
	snap := tui2AgentSnapshotsToWebUI([]tui2.AgentState{{ID: "tm-2", Kind: "teammate", TeamID: "team-6e8f0d", TeamName: "docs-overhaul"}})
	if len(snap) != 1 || snap[0].TeamName != "docs-overhaul" {
		t.Fatalf("webui snapshot -> %+v, want the team name carried", snap)
	}
}
