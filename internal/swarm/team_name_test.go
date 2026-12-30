package swarm

import "testing"

// Every event carries the team's human-readable name so UIs can label the
// team "docs-overhaul" instead of the opaque id; an unknown team leaves the
// name empty and the consumer falls back to the id.
func TestEmitCarriesTeamName(t *testing.T) {
	m := newBoardTestManager(t)
	var got []Event
	m.SetOnUpdate(func(ev Event) { got = append(got, ev) })

	snap := m.CreateTeam("docs-overhaul", "leader-1")
	if len(got) == 0 || got[0].Type != "team_created" || got[0].TeamID != snap.ID || got[0].TeamName != "docs-overhaul" {
		t.Fatalf("team_created event = %+v, want TeamName %q for %s", got, "docs-overhaul", snap.ID)
	}

	m.EmitBoardUpdated(snap.ID)
	if last := got[len(got)-1]; last.Type != "team_board_updated" || last.TeamName != "docs-overhaul" {
		t.Fatalf("board update event = %+v, want the team name filled in", last)
	}

	m.emit(Event{Type: "probe", TeamID: "team-does-not-exist"})
	if last := got[len(got)-1]; last.TeamName != "" {
		t.Fatalf("unknown team -> TeamName %q, want empty", last.TeamName)
	}
}
