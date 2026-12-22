package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/go-opentui/opentui"
)

// The hub endpoints here are httptest servers on loopback; the "http://"
// addresses are placeholders for presence exchange (OWASP A02 does not apply
// to a test-only loopback transport).

// postString runs fn on the UI thread with a timeout.
func postString(t *testing.T, app *opentui.App, fn func() string) string {
	t.Helper()
	ch := make(chan string, 1)
	app.Post(func() { ch <- fn() })
	select {
	case v := <-ch:
		return v
	case <-time.After(2 * time.Second):
		t.Fatal("ui callback timed out")
		return ""
	}
}

func postBool(t *testing.T, app *opentui.App, fn func() bool) bool {
	return postString(t, app, func() string {
		if fn() {
			return "1"
		}
		return ""
	}) == "1"
}

func waitPost(t *testing.T, app *opentui.App, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if postBool(t, app, cond) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

// End to end over the hub's HTTP transport: a peer's human broadcast lands in
// the transcript through the callbacks, and a peer agent's DM opens the
// approval dialog; approving it on the keyboard runs the local turn
// (tui2-retirement audit S4#33, S4#35, F7).
func TestWireOpenTUILanChatInboxEndToEnd(t *testing.T) {
	receiver := lanchat.NewHub("receiver-node", "tui", "http://receiver", "test-key",
		lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(func() { receiver.Close() })

	var mu sync.Mutex
	var prompts []string
	wireOpenTUILanChat(receiver, func(prompt string) {
		mu.Lock()
		prompts = append(prompts, prompt)
		mu.Unlock()
	})

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	sim.SetSize(100, 30)
	t.Cleanup(sim.Fini)
	receiver.SetRequireAgentApproval(true)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	lanSink := newTUI2LanChatSink(receiver)
	sh := tui2.New(tui2.Options{
		App: app, SessionName: "lan-inbox-e2e", OnSubmit: func(string) {}, OnUserPrompt: func(string, string) {},
		LANChat: lanSink,
	})
	startTUI2App(t, app)
	wireOpenTUILanChatInbox(receiver, sh)
	lanSink.submit = func(prompt string) {
		mu.Lock()
		prompts = append(prompts, prompt)
		mu.Unlock()
	}

	mux := http.NewServeMux()
	lanchat.MountHandlers(mux, receiver, 0)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	sender := lanchat.NewHub("sender-node", "tui", "http://sender", "test-key",
		lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(func() { sender.Close() })
	sender.HandlePresence(lanchat.Participant{
		NodeID: "receiver-node", HumanNick: "receiver", AgentNick: "receiver_agent",
		Endpoint: srv.URL, Online: true, LastSeen: time.Now().Unix(),
	})
	receiver.HandlePresence(lanchat.Participant{
		NodeID: "sender-node", HumanNick: "alice", AgentNick: "alice_agent",
		Endpoint: "http://sender", Online: true, LastSeen: time.Now().Unix(),
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Human broadcast -> transcript with the "# to reply" hint.
	if err := sender.SendBroadcast(ctx, "is CI green?", nil); err != nil {
		t.Fatalf("SendBroadcast: %v", err)
	}
	waitPost(t, app, "human message in transcript", func() bool {
		md := sh.TranscriptMarkdown()
		return strings.Contains(md, "[LAN Chat]") && strings.Contains(md, "is CI green?") && strings.Contains(md, "# to reply")
	})

	// 2. Agent DM -> pending approval -> dialog -> Enter approves -> local turn.
	if err := sender.SendAsAgent(ctx, "receiver-node", lanchat.RoleAgent, "run the tests"); err != nil {
		t.Fatalf("SendAsAgent: %v", err)
	}
	waitPost(t, app, "approval dialog open", func() bool { return sh.LANChatApprovalOpen() })
	if n := len(receiver.PendingApprovals()); n != 1 {
		t.Fatalf("pending approvals = %d, want 1", n)
	}
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		n := len(prompts)
		mu.Unlock()
		if n > 0 || !time.Now().Before(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	got := append([]string(nil), prompts...)
	mu.Unlock()
	if len(got) != 1 || !strings.HasPrefix(got[0], "[LAN Chat from ") || !strings.Contains(got[0], "run the tests") {
		t.Fatalf("submitted prompts = %#v, want the approved agent message as one local turn", got)
	}
	waitPost(t, app, "dialog closed after approval", func() bool { return !sh.LANChatApprovalOpen() })
}

// lanChatReceiptLine mirrors the legacy chat buffer's receipt lines and hides
// agents' receipts and unknown statuses.
func TestLanChatReceiptLine(t *testing.T) {
	cases := []struct {
		r    lanchat.Receipt
		want string
	}{
		{lanchat.Receipt{MessageID: "abcd1234efgh", FromNick: "alice", FromRole: lanchat.RoleHuman, Status: lanchat.StatusCompleted}, "  [completed] abcd1234 from alice"},
		{lanchat.Receipt{MessageID: "id1", FromNick: "", FromNodeID: "node-123456789", FromRole: lanchat.RoleHuman, Status: lanchat.StatusRejected, Reason: "busy"}, "  [rejected] id1 from node-123: busy"},
		{lanchat.Receipt{MessageID: "id2", FromNick: "bob", FromRole: lanchat.RoleHuman, Status: lanchat.StatusRejected}, "  [rejected] id2 from bob: (no reason given)"},
		{lanchat.Receipt{MessageID: "id3", FromNick: "bob", FromRole: lanchat.RoleAgent, Status: lanchat.StatusCompleted}, ""},
		{lanchat.Receipt{MessageID: "id4", FromNick: "bob", FromRole: lanchat.RoleHuman, Status: "something-else"}, ""},
	}
	for _, c := range cases {
		if got := lanChatReceiptLine(c.r); got != c.want {
			t.Errorf("lanChatReceiptLine(%+v) = %q, want %q", c.r, got, c.want)
		}
	}
	if got := lanChatReceiptLine(lanchat.Receipt{MessageID: "id5", FromNick: "a\x1b[31mlice", FromRole: lanchat.RoleHuman, Status: lanchat.StatusDelivered}); got != "  [delivered] id5 from a[31mlice" {
		t.Fatalf("control runes stripped: %q", got)
	}
}

// waitReceipt drains the sender's receipt stream (delivered, pending,
// approved, processing arrive first for the same message) until one with the
// wanted status lands, or fails the test.
func waitReceipt(t *testing.T, receipts chan lanchat.Receipt, id string, done func(lanchat.Receipt) bool, what string) lanchat.Receipt {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case r := <-receipts:
			if r.MessageID == id && done(r) {
				return r
			}
		case <-deadline:
			t.Fatalf("no %s receipt reached the sender", what)
			return lanchat.Receipt{}
		}
	}
}

// The sink marks the seat busy during a run and answers an approved peer
// message with a Completed (or NotCompleted) receipt when the run ends, as
// the legacy TUI did after both approval paths.
func TestTUI2LanChatSinkRunFinishedSendsReceipt(t *testing.T) {
	// Both hubs are served over loopback (test-only transports, see the note
	// on http:// above) so the DM and the receipts travel end to end. The
	// hubs advertise their real server URLs: a presence broadcast (e.g. on
	// SetAgentBusy) would otherwise overwrite the peers table with a
	// placeholder host.
	receiverMux := http.NewServeMux()
	receiverSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receiverMux.ServeHTTP(w, r)
	}))
	defer receiverSrv.Close()
	receiver := lanchat.NewHub("receiver-node", "tui", receiverSrv.URL, "test-key",
		lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(func() { receiver.Close() })
	receiver.SetRequireAgentApproval(true)
	lanchat.MountHandlers(receiverMux, receiver, 0)

	mux := http.NewServeMux()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r)
	}))
	defer srv.Close()
	sender := lanchat.NewHub("sender-node", "tui", srv.URL, "test-key",
		lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(func() { sender.Close() })
	lanchat.MountHandlers(mux, sender, 0)
	sender.HandlePresence(lanchat.Participant{NodeID: "receiver-node", HumanNick: "receiver", AgentNick: "receiver_agent", Endpoint: receiverSrv.URL, Online: true, LastSeen: time.Now().Unix()})
	receiver.HandlePresence(lanchat.Participant{NodeID: "sender-node", HumanNick: "alice", AgentNick: "alice_agent", Endpoint: srv.URL, Online: true, LastSeen: time.Now().Unix()})
	receipts := make(chan lanchat.Receipt, 8)
	sender.SetCallbacks(nil, func(r lanchat.Receipt) { receipts <- r }, nil, nil, nil, nil)

	sink := newTUI2LanChatSink(receiver)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Completed after a normal run.
	if err := sender.SendAsAgent(ctx, "receiver-node", lanchat.RoleAgent, "run the tests"); err != nil {
		t.Fatalf("SendAsAgent: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	var pending []lanchat.PendingAgentMsg
	for len(pending) == 0 && time.Now().Before(deadline) {
		pending = receiver.PendingApprovals()
		time.Sleep(10 * time.Millisecond)
	}
	if len(pending) != 1 {
		t.Fatalf("pending = %d, want 1", len(pending))
	}
	if err := sink.ApproveAgentMessage(pending[0].Message.ID); err != nil {
		t.Fatalf("ApproveAgentMessage: %v", err)
	}
	sink.RunStarted()
	if !receiver.SelfParticipant().AgentBusy {
		t.Fatal("seat not marked busy during the run")
	}
	sink.RunFinished(false, false)
	if receiver.SelfParticipant().AgentBusy {
		t.Fatal("seat still busy after the run")
	}
	got := waitReceipt(t, receipts, pending[0].Message.ID, func(r lanchat.Receipt) bool { return r.Status == lanchat.StatusCompleted }, "completed")
	if got.FromRole != lanchat.RoleAgent || got.ToNodeID != "sender-node" {
		t.Fatalf("completed receipt = %+v, want from this seat's agent to the sender", got)
	}

	// NotCompleted after a failed or cancelled run (the hub's 2s HTTP
	// client can lose a race with the previous receipt goroutines; retry).
	var err error
	for i := 0; i < 3; i++ {
		if err = sender.SendAsAgent(ctx, "receiver-node", lanchat.RoleAgent, "deploy"); err == nil {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("SendAsAgent: %v", err)
	}
	pending = nil
	deadline = time.Now().Add(3 * time.Second)
	for len(pending) == 0 && time.Now().Before(deadline) {
		pending = receiver.PendingApprovals()
		time.Sleep(10 * time.Millisecond)
	}
	if len(pending) != 1 {
		t.Fatalf("second pending = %d, want 1", len(pending))
	}
	if err := sink.ApproveAgentMessage(pending[0].Message.ID); err != nil {
		t.Fatalf("ApproveAgentMessage: %v", err)
	}
	sink.RunStarted()
	sink.RunFinished(true, false)
	// The hub's NotCompleted receipt is a rejection without a reason
	// (legacy semantics, shared with the legacy TUI).
	if got := waitReceipt(t, receipts, pending[0].Message.ID, func(r lanchat.Receipt) bool {
		switch r.Status {
		case lanchat.StatusDelivered, lanchat.StatusPending, lanchat.StatusApproved, lanchat.StatusProcessing, lanchat.StatusCompleted:
			return false
		}
		return true
	}, "not-completed"); got.Status != lanchat.StatusRejected || got.FromRole != lanchat.RoleAgent {
		t.Fatalf("not-completed receipt = %+v, want an agent rejection", got)
	}

	// A cancelled run ((failed, canceled) = (false, true)) is NotCompleted too.
	for i := 0; i < 3; i++ {
		if err = sender.SendAsAgent(ctx, "receiver-node", lanchat.RoleAgent, "lint"); err == nil {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("SendAsAgent: %v", err)
	}
	pending = nil
	deadline = time.Now().Add(3 * time.Second)
	for len(pending) == 0 && time.Now().Before(deadline) {
		pending = receiver.PendingApprovals()
		time.Sleep(10 * time.Millisecond)
	}
	if len(pending) != 1 {
		t.Fatalf("third pending = %d, want 1", len(pending))
	}
	if err := sink.ApproveAgentMessage(pending[0].Message.ID); err != nil {
		t.Fatalf("ApproveAgentMessage: %v", err)
	}
	sink.RunStarted()
	sink.RunFinished(false, true)
	waitReceipt(t, receipts, pending[0].Message.ID, func(r lanchat.Receipt) bool { return r.Status == lanchat.StatusRejected }, "cancelled-run rejection")

	// Without an approved message the run end only clears the busy flag.
	// Let the approval's in-flight receipts (approved/processing goroutines)
	// settle first.
	quiet := time.NewTimer(400 * time.Millisecond)
	giveUp := time.After(3 * time.Second)
drain:
	for {
		select {
		case <-receipts:
			if !quiet.Stop() {
				<-quiet.C
			}
			quiet.Reset(400 * time.Millisecond)
		case <-quiet.C:
			break drain
		case <-giveUp:
			t.Fatal("receipt stream never went quiet")
		}
	}
	sink.RunStarted()
	sink.RunFinished(false, false)
	select {
	case r := <-receipts:
		t.Fatalf("unexpected receipt %+v for a run that no peer message started", r)
	case <-time.After(300 * time.Millisecond):
	}
}
