package lanchat

import (
	"context"
	"testing"
	"time"
)

func newRosterHub(t *testing.T) *Hub {
	t.Helper()
	hub := NewHub("node-me", "tui", "http://node-me", "test-key", NewStore(t.TempDir()), WorkspaceMeta{})
	t.Cleanup(hub.Close)
	return hub
}

// TestSetFleetRosterRidesPresence: the process's agents are part of its
// presence; values are reduced like every self-reported field; nil clears.
func TestSetFleetRosterRidesPresence(t *testing.T) {
	hub := newRosterHub(t)
	if got := hub.SelfParticipant().Agents; len(got) != 0 {
		t.Fatalf("a hub without a fleet carries no roster: %+v", got)
	}
	hub.SetFleetRoster([]AgentInfo{
		{Name: "room", Role: "room", Status: "idle"},
		{Name: "home", Role: "main", Model: "glm-5.4", Workspace: "/ws"},
		{Name: "", Role: "x"},                  // dropped: no name
		{Name: "bad\nname", Role: "ignored\n"}, // reduced to one printable line
	})
	got := hub.SelfParticipant().Agents
	if len(got) != 3 {
		t.Fatalf("roster = %+v", got)
	}
	if got[0] != (AgentInfo{Name: "room", Role: "room", Status: "idle"}) {
		t.Fatalf("row 0 = %+v", got[0])
	}
	if got[1].Model != "glm-5.4" || got[1].Workspace != "/ws" {
		t.Fatalf("row 1 = %+v", got[1])
	}
	if got[2].Name != "bad name" || got[2].Role != "ignored" {
		t.Fatalf("a forged name must be reduced to one line: %+v", got[2])
	}
	hub.SetFleetRoster(nil)
	if got := hub.SelfParticipant().Agents; len(got) != 0 {
		t.Fatalf("nil must clear the roster: %+v", got)
	}
}

// TestHandlePresenceMergesRoster: a peer's announced roster is kept on its
// participant (reduced), and an empty roster replaces an earlier one.
func TestHandlePresenceMergesRoster(t *testing.T) {
	hub := newRosterHub(t)
	hub.HandlePresence(Participant{NodeID: "node-box", HumanNick: "box_dev", AgentNick: "box_dev_agent", Online: true,
		Agents: []AgentInfo{{Name: "builder", Role: "developer"}, {Name: "tester", Role: "tester"}}})
	var box *Participant
	for _, p := range hub.Participants() {
		if p.NodeID == "node-box" {
			cp := p
			box = &cp
		}
	}
	if box == nil || len(box.Agents) != 2 || box.Agents[0].Name != "builder" {
		t.Fatalf("the peer's roster must ride its participant: %+v", box)
	}
	// The peer's fleet closed: its next presence carries no agents.
	hub.HandlePresence(Participant{NodeID: "node-box", HumanNick: "box_dev", AgentNick: "box_dev_agent", Online: true})
	for _, p := range hub.Participants() {
		if p.NodeID == "node-box" && len(p.Agents) != 0 {
			t.Fatalf("an empty roster must replace the old one: %+v", p.Agents)
		}
	}
}

// TestSendToNamesTheRecipientAgent: SendTo sets the sender identity by
// asAgent and carries the named recipient agent as Message.ToAgent; the
// legacy direct sends carry none.
func TestSendToNamesTheRecipientAgent(t *testing.T) {
	hub := newRosterHub(t)
	if err := hub.SetNickRoleTeam("zoe", "developer", "ggcode"); err != nil {
		t.Fatal(err)
	}
	// An offline node: the transport refuses, but the Message is built
	// first (SendToMsg returns it with the error).
	msg, _ := hub.SendToMsg(context.Background(), DirectTarget{NodeID: "node-them", Role: RoleAgent, Agent: "builder\nx"}, "<room> hi", true)
	if msg.FromRole != RoleAgent || msg.FromNick != "zoe_developer_agent" {
		t.Fatalf("asAgent must send as the process agent: %+v", msg)
	}
	if msg.ToNodeID != "node-them" || msg.ToRole != RoleAgent || msg.ToAgent != "builder x" {
		t.Fatalf("the target and the named agent must ride the message: %+v", msg)
	}
	msg, _ = hub.SendToMsg(context.Background(), DirectTarget{NodeID: "node-them", Role: RoleHuman}, "hi", false)
	if msg.FromRole != RoleHuman || msg.FromNick != "zoe_developer" || msg.ToAgent != "" {
		t.Fatalf("a human send names no agent: %+v", msg)
	}
	msg, _ = hub.SendAsAgentMsg(context.Background(), "node-them", RoleAgent, "hi")
	if msg.ToAgent != "" {
		t.Fatalf("the legacy send must carry no ToAgent: %+v", msg)
	}
}

// TestSetOnSelfNick: the callback fires once with the bare nick when the
// seat's own identity changes, and not on a same-value re-set.
func TestSetOnSelfNick(t *testing.T) {
	hub := newRosterHub(t)
	got := make(chan string, 4)
	hub.SetOnSelfNick(func(nick string) { got <- nick })
	if err := hub.SetNickRoleTeam("nova", "developer", "ggcode"); err != nil {
		t.Fatal(err)
	}
	if err := hub.SetNickRoleTeam("nova", "developer", "ggcode"); err != nil {
		t.Fatal(err) // same values: no second callback
	}
	select {
	case n := <-got:
		if n != "nova" {
			t.Fatalf("callback nick = %q", n)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the callback did not fire")
	}
	select {
	case n := <-got:
		t.Fatalf("a same-value re-set must not fire the callback: %q", n)
	case <-time.After(300 * time.Millisecond):
	}
}
