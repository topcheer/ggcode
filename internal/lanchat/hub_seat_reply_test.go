package lanchat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// Seat replies (owner ruling 2027-01-01, hub_seat_reply.go): the hub
// attributes a seat's DM to the seat so the host routes the peer's reply and
// the message's receipts to that seat's panel instead of home's inbox.

// seatReplyHubs is two hubs on loopback httptest servers that know each
// other's real endpoint (test-only transports): ours runs a Room with the
// home agent and one seat, "worker".
func seatReplyHubs(t *testing.T) (us, peer *Hub) {
	t.Helper()
	newHub := func(node string) (*Hub, *httptest.Server) {
		hub := NewHub(node, "tui", "http://"+node, "test-key", NewStore(t.TempDir()), WorkspaceMeta{})
		t.Cleanup(hub.Close)
		mux := http.NewServeMux()
		MountHandlers(mux, hub, 0)
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		return hub, srv
	}
	us, ourSrv := newHub("node-a")
	us.SetHomeAgentName("home")
	us.SetFleetRoster([]AgentInfo{{Name: "home", Role: "main"}, {Name: "worker", Role: "main"}})
	peer, peerSrv := newHub("node-b")
	if err := peer.SetNickRoleTeam("alice", "developer", "ggcode"); err != nil {
		t.Fatalf("SetNickRoleTeam: %v", err)
	}
	us.HandlePresence(Participant{NodeID: "node-b", HumanNick: "alice", AgentNick: "alice_agent", Endpoint: peerSrv.URL, Online: true, LastSeen: time.Now().Unix()})
	peer.HandlePresence(Participant{NodeID: "node-a", HumanNick: "a", AgentNick: "a_agent", Endpoint: ourSrv.URL, Online: true, LastSeen: time.Now().Unix()})
	return us, peer
}

// inbox records what a hub's callbacks see, messages and receipts.
type inbox struct {
	mu       sync.Mutex
	messages []Message
	receipts []Receipt
}

func (in *inbox) onMessage(m Message) {
	in.mu.Lock()
	in.messages = append(in.messages, m)
	in.mu.Unlock()
}

func (in *inbox) onReceipt(r Receipt) {
	in.mu.Lock()
	in.receipts = append(in.receipts, r)
	in.mu.Unlock()
}

func (in *inbox) got() ([]Message, []Receipt) {
	in.mu.Lock()
	defer in.mu.Unlock()
	return append([]Message(nil), in.messages...), append([]Receipt(nil), in.receipts...)
}

// tap registers an inbox on a hub's message and receipt callbacks.
func tap(hub *Hub) *inbox {
	in := &inbox{}
	hub.SetCallbacks(in.onMessage, in.onReceipt, func(Participant) {}, func(string, string) {}, func(PendingAgentMsg) {}, func(string, string, string) {})
	return in
}

// waitInbound polls until the inbox saw want messages.
func waitInbound(t *testing.T, in *inbox, want int) []Message {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if ms, _ := in.got(); len(ms) >= want {
			return ms
		}
		time.Sleep(10 * time.Millisecond)
	}
	ms, _ := in.got()
	t.Fatalf("inbound messages = %d, want %d", len(ms), want)
	return nil
}

