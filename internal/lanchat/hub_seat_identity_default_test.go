package lanchat

import (
	"strings"
	"testing"
)

// A seat that never ran set_identity gets the default one when the roster is
// published - its name as the nick, its roster role, and the team of ITS OWN
// workspace - so every seat of a Room sends as nick_role and shows it in
// every roster (a Room of 24 seats used to show the two whose model happened
// to run set_identity, owner report 2026-12-31). The process identity's team
// is not what a seat joins (owner report 2027-01-01: every seat of a Room got
// "ggcode", the process workspace's team, whatever directory the seat ran
// in). The home agent and the Room host get none; an identity the seat set
// or restored is kept; the default is recomputed per publish, so it follows
// the row.
func TestSetFleetRosterGivesSeatsDefaultIdentities(t *testing.T) {
	hub := newRosterHub(t)
	hub.SetHomeAgentName("home")
	hub.SetNickRoleTeam("root", "developer", "process-team")
	hub.SetFleetRoster([]AgentInfo{
		{Name: "room", Role: "room", Workspace: "/Volumes/new/ggai/ggcode"},
		{Name: "home", Role: "main", Workspace: "/Volumes/new/ggai/ggcode"},
		{Name: "reviewer", Role: "main", Workspace: "/Volumes/new/ggai/ggcode"},
		{Name: "qa_bot", Role: "tester", Workspace: "/Volumes/new/ggai/Other Proj"},
		{Name: "ops", Role: "main"},
	})
	roster := hub.SelfParticipant().Agents
	if len(roster) != 5 {
		t.Fatalf("roster = %+v", roster)
	}
	if roster[0].Nick != "" || roster[1].Nick != "" {
		t.Fatalf("the Room host and the home agent carry no seat identity: %+v", roster[:2])
	}
	if roster[2].Nick != "reviewer_main_agent" || roster[2].Team != "ggcode" {
		t.Fatalf("reviewer default identity: %+v", roster[2])
	}
	// A name with "_" becomes "-" in the nick (the composite's separator);
	// the team is the seat's workspace, spaces replaced.
	if roster[3].Nick != "qa-bot_tester_agent" || roster[3].Team != "Other_Proj" {
		t.Fatalf("qa_bot default identity: %+v", roster[3])
	}
	// A row without a workspace falls back to the process workspace's team
	// ("" here: the hub's default team), never the process identity's team.
	if roster[4].Team == "process-team" || roster[4].Nick != "ops_main_agent" {
		t.Fatalf("ops default identity: %+v", roster[4])
	}
	id, ok := hub.SeatIdentityOf("qa_bot")
	if !ok || id != (SeatIdentity{Nick: "qa-bot", Role: "tester", Team: "Other_Proj"}) {
		t.Fatalf("SeatIdentityOf(qa_bot) = %+v %v", id, ok)
	}
	if _, ok := hub.SeatIdentityOf("home"); ok {
		t.Fatal("the home agent is the process identity, not a seat identity")
	}
	if _, ok := hub.SeatIdentityOf("room"); ok {
		t.Fatal("the Room host speaks for the process, not as a seat")
	}

	// The seat's own set_identity overrides the default and survives a
	// re-publish; the other seats' defaults are untouched.
	if _, err := hub.SetSeatIdentity("reviewer", "boss", "", ""); err != nil {
		t.Fatal(err)
	}
	hub.SetFleetRoster([]AgentInfo{
		{Name: "room", Role: "room"},
		{Name: "home", Role: "main"},
		{Name: "reviewer", Role: "main", Workspace: "/Volumes/new/ggai/ggcode"},
		{Name: "qa_bot", Role: "tester", Workspace: "/Volumes/new/ggai/Other Proj"},
		{Name: "late", Role: "main", Workspace: "/Volumes/new/ggai/late"},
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
			if a.Nick != "late_main_agent" || a.Team != "late" {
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

// The default is not stored: a roster row that changes workspace changes
// team with it, and the home agent - named after a first publish that did
// not know it yet - stops carrying a seat identity instead of keeping one.
func TestSetFleetRosterDefaultIdentityFollowsTheRow(t *testing.T) {
	hub := newRosterHub(t)
	hub.SetFleetRoster([]AgentInfo{{Name: "home", Role: "main", Workspace: "/w/a"}, {Name: "worker", Role: "main", Workspace: "/w/a"}})
	roster := hub.SelfParticipant().Agents
	if len(roster) != 2 || roster[1].Team != "a" {
		t.Fatalf("before: %+v", roster)
	}
	hub.SetHomeAgentName("home")
	hub.SetFleetRoster([]AgentInfo{{Name: "home", Role: "main", Workspace: "/w/a"}, {Name: "worker", Role: "main", Workspace: "/w/b"}})
	roster = hub.SelfParticipant().Agents
	if roster[0].Nick != "" || roster[0].Team != "" {
		t.Fatalf("the home agent must not keep a default seat identity: %+v", roster[0])
	}
	if roster[1].Team != "b" {
		t.Fatalf("the default team follows the seat's workspace: %+v", roster[1])
	}
}
