package lanchat

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// NACKs (hub_nack.go, owner ruling 2027-01-01): the answer a process gives a
// DM that named none of its agents. The head round-trips, the hub never
// takes a NACK through the approval paths (no turn), records the refusal as
// the DM's final failed delivery receipt, and routes it to the seat whose
// DM it answers.

func TestNACKContentRoundTrips(t *testing.T) {
	n := NACK{ID: "m-1", Agent: "departed seat", At: "box dev", Roster: []string{"home", "a b"}}
	content := n.Content("no agent here")
	want := NACKPrefix + "id=m-1 agent=departedseat at=boxdev roster=home,ab - no agent here"
	if content != want {
		t.Fatalf("Content = %q, want %q", content, want)
	}
	got, sentence, ok := ParseNACK(content)
	if !ok || sentence != "no agent here" || got.ID != "m-1" || got.Agent != "departedseat" || got.At != "boxdev" || strings.Join(got.Roster, ",") != "home,ab" {
		t.Fatalf("ParseNACK = %+v %q %v", got, sentence, ok)
	}
	// Without a sentence, and without the head at all.
	if _, _, ok := ParseNACK(NACKPrefix + "garbled"); ok {
		t.Fatal("a content without the head must not parse")
	}
	if _, _, ok := ParseNACK("plain text"); ok {
		t.Fatal("a content without the marker must not parse")
	}
	if n, _, ok := ParseNACK((NACK{Agent: "x"}).Content("")); !ok || n.ID != "" || n.Roster != nil {
		t.Fatalf("an empty head must parse to empty fields: %+v %v", n, ok)
	}
	// IsNACK: a direct message with the marker, never a broadcast.
	dm := Message{ToNodeID: "node-b", ToRole: RoleAgent, Content: content}
	if !IsNACK(dm) {
		t.Fatal("a direct message with the marker is a NACK")
	}
	if IsNACK(Message{ToNodeID: "", Content: content}) {
		t.Fatal("a broadcast is never a NACK")
	}
	if IsNACK(Message{ToNodeID: "node-b", Content: "x " + content}) {
		t.Fatal("the marker must lead the content")
	}
}

// The hub endpoints here are an httptest server on loopback or a presence
// placeholder for a peer nobody posts to (test-only transports; OWASP A02
// does not apply).

// nackFixture is a hub with the seat "worker" and a peer at a placeholder
// endpoint: the seat's DM is recorded with a send-time disposition, which
// the NACK must then replace whatever it was.
func nackFixture(t *testing.T) (*Hub, *sync.Mutex, *[]Message) {
	t.Helper()
	h := NewHub("node-a", "tui", "http://node-a", "test-key", NewStore(t.TempDir()), WorkspaceMeta{})
	t.Cleanup(h.Close)
	h.SetHomeAgentName("home")
	h.SetFleetRoster([]AgentInfo{{Name: "home", Role: "main"}, {Name: "worker", Role: "main"}})
	origDelay := PeerRetryDelayFn
	PeerRetryDelayFn = func(int) time.Duration { return 0 }
	t.Cleanup(func() { PeerRetryDelayFn = origDelay })
	h.SetHTTPTimeout(20 * time.Millisecond)
	h.HandlePresence(Participant{NodeID: "node-b", HumanNick: "box", AgentNick: "box_agent", Endpoint: "http://node-b", Online: true})
	var mu sync.Mutex
	var got []Message
	h.SetCallbacks(func(m Message) { mu.Lock(); got = append(got, m); mu.Unlock() },
		func(Receipt) {}, func(Participant) {}, func(string, string) {}, func(PendingAgentMsg) {}, func(string, string, string) {})
	return h, &mu, &got
}

func nackMessage(id string, n NACK) Message {
	return Message{ID: id, FromNodeID: "node-b", FromRole: RoleAgent, FromNick: "box_agent",
		ToNodeID: "node-a", ToRole: RoleAgent, ToAgent: "worker", Content: n.Content("x " + n.Agent), Timestamp: time.Now().UnixMilli()}
}

func waitCallbacks(t *testing.T, mu *sync.Mutex, got *[]Message, n int) []Message {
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
	t.Fatalf("onMessage got %d message(s), want %d", len(*got), n)
	return nil
}

