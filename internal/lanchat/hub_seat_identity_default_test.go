package lanchat

import (
	"strings"
	"testing"
)

// A seat that never ran set_identity gets the default one when the roster is
// published (name as nick, roster role, workspace team), so every seat of a
// Room sends as nick_role and shows it in every roster - a Room of 24 seats
// used to show the two whose model happened to run set_identity (owner
// report 2026-12-31). The home agent and the Room host get none; an identity
// the seat set itself is kept.
func TestSetFleetRosterGivesSeatsDefaultIdentities(t *testing.T) {
	hub := newRosterHub(t)
	hub.SetHomeAgentName("home")
	// The process identity is in "ggcode03": seats join THAT team by
	// default (owner report 2026-12-31: send_team to the Room's own team
	// reached the process identity only), else the workspace default.
	hub.SetNickRoleTeam("root", "developer", "ggcode03")
	hub.SetFleetRoster([]AgentInfo{
		{Name: "room", Role: "room"},
		{Name: "home", Role: "main"},
		{Name: "reviewer", Role: "main"},
		{Name: "qa_bot", Role: "tester"},
	})
	roster := hub.SelfParticipant().Agents
	if len(roster) != 4 {
		t.Fatalf("roster = %+v", roster)
	}
	if roster[0].Nick != "" || roster[1].Nick != "" {
		t.Fatalf("the Room host and the home agent carry no seat identity: %+v", roster[:2])
	}
	if roster[2].Nick != "reviewer_main_agent" || roster[2].Team != "ggcode03" {
		t.Fatalf("reviewer default identity: %+v", roster[2])
	}
	// A name with "_" becomes "-" in the nick (the composite's separator).
	if roster[3].Nick != "qa-bot_tester_agent" {
		t.Fatalf("qa_bot default identity: %+v", roster[3])
	}
	id, ok := hub.SeatIdentityOf("reviewer")
	if !ok || id != (SeatIdentity{Nick: "reviewer", Role: "main", Team: "ggcode03"}) {
		t.Fatalf("SeatIdentityOf(reviewer) = %+v %v", id, ok)
	}
	if _, ok := hub.SeatIdentityOf("home"); ok {
		t.Fatal("the home agent is the process identity, not a seat identity")
	}

	// The seat's own set_identity overrides the default and survives a
	// re-publish; the other seat's default is untouched.
	if _, err := hub.SetSeatIdentity("reviewer", "boss", "", ""); err != nil {
		t.Fatal(err)
	}
	hub.SetFleetRoster([]AgentInfo{
		{Name: "room", Role: "room"},
		{Name: "home", Role: "main"},
		{Name: "reviewer", Role: "main"},
		{Name: "qa_bot", Role: "tester"},
		{Name: "late", Role: "main"},
	})
	roster = hub.SelfParticipant().Agents
	if len(roster) != 5 {
		t.Fatalf("roster = %+v", roster)
	}
	for _, a := range roster {
		switch a.Name {
		case "reviewer":
			if a.Nick != "boss_main_agent" {
				t.Fatalf("the seat's own identity must survive a re-publish: %+v", a)
			}
		case "qa_bot":
			if a.Nick != "qa-bot_tester_agent" {
				t.Fatalf("the default must be stable across re-publishes: %+v", a)
			}
		case "late":
			if a.Nick != "late_main_agent" {
				t.Fatalf("a seat that joins later gets its default too: %+v", a)
			}
		}
	}
	// A seat that left the roster is forgotten; its bare name is not a nick.
	if _, ok := hub.SeatIdentityOf("gone"); ok {
		t.Fatal("unknown seat")
	}
	if !strings.HasPrefix(roster[4].Nick, "late") {
		t.Fatalf("row order: %+v", roster)
	}
}
