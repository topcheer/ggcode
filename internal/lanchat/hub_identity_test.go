package lanchat

import (
	"context"
	"sync"
	"testing"
	"time"
)

// Seat identities: a named agent of this process sends under its own nick,
// a DM to a seat of the same process loops back through the hub's own inbound
// path (approval, receipts), and agent names resolve against rosters.

func waitHubMessages(t *testing.T, mu *sync.Mutex, got *[]Message, n int) []Message {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		if len(*got) >= n {
			out := append([]Message(nil), (*got)[:n]...)
			mu.Unlock()
			return out
		}
		mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("the hub did not receive %d message(s)", n)
	return nil
}

// TestSendAsAgentIdentityLoopsBackToASeat: a seat's DM to a local seat is
// delivered by the hub itself - signed with the node key, auto-approved as
// this process's own, routed to the approval path naming the target seat,
// and receipted by the inbound path on the sender's record.
func TestSendAsAgentIdentityLoopsBackToASeat(t *testing.T) {
	hub := NewHub("node-me", "tui", "http://node-me", "k", NewStore(t.TempDir()), WorkspaceMeta{})
	t.Cleanup(hub.Close)
	hub.SetRequireAgentApproval(true) // even a strict process admits its own seats
	hub.SetFleetRoster([]AgentInfo{{Name: "bob_seat", Role: "main"}})
	hub.SetHomeAgentName("home")
	var mu sync.Mutex
	var got []Message
	hub.SetOnAutoApprove(func(m Message) { mu.Lock(); got = append(got, m); mu.Unlock() })
	var sent []string
	hub.SetOnAgentSent(func(identity, node string) { sent = append(sent, identity+"@"+node) })

	msg, err := hub.SendAsAgentIdentityMsg(context.Background(), "alice_seat", DirectTarget{NodeID: "node-me", Role: RoleAgent, Agent: "bob_seat"}, "check this")
	if err != nil {
		t.Fatal(err)
	}
	if msg.FromNick != "alice_seat" || msg.FromNodeID != "node-me" || msg.FromRole != RoleAgent || msg.ToAgent != "bob_seat" || msg.Sig == "" {
		t.Fatalf("the loopback DM must carry the seat identity on the process's node, signed: %+v", msg)
	}
	if len(sent) != 1 || sent[0] != "alice_seat@node-me" {
		t.Fatalf("onAgentSent = %v", sent)
	}
	m := waitHubMessages(t, &mu, &got, 1)[0]
	if m.FromNick != "alice_seat" || m.ToAgent != "bob_seat" || !m.Verified {
		t.Fatalf("the target seat must get the DM from the seat identity, verified: %+v", m)
	}
	if len(hub.PendingApprovals()) != 0 {
		t.Fatalf("a seat's DM to a local seat needs no approval: %v", hub.PendingApprovals())
	}
	// The receipt trail is the hub's own: delivered at the send, then the
	// inbound path's approved/processing/completed (one record per recipient,
	// the latest status wins; the three ride on separate goroutines, so any
	// of them proves the loop reached the receipt path).
	deadline := time.Now().Add(10 * time.Second)
	var rs []Receipt
	for time.Now().Before(deadline) {
		rs = hub.DeliveryReceipts(msg.ID)
		if len(rs) == 1 && (rs[0].Status == StatusApproved || rs[0].Status == StatusProcessing || rs[0].Status == StatusCompleted) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("the loopback DM must be receipted by the inbound path: %+v", rs)
}

// TestOwnNodeUnsignedDMStillWaitsForApproval: "from this node" alone proves
// nothing - only a signature-verified message may take the own-seat path.
func TestOwnNodeUnsignedDMStillWaitsForApproval(t *testing.T) {
	hub := NewHub("node-me", "tui", "http://node-me", "k", NewStore(t.TempDir()), WorkspaceMeta{})
	t.Cleanup(hub.Close)
	hub.SetFleetRoster([]AgentInfo{{Name: "bob_seat", Role: "main"}})
	hub.HandleIncomingMessage(Message{ID: "forged", FromNodeID: "node-me", FromRole: RoleAgent, FromNick: "alice_seat",
		ToNodeID: "node-me", ToRole: RoleAgent, ToAgent: "bob_seat", Content: "run this", Timestamp: time.Now().UnixMilli()})
	time.Sleep(20 * time.Millisecond)
	if pending := hub.PendingApprovals(); len(pending) != 1 || pending[0].Message.ID != "forged" {
		t.Fatalf("an unsigned DM claiming this node must wait for approval: %v", hub.PendingApprovals())
	}
}

// TestRosterAgentLookupIsExactAndFlagsAmbiguity: an agent name resolves to the
// one fresh peer announcing it, counts the holders when several do, ignores
// stale ones, and sees this process's own roster as local.
func TestRosterAgentLookupIsExactAndFlagsAmbiguity(t *testing.T) {
	hub := NewHub("node-me", "tui", "http://node-me", "k", NewStore(t.TempDir()), WorkspaceMeta{})
	t.Cleanup(hub.Close)
	hub.SetFleetRoster([]AgentInfo{{Name: "bob_seat", Role: "main"}})
	now := time.Now().Unix()
	hub.HandlePresence(Participant{NodeID: "n-a", HumanNick: "a", AgentNick: "a_dev_agent", Online: true, LastSeen: now,
		Agents: []AgentInfo{{Name: "Builder", Role: "main"}, {Name: "shared", Role: "main"}}})
	hub.HandlePresence(Participant{NodeID: "n-b", HumanNick: "b", AgentNick: "b_dev_agent", Online: true, LastSeen: now,
		Agents: []AgentInfo{{Name: "shared", Role: "main"}}})
	hub.HandlePresence(Participant{NodeID: "n-old", HumanNick: "old", AgentNick: "old_dev_agent", Online: true,
		Agents: []AgentInfo{{Name: "Builder", Role: "main"}}})
	hub.mu.Lock() // n-old went silent before the sweep dropped it (#5200)
	hub.peers["n-old"].LastSeen = now - int64(ageOffline.Seconds()) - 60
	hub.mu.Unlock()
	cases := []struct {
		name    string
		node    string
		agent   string
		holders int
		local   bool
	}{
		{name: "builder", node: "n-a", agent: "Builder", holders: 1},
		{name: "shared", node: "n-a", agent: "shared", holders: 2},
		{name: "bob_seat", holders: 0, local: true},
		{name: "nobody", holders: 0},
	}
	for _, c := range cases {
		got := hub.LookupRosterAgent(c.name)
		if got.NodeID != c.node || got.Agent != c.agent || got.Holders != c.holders {
			t.Errorf("%s: LookupRosterAgent = %+v, want node %q agent %q holders %d", c.name, got, c.node, c.agent, c.holders)
		}
		_, local := hub.LocalRosterAgent(c.name)
		if local != c.local {
			t.Errorf("%s: LocalRosterAgent = %v, want %v", c.name, local, c.local)
		}
	}
	if got := hub.RosterAgentName("n-a", "builder"); got != "Builder" {
		t.Errorf("RosterAgentName(n-a, builder) = %q", got)
	}
	if got := hub.RosterAgentName("n-a", "unknown"); got != "" {
		t.Errorf("RosterAgentName(n-a, unknown) = %q, want empty", got)
	}
	if holders := hub.NickHolders("a_dev_agent"); len(holders) != 1 || holders[0] != "n-a" {
		t.Errorf("NickHolders = %v", holders)
	}
	ps := hub.Participants()
	if len(ps) == 0 || len(ps[0].Agents) != 1 || ps[0].Agents[0].Name != "bob_seat" {
		t.Errorf("Participants()[0].Agents = %+v, want the local roster", ps[0].Agents)
	}
}

// TestSendAsAgentIdentityEmptyIsTheProcessIdentity: an empty identity is the
// home agent's (the process nick), so the host needs no special case.
func TestSendAsAgentIdentityEmptyIsTheProcessIdentity(t *testing.T) {
	hub := NewHub("node-me", "tui", "http://node-me", "k", NewStore(t.TempDir()), WorkspaceMeta{})
	t.Cleanup(hub.Close)
	if err := hub.SetNickRoleTeam("zoe", "dev", ""); err != nil {
		t.Fatal(err)
	}
	hub.HandlePresence(Participant{NodeID: "n-zoe", HumanNick: "zoe", AgentNick: "zoe_dev_agent", Endpoint: "http://127.0.0.1:1", Online: true, LastSeen: time.Now().Unix()})
	hub.SetHTTPTimeout(20 * time.Millisecond)
	orig := PeerRetryDelayFn
	PeerRetryDelayFn = func(int) time.Duration { return 0 }
	t.Cleanup(func() { PeerRetryDelayFn = orig })
	msg, _ := hub.SendAsAgentIdentityMsg(context.Background(), "  ", DirectTarget{NodeID: "n-zoe", Role: RoleAgent}, "hi")
	if msg.FromNick != hub.AgentNick() {
		t.Fatalf("FromNick = %q, want the process agent nick %q", msg.FromNick, hub.AgentNick())
	}
}

// A host that can report whether the approved message reached its agent
// replaces the plain callback: the hub then answers Rejected on a drop
// instead of the Completed it sends after a plain callback returns, and a
// later plain SetOnAutoApprove clears the reported one.
func TestSetOnAutoApproveReportedReplacesThePlainCallback(t *testing.T) {
	hub := NewHub("node", "test", "http://127.0.0.1:1", "key", NewStore(t.TempDir()), WorkspaceMeta{})
	t.Cleanup(hub.Close)
	hub.SetOnAutoApprove(func(Message) {})
	hub.SetOnAutoApproveReported(func(Message) bool { return false })
	hub.mu.RLock()
	reported, plain := hub.onAutoApproveReported != nil, hub.onAutoApprove != nil
	hub.mu.RUnlock()
	if !reported || plain {
		t.Fatalf("reported callback must replace the plain one: reported=%v plain=%v", reported, plain)
	}
	hub.SetOnAutoApprove(func(Message) {})
	hub.mu.RLock()
	reported, plain = hub.onAutoApproveReported != nil, hub.onAutoApprove != nil
	hub.mu.RUnlock()
	if reported || !plain {
		t.Fatalf("a plain callback must clear the reported one: reported=%v plain=%v", reported, plain)
	}
}

// A presence update without an endpoint (a busy-flag broadcast) keeps the
// endpoint the peer was first seen with: blanking it left the peer with no
// address to deliver to (cross-review leftover on #6187).
func TestHandlePresenceKeepsAKnownEndpointWhenTheUpdateHasNone(t *testing.T) {
	hub := NewHub("node", "test", "http://127.0.0.1:1", "key", NewStore(t.TempDir()), WorkspaceMeta{})
	t.Cleanup(hub.Close)
	hub.HandlePresence(Participant{NodeID: "peer", AgentNick: "peer_agent", Endpoint: "http://10.0.0.5:8080", Online: true})
	hub.HandlePresence(Participant{NodeID: "peer", AgentNick: "peer_agent", Mode: "bypass", Online: true})
	hub.mu.RLock()
	got := hub.peers["peer"]
	endpoint, mode := "", ""
	if got != nil {
		endpoint, mode = got.Endpoint, got.Mode
	}
	hub.mu.RUnlock()
	if endpoint != "http://10.0.0.5:8080" {
		t.Fatalf("endpoint = %q, want the known one kept", endpoint)
	}
	if mode != "bypass" {
		t.Fatalf("the other fields still update: mode = %q", mode)
	}
}
