package tui2

import (
	"strings"
	"testing"
)

// Swarm surfaces label a team by its human-readable name; the opaque team id
// is only the fallback when no name was ever learned.
func TestSwarmPanelsLabelTeamByName(t *testing.T) {
	sh := newBareTeammateShell()
	sh.applyAgentUpdate(AgentUpdate{ID: "tm-1", Name: "readme", Kind: "teammate", TeamID: "team-6e8f0d", TeamName: "docs-overhaul", Status: "idle"})
	// A later update for a sibling teammate carries no name (stream batcher
	// re-emit): the name learned for the team is reused for its label.
	sh.applyAgentUpdate(AgentUpdate{ID: "tm-2", Name: "guide", Kind: "teammate", TeamID: "team-6e8f0d", Status: "working"})

	if got := sh.teamLabel("team-6e8f0d"); got != "docs-overhaul" {
		t.Fatalf("teamLabel = %q, want the team name", got)
	}
	if got := sh.teamLabel("team-unknown"); got != "team-unknown" {
		t.Fatalf("teamLabel(unknown) = %q, want the id as fallback", got)
	}
	if summary := sh.swarmTeamSummaryMarkdown("team-6e8f0d"); !strings.HasPrefix(summary, "# Team docs-overhaul\n") {
		t.Fatalf("team summary should head with the team name, got %q", summary)
	}
	for _, id := range []string{"tm-1", "tm-2"} {
		st := sh.agents[id]
		if st == nil || agentTeamLabel(st) != "docs-overhaul" {
			t.Fatalf("%s team label = %+v, want the team name", id, st)
		}
		if got := agentItemDescription(st); !strings.Contains(got, "team docs-overhaul") {
			t.Fatalf("%s description = %q, want the team name in it", id, got)
		}
	}
}

// team_create/team_restore are hidden transcript tools, so their result JSON
// (a TeamSnapshot) is the only TUI-side source of the name before the first
// swarm event; other tools' results and nameless payloads are ignored.
func TestCaptureTeamNameFromTeamToolResults(t *testing.T) {
	sh := newBareTeammateShell()
	sh.captureTeamName("team_create", `{"ID":"team-1a2b3c","Name":"guide-checks","LeaderID":"leader","Teammates":null,"TaskCount":0,"CreatedAt":"0001-01-01T00:00:00Z"}`)
	sh.captureTeamName("team_restore", `{"ID":"team-9f8e7d","Name":"docs-overhaul"}`)
	sh.captureTeamName("team_create", `not json`)
	sh.captureTeamName("team_create", `{"ID":"team-noname","Name":"  "}`)
	sh.captureTeamName("read_file", `{"ID":"x","Name":"y"}`)

	for teamID, want := range map[string]string{
		"team-1a2b3c": "guide-checks",
		"team-9f8e7d": "docs-overhaul",
		"team-noname": "team-noname",
		"x":           "x",
	} {
		if got := sh.teamLabel(teamID); got != want {
			t.Fatalf("teamLabel(%s) = %q, want %q", teamID, got, want)
		}
	}
}