// waitReceipt polls until the inbox saw a receipt for id.
func waitReceipt(t *testing.T, in *inbox, id string) Receipt {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, rs := in.got(); len(rs) > 0 {
			for _, r := range rs {
				if r.MessageID == id {
					return r
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no receipt for %s reached the sender", id)
	return Receipt{}
}

// A seat's DM goes out under the seat's LAN nick, and from then on the hub
// attributes that peer's un-addressed reply and the message's receipts to
// the seat. The peer's actual reply travels back over HTTP and so does its
// "delivered" receipt.
func TestSeatSendRoutesReplyAndReceiptsToTheSeat(t *testing.T) {
	us, peer := seatReplyHubs(t)
	peerIn, usIn := tap(peer), tap(us)

	msg, err := us.SendAsAgentIdentityMsg(context.Background(), "worker", DirectTarget{NodeID: "node-b", Role: RoleHuman}, "is CI green?")
	if err != nil {
		t.Fatalf("SendAsAgentIdentityMsg: %v", err)
	}
	got := waitInbound(t, peerIn, 1)
	if got[0].FromNick != "worker_main_agent" || got[0].FromRole != RoleAgent {
		t.Fatalf("the peer saw %q/%q, want the seat's LAN identity worker_main_agent/agent", got[0].FromNick, got[0].FromRole)
	}

	// The receipt for the seat's message is the seat's.
	if seat := us.SeatForReceipt(Receipt{MessageID: msg.ID, Status: StatusDelivered}); seat != "worker" {
		t.Fatalf("SeatForReceipt(%s) = %q, want worker", msg.ID, seat)
	}
	// A DM the peer sends back naming nobody is the seat's while the seat is
	// that peer's last writer.
	reply := Message{ID: "reply-1", FromNodeID: "node-b", FromRole: RoleHuman, FromNick: "alice", ToNodeID: "node-a", ToRole: RoleHuman, Content: "yes", Timestamp: time.Now().UnixMilli()}
	if seat := us.SeatForInbound(reply); seat != "worker" {
		t.Fatalf("SeatForInbound(un-addressed reply) = %q, want worker", seat)
	}
	// A reply naming the seat (a "#" on a current build) is the seat's even
	// without the record; naming home, the Room host or a stranger is home's.
	named := reply
	for _, to := range []string{"worker", "WORKER", "worker_main_agent"} {
		named.ToAgent = to
		if seat := us.SeatForInbound(named); seat != "worker" {
			t.Fatalf("SeatForInbound(to_agent=%s) = %q, want worker", to, seat)
		}
	}
	for _, to := range []string{"home", "room", "ghost"} {
		named.ToAgent = to
		if seat := us.SeatForInbound(named); seat != "" {
			t.Fatalf("SeatForInbound(to_agent=%s) = %q, want home's \"\"", to, seat)
		}
	}
	// Not a reply to a seat: a broadcast, a DM to our agent role (the
	// approval paths own it), a loopback and a stranger's DM are home's.
	for name, m := range map[string]Message{
		"broadcast":    {ID: "b", FromNodeID: "node-b", FromRole: RoleHuman, ToNodeID: "", ToRole: "", Content: "hi all"},
		"to our agent": {ID: "c", FromNodeID: "node-b", FromRole: RoleHuman, ToNodeID: "node-a", ToRole: RoleAgent, Content: "run"},
		"loopback":     {ID: "d", FromNodeID: "node-a", FromRole: RoleAgent, ToNodeID: "node-a", ToRole: RoleHuman, Content: "self"},
		"stranger":     {ID: "e", FromNodeID: "node-z", FromRole: RoleHuman, ToNodeID: "node-a", ToRole: RoleHuman, Content: "who"},
	} {
		if seat := us.SeatForInbound(m); seat != "" {
			t.Fatalf("SeatForInbound(%s) = %q, want home's \"\"", name, seat)
		}
	}

	// The real reply and the real receipt travel back through the hub's
	// inbound paths and resolve to the seat the same way.
	if _, err := peer.SendDirectMsg(context.Background(), "node-a", RoleHuman, "yes it is", nil); err != nil {
		t.Fatalf("peer SendDirectMsg: %v", err)
	}
	arrived := waitInbound(t, usIn, 1)
	if seat := us.SeatForInbound(arrived[0]); seat != "worker" {
		t.Fatalf("SeatForInbound(the reply that arrived) = %+v -> %q, want worker", arrived[0], seat)
	}
	receipt := waitReceipt(t, usIn, msg.ID)
	if receipt.Status != StatusDelivered {
		t.Fatalf("receipt = %+v, want delivered", receipt)
	}
	if seat := us.SeatForReceipt(receipt); seat != "worker" {
		t.Fatalf("SeatForReceipt(the receipt that arrived) = %q, want worker", seat)
	}
}

// A DM the process identity sends - the home human's "#", the home agent's
// lanchat send, a send as the process agent nick - makes home that peer's
// last writer again, so home's own conversation stays home's; the seat's
// next DM takes it back. An unknown message id is home's.
func TestProcessSendMovesTheReplyBackHome(t *testing.T) {
	us, peer := seatReplyHubs(t)
	peerIn := tap(peer)
	ctx := context.Background()
	if _, err := us.SendAsAgentIdentityMsg(ctx, "worker", DirectTarget{NodeID: "node-b", Role: RoleHuman}, "is CI green?"); err != nil {
		t.Fatal(err)
	}
	reply := Message{ID: "r", FromNodeID: "node-b", FromRole: RoleHuman, FromNick: "alice", ToNodeID: "node-a", ToRole: RoleHuman, Content: "yes"}
	if seat := us.SeatForInbound(reply); seat != "worker" {
		t.Fatalf("after the seat's DM = %q, want worker", seat)
	}
	homeMsg, err := us.SendDirectMsg(ctx, "node-b", RoleHuman, "and the lint?", nil)
	if err != nil {
		t.Fatal(err)
	}
	if seat := us.SeatForInbound(reply); seat != "" {
		t.Fatalf("after home's DM = %q, want home's \"\"", seat)
	}
	if seat := us.SeatForReceipt(Receipt{MessageID: homeMsg.ID}); seat != "" {
		t.Fatalf("SeatForReceipt(home's message) = %q, want \"\"", seat)
	}
	if _, err := us.SendAsAgentMsg(ctx, "node-b", RoleHuman, "agent here"); err != nil {
		t.Fatal(err)
	}
	if seat := us.SeatForInbound(reply); seat != "" {
		t.Fatalf("after the home agent's DM = %q, want home's \"\"", seat)
	}
	if _, err := us.SendAsAgentIdentityMsg(ctx, us.AgentNick(), DirectTarget{NodeID: "node-b", Role: RoleHuman}, "as the process nick"); err != nil {
		t.Fatal(err)
	}
	if seat := us.SeatForInbound(reply); seat != "" {
		t.Fatalf("after a send as the process nick = %q, want home's \"\"", seat)
	}
	if _, err := us.SendAsAgentIdentityMsg(ctx, "worker", DirectTarget{NodeID: "node-b", Role: RoleHuman}, "once more"); err != nil {
		t.Fatal(err)
	}
	if seat := us.SeatForInbound(reply); seat != "worker" {
		t.Fatalf("after the seat's next DM = %q, want worker", seat)
	}
	if seat := us.SeatForReceipt(Receipt{MessageID: "never-sent"}); seat != "" {
		t.Fatalf("SeatForReceipt(unknown) = %q, want \"\"", seat)
	}
	waitInbound(t, peerIn, 4)
}

// The un-addressed correlation lapses: a peer writing after the window is
// starting a new thread with the process, which is home's. A reply that
// names the seat still reaches it.
func TestSeatForInboundLapsesAfterTheWindow(t *testing.T) {
	us, peer := seatReplyHubs(t)
	old := seatReplyWindow
	seatReplyWindow = 30 * time.Millisecond
	t.Cleanup(func() { seatReplyWindow = old })
	peerIn := tap(peer)
	if _, err := us.SendAsAgentIdentityMsg(context.Background(), "worker", DirectTarget{NodeID: "node-b", Role: RoleHuman}, "is CI green?"); err != nil {
		t.Fatal(err)
	}
	waitInbound(t, peerIn, 1)
	time.Sleep(60 * time.Millisecond)
	reply := Message{ID: "r", FromNodeID: "node-b", FromRole: RoleHuman, FromNick: "alice", ToNodeID: "node-a", ToRole: RoleHuman, Content: "much later"}
	if seat := us.SeatForInbound(reply); seat != "" {
		t.Fatalf("after the window = %q, want home's \"\"", seat)
	}
	named := reply
	named.ToAgent = "worker"
	if seat := us.SeatForInbound(named); seat != "worker" {
		t.Fatalf("after the window, naming the seat = %q, want worker", seat)
	}
}
