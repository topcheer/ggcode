package lanchat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// Seat identities: a seat of the process sets nick/role/team with the
// standalone meaning, the hub announces it (presence + a nick change), its
// messages carry the nick_role agent nick, and peers resolve that nick back
// to the seat.

// identityPeer is a receiver hub on a test server the sender announces to.
func identityPeer(t *testing.T, sender *Hub) (*Hub, chan NickChange) {
	t.Helper()
	// The advertised endpoint is a placeholder; the peer is reached through
	// the test server below (plain http on loopback).
	receiver := NewHub("node-peer", "tui", "http://node-peer", "test-key", NewStore(t.TempDir()), WorkspaceMeta{})
	t.Cleanup(receiver.Close)
	changes := make(chan NickChange, 16)
	receiver.SetCallbacks(nil, nil, nil, nil, nil, func(nodeID, oldNick, newNick string) {
		select {
		case changes <- NickChange{NodeID: nodeID, HumanNick: oldNick, AgentNick: newNick}:
		default:
		}
	})
	mux := http.NewServeMux()
	MountHandlers(mux, receiver, 0)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	sender.SetHTTPTimeout(2 * time.Second)
	orig := PeerRetryDelayFn
	PeerRetryDelayFn = func(int) time.Duration { return 0 }
	t.Cleanup(func() { PeerRetryDelayFn = orig })
	sender.HandlePresence(Participant{NodeID: "node-peer", HumanNick: "peer_dev", AgentNick: "peer_dev_agent", Endpoint: srv.URL, Online: true})
	return receiver, changes
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func participantOf(h *Hub, nodeID string) *Participant {
	for _, p := range h.Participants() {
		if p.NodeID == nodeID {
			cp := p
			return &cp
		}
	}
	return nil
}

// TestSetSeatIdentityPublishesAndAnnounces: the roster entry carries the
// identity, every online peer gets the presence with it and a nick change
// for the seat (rendered like a standalone rename), and a same-value re-set
// announces nothing.
func TestSetSeatIdentityPublishesAndAnnounces(t *testing.T) {
	hub := NewHub("node-me", "tui", "http://node-me", "test-key", NewStore(t.TempDir()), WorkspaceMeta{})
	t.Cleanup(hub.Close)
	hub.SetFleetRoster([]AgentInfo{{Name: "alice_seat", Role: "main"}, {Name: "bob_seat", Role: "worker"}})
	receiver, changes := identityPeer(t, hub)

	id, err := hub.SetSeatIdentity("alice_seat", "alice", "developer", "infra")
	if err != nil {
		t.Fatal(err)
	}
	if id.Nick != "alice" || id.Role != "developer" || id.Team != "infra" || id.LANNick() != "alice_developer_agent" {
		t.Fatalf("identity = %+v", id)
	}
	agents := hub.LocalRosterAgents()
	if agents[0].Nick != "alice_developer_agent" || agents[0].Team != "infra" || agents[0].Name != "alice_seat" {
		t.Fatalf("the roster entry must carry the identity, got %+v", agents[0])
	}
	// A seat that set nothing carries the default the roster publish gave
	// it (its name as nick, its roster role, the workspace team).
	if agents[1].Nick != "bob-seat_worker_agent" || agents[1].Team != DefaultTeamFor("") {
		t.Fatalf("a seat that set nothing carries its default identity: %+v", agents[1])
	}
	// The peer's roster for this node shows the identity.
	waitFor(t, "the peer's roster to carry the identity", func() bool {
		p := participantOf(receiver, "node-me")
		return p != nil && len(p.Agents) == 2 && p.Agents[0].Nick == "alice_developer_agent" && p.Agents[0].Team == "infra"
	})
	// The peer renders the rename: a nick change naming the seat.
	select {
	case ch := <-changes:
		if ch.NodeID != "node-me" || ch.AgentNick != "alice_developer_agent" {
			t.Fatalf("nick change = %+v", ch)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the peer never rendered the seat's rename")
	}

	// A same-value re-set announces nothing.
	if _, err := hub.SetSeatIdentity("alice_seat", "alice", "developer", "infra"); err != nil {
		t.Fatal(err)
	}
	select {
	case ch := <-changes:
		t.Fatalf("a same-value re-set must not announce again, got %+v", ch)
	case <-time.After(300 * time.Millisecond):
	}
	// A host roster re-publish keeps the identity, and a changed field
	// announces again.
	hub.SetFleetRoster([]AgentInfo{{Name: "alice_seat", Role: "main", Status: "busy"}, {Name: "bob_seat", Role: "worker"}})
	if agents := hub.LocalRosterAgents(); agents[0].Nick != "alice_developer_agent" || agents[0].Status != "busy" {
		t.Fatalf("a roster re-publish must keep the seat identity: %+v", agents[0])
	}
	if _, err := hub.SetSeatIdentity("alice_seat", "", "", "platform"); err != nil {
		t.Fatal(err)
	}
	// A team-only edit changes no nick; the peer still learns it (the roster
	// entry's team) through the announcement.
	waitFor(t, "the peer's roster to carry the new team", func() bool {
		p := participantOf(receiver, "node-me")
		return p != nil && len(p.Agents) == 2 && p.Agents[0].Team == "platform" && p.Agents[0].Nick == "alice_developer_agent"
	})
	if id, _ := hub.SeatIdentityOf("alice_seat"); id.Team != "platform" || id.Nick != "alice" || id.Role != "developer" {
		t.Fatalf("empty fields must keep their values: %+v", id)
	}
}

// TestSetSeatIdentityRejectsUnknownSeatAndUnderscores: the seat must be an
// agent of this process, and the nick and role (the composite's parts) may
// not carry "_".
func TestSetSeatIdentityRejectsUnknownSeatAndUnderscores(t *testing.T) {
	hub := NewHub("node-me", "tui", "http://node-me", "test-key", NewStore(t.TempDir()), WorkspaceMeta{})
	t.Cleanup(hub.Close)
	hub.SetFleetRoster([]AgentInfo{{Name: "alice_seat", Role: "main"}, {Name: "bare_seat", Role: ""}})
	if _, err := hub.SetSeatIdentity("nobody", "n", "developer", ""); err == nil {
		t.Fatal("an unknown seat must be refused")
	}
	if _, err := hub.SetSeatIdentity("alice_seat", "al_ice", "developer", ""); err == nil {
		t.Fatal("a nick with '_' must be refused")
	}
	if _, err := hub.SetSeatIdentity("alice_seat", "alice", "back_end", ""); err == nil {
		t.Fatal("a role with '_' must be refused")
	}
	// Empty parts keep the current identity - the default the roster publish
	// gave the seat (its name, its roster role, the workspace team).
	id, err := hub.SetSeatIdentity("alice_seat", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if id.Nick != "alice-seat" || id.Role != "main" || id.Team != DefaultTeamFor("") {
		t.Fatalf("defaults = %+v", id)
	}
	if id, err := hub.SetSeatIdentity("bare_seat", "", "", ""); err != nil || id.Role != DefaultRole {
		t.Fatalf("a seat with no roster role gets the default role: %+v %v", id, err)
	}
	// A seat that left the roster loses its identity.
	hub.SetFleetRoster([]AgentInfo{{Name: "bob_seat", Role: "main"}})
	if _, ok := hub.SeatIdentityOf("alice_seat"); ok {
		t.Fatal("a seat that left the roster must not keep an identity")
	}
	// The team is not part of the composite, so it may carry "_" (a
	// workspace-derived team does: "Other_Proj").
	if id, err := hub.SetSeatIdentity("bob_seat", "bob", "developer", "in_fra"); err != nil || id.Team != "in_fra" {
		t.Fatalf("a team with '_' is a team like any other: %+v %v", id, err)
	}
}

// TestSeatIdentitySendCarriesCompositeNick: a seat that set an identity
// sends under nick_role (the standalone agent nick shape), the loopback DM
// is signed and verified, and the nick resolves back to the seat - here
// and on the peer that received the roster.
func TestSeatIdentitySendCarriesCompositeNick(t *testing.T) {
	hub := NewHub("node-me", "tui", "http://node-me", "test-key", NewStore(t.TempDir()), WorkspaceMeta{})
	t.Cleanup(hub.Close)
	hub.SetFleetRoster([]AgentInfo{{Name: "alice_seat", Role: "main"}, {Name: "bob_seat", Role: "main"}})
	receiver, _ := identityPeer(t, hub)
	if _, err := hub.SetSeatIdentity("alice_seat", "alice", "developer", "infra"); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var got []Message
	hub.SetOnAutoApprove(func(m Message) { mu.Lock(); got = append(got, m); mu.Unlock() })
	var sent []string
	hub.SetOnAgentSent(func(identity, node string) { sent = append(sent, identity+"@"+node) })

	msg, err := hub.SendAsAgentIdentityMsg(context.Background(), "alice_seat", DirectTarget{NodeID: "node-me", Role: RoleAgent, Agent: "bob_seat"}, "team ping")
	if err != nil {
		t.Fatal(err)
	}
	if msg.FromNick != "alice_developer_agent" || msg.ToAgent != "bob_seat" || msg.Sig == "" {
		t.Fatalf("the loopback DM must carry the seat's nick_role agent nick, signed: %+v", msg)
	}
	if len(sent) != 1 || sent[0] != "alice_seat@node-me" {
		t.Fatalf("onAgentSent names the seat: %v", sent)
	}
	waitFor(t, "the loopback DM", func() bool { mu.Lock(); defer mu.Unlock(); return len(got) == 1 })
	mu.Lock()
	m := got[0]
	mu.Unlock()
	if m.FromNick != "alice_developer_agent" || !m.Verified || m.ToAgent != "bob_seat" {
		t.Fatalf("the target seat must get the verified DM under the composite nick: %+v", m)
	}
	if name := hub.LocalSeatNameByNick("alice_developer_agent"); name != "alice_seat" {
		t.Fatalf("LocalSeatNameByNick = %q", name)
	}
	if a, ok := hub.LocalRosterAgent("alice_developer_agent"); !ok || a.Name != "alice_seat" {
		t.Fatalf("the LAN nick must resolve to the local seat: %+v %v", a, ok)
	}
	// The peer resolves the nick to the seat's name (a reply's ToAgent).
	waitFor(t, "the peer's roster", func() bool {
		p := participantOf(receiver, "node-me")
		return p != nil && len(p.Agents) > 0 && p.Agents[0].Nick == "alice_developer_agent"
	})
	if name := receiver.RosterAgentName("node-me", "alice_developer_agent"); name != "alice_seat" {
		t.Fatalf("RosterAgentName by nick = %q", name)
	}
	look := receiver.LookupRosterAgent("alice_developer_agent")
	if look.NodeID != "node-me" || look.Agent != "alice_seat" || look.Holders != 1 {
		t.Fatalf("LookupRosterAgent by nick = %+v", look)
	}
	// A seat whose model never ran set_identity sends under the default
	// identity the roster publish gave it (its name, "_" -> "-").
	msg, err = hub.SendAsAgentIdentityMsg(context.Background(), "bob_seat", DirectTarget{NodeID: "node-me", Role: RoleAgent, Agent: "alice_seat"}, "plain")
	if err != nil || msg.FromNick != "bob-seat_main_agent" {
		t.Fatalf("a seat without a set identity sends under its default one: %+v %v", msg, err)
	}
	if name := hub.LocalSeatNameByNick("bob-seat_main_agent"); name != "bob_seat" {
		t.Fatalf("the default nick resolves to the seat: %q", name)
	}
}

// TestHandleNickChangeForSeatUpdatesRoster: a peer's seat rename updates that
// roster entry (nick and team) and renders like any rename; the process
// identity's change keeps its own path.
func TestHandleNickChangeForSeatUpdatesRoster(t *testing.T) {
	hub := NewHub("node-me", "tui", "http://node-me", "test-key", NewStore(t.TempDir()), WorkspaceMeta{})
	t.Cleanup(hub.Close)
	hub.HandlePresence(Participant{NodeID: "node-peer", HumanNick: "peer_dev", AgentNick: "peer_dev_agent", Endpoint: "http://node-peer", Online: true,
		Agents: []AgentInfo{{Name: "alice_seat", Role: "main"}}})
	type change struct{ node, old, new string }
	changes := make(chan change, 4)
	hub.SetCallbacks(nil, nil, nil, nil, nil, func(nodeID, oldNick, newNick string) {
		changes <- change{nodeID, oldNick, newNick}
	})
	hub.HandleNickChange(NickChange{NodeID: "node-peer", Agent: "alice_seat", HumanNick: "alice_developer", AgentNick: "alice_developer_agent", Role: "developer", Team: "infra"})
	p := participantOf(hub, "node-peer")
	if p == nil || len(p.Agents) != 1 || p.Agents[0].Nick != "alice_developer_agent" || p.Agents[0].Team != "infra" || p.Agents[0].Name != "alice_seat" {
		t.Fatalf("the seat's roster entry must carry the new identity: %+v", p)
	}
	if p.Team != "" || p.AgentNick != "peer_dev_agent" {
		t.Fatalf("a seat's rename must not touch the process identity: %+v", p)
	}
	select {
	case ch := <-changes:
		if ch.node != "node-peer" || ch.old != "" || ch.new != "alice_developer_agent" {
			t.Fatalf("rename rendered = %+v", ch)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the seat's rename must render")
	}
	// The process identity's change still goes the old way.
	hub.HandleNickChange(NickChange{NodeID: "node-peer", HumanNick: "peer_lead", AgentNick: "peer_lead_agent", Role: "lead", Team: "infra"})
	if p := participantOf(hub, "node-peer"); p.AgentNick != "peer_lead_agent" || p.Team != "infra" || p.Agents[0].Nick != "alice_developer_agent" {
		t.Fatalf("process rename = %+v", p)
	}
	if strings.Contains(strings.ToLower(participantOf(hub, "node-peer").HumanNick), "alice") {
		t.Fatal("a seat rename must not leak into the process nick")
	}
}