// TestHubNACKIsAFailedReceiptNotATurn: the NACK that answers the seat's DM
// never reaches the approval path (no turn starts), reaches onMessage like a
// plain DM, is attributed to the seat it names, and settles the DM's
// delivery receipt as failed with the reason - replacing the "completed" the
// answering process sent first, and surviving a "completed" that lands after.
func TestHubNACKIsAFailedReceiptNotATurn(t *testing.T) {
	h, mu, got := nackFixture(t)
	approved := 0
	h.SetOnAutoApproveReported(func(Message) bool { approved++; return true })
	h.SetOnAutoApprove(func(Message) { approved++ })
	sent, err := h.SendAsAgentIdentityMsg(context.Background(), "worker", DirectTarget{NodeID: "node-b", Role: RoleAgent, Agent: "departed"}, "status?")
	if err == nil {
		t.Fatal("precondition: the placeholder endpoint must refuse the post")
	}
	if rs := h.DeliveryReceipts(sent.ID); len(rs) != 1 {
		t.Fatalf("precondition: the DM has a send-time disposition, got %+v", rs)
	}
	n := NACK{ID: sent.ID, Agent: "departed", At: "box", Roster: []string{"home", "room"}}
	// The answering process's ACKs land before it notices the agent is missing.
	for _, st := range []string{StatusDelivered, StatusApproved, StatusProcessing, StatusCompleted} {
		h.HandleReceipt(Receipt{MessageID: sent.ID, FromNodeID: "node-b", FromNick: "box_agent", FromRole: RoleAgent, Status: st, Timestamp: time.Now().UnixMilli()})
	}
	msg := nackMessage("nack-1", n)
	if seat := h.SeatForInbound(msg); seat != "worker" {
		t.Fatalf("the NACK names the sending seat with ToAgent, got %q", seat)
	}
	h.HandleIncomingMessage(msg)
	delivered := waitCallbacks(t, mu, got, 1)
	if !IsNACK(delivered[0]) || delivered[0].ToAgent != "worker" {
		t.Fatalf("the NACK must reach onMessage like a plain DM: %+v", delivered[0])
	}
	if approved != 0 {
		t.Fatalf("a NACK must never take the approval path (no turn), approved=%d", approved)
	}
	if pending := h.PendingApprovals(); len(pending) != 0 {
		t.Fatalf("a NACK must not wait for approval: %+v", pending)
	}
	rs := h.DeliveryReceipts(sent.ID)
	if len(rs) != 1 || rs[0].Status != StatusFailed || rs[0].Reason != "no agent departed at box" || rs[0].FromNodeID != "node-b" {
		t.Fatalf("the NACK must settle the DM's receipt as failed with the reason, got %+v", rs)
	}
	if r, ok := h.GetReceipt(sent.ID); !ok || r.Status != StatusFailed || r.Reason != "no agent departed at box" {
		t.Fatalf("the legacy single receipt must agree: %+v %v", r, ok)
	}
	// A "completed" that lands after the NACK cannot undo it.
	h.HandleReceipt(Receipt{MessageID: sent.ID, FromNodeID: "node-b", FromNick: "box_agent", FromRole: RoleAgent, Status: StatusCompleted, Timestamp: time.Now().UnixMilli()})
	if rs := h.DeliveryReceipts(sent.ID); len(rs) != 1 || rs[0].Status != StatusFailed {
		t.Fatalf("a late ACK must not undo the NACK, got %+v", rs)
	}

	// The other order: the NACK first, the ACKs after - same end state.
	sent2, err := h.SendAsAgentIdentityMsg(context.Background(), "worker", DirectTarget{NodeID: "node-b", Role: RoleAgent, Agent: "gone"}, "hello?")
	if err == nil {
		t.Fatal("the placeholder endpoint must refuse the post")
	}
	h.HandleIncomingMessage(nackMessage("nack-2", NACK{ID: sent2.ID, Agent: "gone", At: "box"}))
	waitCallbacks(t, mu, got, 2)
	for _, st := range []string{StatusDelivered, StatusApproved, StatusProcessing, StatusCompleted} {
		h.HandleReceipt(Receipt{MessageID: sent2.ID, FromNodeID: "node-b", Status: st, Timestamp: time.Now().UnixMilli()})
	}
	if rs := h.DeliveryReceipts(sent2.ID); len(rs) != 1 || rs[0].Status != StatusFailed || rs[0].Reason != "no agent gone at box" {
		t.Fatalf("the NACK's record must survive the ACKs that follow, got %+v", rs)
	}
	// Another recipient's ACK for the same DM is a different record.
	h.HandleReceipt(Receipt{MessageID: sent2.ID, FromNodeID: "node-c", Status: StatusDelivered, Timestamp: time.Now().UnixMilli()})
	if rs := h.DeliveryReceipts(sent2.ID); len(rs) != 2 {
		t.Fatalf("another recipient keeps its own record: %+v", rs)
	}

	// A human typing the marker records nothing: only an agent's NACK does.
	sent3, _ := h.SendAsAgentIdentityMsg(context.Background(), "worker", DirectTarget{NodeID: "node-b", Role: RoleAgent, Agent: "gone"}, "again?")
	typed := nackMessage("typed-1", NACK{ID: sent3.ID, Agent: "gone", At: "box"})
	typed.FromRole, typed.FromNick, typed.ToRole = RoleHuman, "box", RoleHuman
	h.HandleIncomingMessage(typed)
	waitCallbacks(t, mu, got, 3)
	if rs := h.DeliveryReceipts(sent3.ID); len(rs) != 1 || rs[0].Status == StatusFailed && strings.Contains(rs[0].Reason, "no agent") {
		t.Fatalf("a human-role message with the marker must not settle a receipt: %+v", rs)
	}
	if approved != 0 {
		t.Fatalf("no NACK may start a turn, approved=%d", approved)
	}
}
