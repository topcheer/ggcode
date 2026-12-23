package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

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

// lanReceiptE2E is two hubs on loopback httptest servers and a tui2 shell on
// the sender's side with the real wiring, for the receipt / rename end-to-end
// tests. received records the DMs the receiver got, with their ids.
type lanReceiptE2E struct {
	sender   *lanchat.Hub
	receiver *lanchat.Hub
	app      *opentui.App
	sh       *tui2.Shell
	mu       sync.Mutex
	received []lanchat.Message
}

func (e *lanReceiptE2E) got() []lanchat.Message {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]lanchat.Message(nil), e.received...)
}

// newLANReceiptE2E wires both seats and delivers one human DM from the sender
// to the receiver; lang sets the sender shell's language ("" = English).
func newLANReceiptE2E(t *testing.T, lang string) *lanReceiptE2E {
	t.Helper()
	newHub := func(t *testing.T, node, nick string) (*lanchat.Hub, *httptest.Server) {
		t.Helper()
		hub := lanchat.NewHub(node, "tui", "http://"+node, "test-key",
			lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
		t.Cleanup(hub.Close)
		mux := http.NewServeMux()
		lanchat.MountHandlers(mux, hub, 0)
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		return hub, srv
	}
	receiver, receiverSrv := newHub(t, "receiver-node", "receiver")
	sender, senderSrv := newHub(t, "sender-node", "alice")
	// A stable nick for the receipt line ("from receiver_developer"); the
	// hub composes nick_role, so the role is the default human role.
	if err := receiver.SetNickRoleTeam("receiver", "developer", "ggcode"); err != nil {
		t.Fatalf("SetNickRoleTeam: %v", err)
	}
	e := &lanReceiptE2E{sender: sender, receiver: receiver}
	receiver.SetCallbacks(
		func(msg lanchat.Message) {
			e.mu.Lock()
			e.received = append(e.received, msg)
			e.mu.Unlock()
		},
		func(lanchat.Receipt) {}, func(lanchat.Participant) {}, func(string, string) {},
		func(lanchat.PendingAgentMsg) {}, func(string, string, string) {},
	)
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	sim.SetSize(100, 30)
	t.Cleanup(sim.Fini)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := tui2.New(tui2.Options{
		App: app, SessionName: "lan-receipt-e2e", OnSubmit: func(string) {}, OnUserPrompt: func(string, string) {},
		LANChat: newTUI2LanChatSink(sender),
	})
	startTUI2App(t, app)
	if lang != "" {
		if got := postString(t, app, func() string { sh.SetLanguage(lang); return "ok" }); got != "ok" {
			t.Fatal("language not set")
		}
	}
	wireOpenTUILanChatInbox(sender, sh)
	// Each hub knows the other's real endpoint (receipts are HTTP posts back).
	receiver.HandlePresence(lanchat.Participant{
		NodeID: "sender-node", HumanNick: "alice", AgentNick: "alice_agent",
		Endpoint: senderSrv.URL, Online: true, LastSeen: time.Now().Unix(),
	})
	sender.HandlePresence(lanchat.Participant{
		NodeID: "receiver-node", HumanNick: "receiver", AgentNick: "receiver_agent",
		Endpoint: receiverSrv.URL, Online: true, LastSeen: time.Now().Unix(),
	})
	e.app, e.sh = app, sh
	// 1. Human DM -> the receiver gets it; its "delivered" receipt travels
	//    back and the sender's transcript shows it.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	if err := sender.SendDirect(ctx, "receiver-node", lanchat.RoleHuman, "is CI green?", nil); err != nil {
		t.Fatalf("SendDirect: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(e.got()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := e.got(); len(got) != 1 || !strings.Contains(got[0].Content, "is CI green?") {
		t.Fatalf("receiver got %+v, want the human DM once", got)
	}
	return e
}

// shortReceiptID cuts a message id the way the receipt row does.
func shortReceiptID(id string) string {
	if utf8.RuneCountInString(id) > 8 {
		return string([]rune(id)[:8])
	}
	return id
}

// renamePeer renames the receiver on the sender's hub (the hub's own path for
// a peer's nick change broadcast).
func (e *lanReceiptE2E) renamePeer(t *testing.T, nick string) {
	t.Helper()
	e.sender.HandleNickChange(lanchat.NickChange{
		NodeID: "receiver-node", HumanNick: nick, AgentNick: "receiver_agent", Role: "human", Team: "ggcode",
		Timestamp: time.Now().Unix(),
	})
}

// End to end over the hub's HTTP transport, both seats on loopback httptest
// servers: a human DM reaches the receiver, its "delivered" receipt travels
// back and lands in the sender's transcript with the legacy wording (S4#34),
// and a peer's rename lands with the legacy wording while a no-op rename
// renders nothing. The no-op check syncs on a second real rename instead of
// sleeping: its notice proves the hub's callback goroutines drained up to it.
func TestWireOpenTUILanChatReceiptAndRenameEndToEnd(t *testing.T) {
	e := newLANReceiptE2E(t, "")
	id := shortReceiptID(e.got()[0].ID)
	waitPost(t, e.app, "delivered receipt in the sender transcript", func() bool {
		md := e.sh.TranscriptMarkdown()
		return strings.Contains(md, "[delivered] "+id+" from ")
	})
	// A receipt is a confirmation, never something that waits on the user.
	if n := postString(t, e.app, func() string {
		var b strings.Builder
		for _, it := range e.sh.InboxItems() {
			b.WriteString(it.Title)
			b.WriteByte('|')
		}
		return b.String()
	}); strings.Contains(n, "delivered") {
		t.Fatalf("receipt became an inbox item: %q", n)
	}
	e.renamePeer(t, "receiver2")
	waitPost(t, e.app, "rename notice in the sender transcript", func() bool {
		return strings.Contains(e.sh.TranscriptMarkdown(), "[LAN Chat] receiver is now known as receiver2")
	})
	// A no-op rename is noise and renders nothing: the next real rename is
	// the sync point for the no-op's callback goroutine.
	e.renamePeer(t, "receiver2")
	e.renamePeer(t, "receiver3")
	waitPost(t, e.app, "second rename notice", func() bool {
		return strings.Count(e.sh.TranscriptMarkdown(), "is now known as") == 2 &&
			strings.Contains(e.sh.TranscriptMarkdown(), "[LAN Chat] receiver2 is now known as receiver3")
	})
	if md := postString(t, e.app, func() string { return e.sh.TranscriptMarkdown() }); strings.Contains(md, "receiver2 is now known as receiver2") {
		t.Fatalf("no-op rename rendered a notice: %q", md)
	}
}

// The same rows in a zh shell come out in Chinese: the host hands the legacy
// wording over as a template and the shell translates it (#6219 review).
func TestWireOpenTUILanChatReceiptAndRenameEndToEndZh(t *testing.T) {
	e := newLANReceiptE2E(t, "zh")
	id := shortReceiptID(e.got()[0].ID)
	waitPost(t, e.app, "zh delivered receipt in the sender transcript", func() bool {
		return strings.Contains(e.sh.TranscriptMarkdown(), "[已送达] "+id+" 来自 ")
	})
	e.renamePeer(t, "receiver2")
	waitPost(t, e.app, "zh rename notice in the sender transcript", func() bool {
		md := e.sh.TranscriptMarkdown()
		return strings.Contains(md, "[局域网聊天] receiver 现在称为 receiver2") && !strings.Contains(md, "is now known as")
	})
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

// The presence notices are templates plus args with the legacy wording: the
// online row carries the nick, the endpoint without its scheme and the
// project (else the workspace's last path element) with the languages, the
// offline row the nick, and a rename is "" for a no-op change (#5625) - all
// with control runes stripped and a missing nick shown as "(unknown)"
// (#6219 review).
func TestLanChatNoticeEvents(t *testing.T) {
	if tmpl, args := lanChatOnlineEvent(lanchat.Participant{
		HumanNick: "ala\x1b[31mice", Endpoint: "http://10.0.0.5:7777/", ProjectName: "ggcode", Languages: []string{"go", "", "py"},
	}); tmpl != "[LAN Chat] %s is online (from %s)%s" || strings.Join(anyStrings(args...), "|") != "ala[31mice|10.0.0.5:7777/| · ggcode [go,py]" {
		t.Fatalf("online = %q %v", tmpl, args)
	}
	if _, args := lanChatOnlineEvent(lanchat.Participant{Endpoint: "https://seat.example.com/x", Workspace: "/Volumes/new/ggai/ggcode"}); args[2] != " · ggcode" {
		t.Fatalf("workspace suffix = %q, want the last path element", args[2])
	}
	if _, args := lanChatOnlineEvent(lanchat.Participant{}); args[0] != "(unknown)" || args[1] != "" || args[2] != "" {
		t.Fatalf("empty presence = %v, want (unknown) with no endpoint / suffix", args)
	}
	if tmpl, args := lanChatOfflineEvent("bob"); tmpl != "[LAN Chat] %s went offline" || len(args) != 1 || args[0] != "bob" {
		t.Fatalf("offline = %q %v", tmpl, args)
	}
	if _, args := lanChatOfflineEvent(""); args[0] != "(unknown)" {
		t.Fatalf("offline without a nick = %v", args)
	}
	if tmpl, args := lanChatRenameEvent("ali\x1b[31mce", "alice2"); tmpl != "[LAN Chat] %s is now known as %s" || args[0] != "ali[31mce" || args[1] != "alice2" {
		t.Fatalf("rename = %q %v", tmpl, args)
	}
	if tmpl, args := lanChatRenameEvent("", "alice"); tmpl != "[LAN Chat] %s is now known as %s" || args[0] != "(unknown)" {
		t.Fatalf("rename from no nick = %q %v", tmpl, args)
	}
	if tmpl, args := lanChatRenameEvent("alice", "alice"); tmpl != "" || args != nil {
		t.Fatalf("a no-op rename must answer an empty template, got %q %v", tmpl, args)
	}
}

func anyStrings(vs ...any) []string {
	out := make([]string, 0, len(vs))
	for _, v := range vs {
		s, _ := v.(string)
		out = append(out, s)
	}
	return out
}

// The receipt rows are templates plus args with the legacy wording (the
// "(no reason given)" placeholder included, so it translates too), and the
// English rendering is the legacy text byte for byte.
func TestLanChatReceiptEventTemplates(t *testing.T) {
	if tmpl, args := lanChatReceiptEvent(lanchat.Receipt{MessageID: "abcd1234efgh", FromNick: "alice", FromRole: lanchat.RoleHuman, Status: lanchat.StatusDelivered}); tmpl != "  [delivered] %s from %s" || args[0] != "abcd1234" || args[1] != "alice" {
		t.Fatalf("delivered = %q %v", tmpl, args)
	}
	if tmpl, args := lanChatReceiptEvent(lanchat.Receipt{MessageID: "id1", FromNodeID: "node-123456789", FromRole: lanchat.RoleHuman, Status: lanchat.StatusPending}); tmpl != "  [pending approval] %s from %s" || args[0] != "id1" || args[1] != "node-123" {
		t.Fatalf("pending = %q %v", tmpl, args)
	}
	if tmpl, args := lanChatReceiptEvent(lanchat.Receipt{MessageID: "id2", FromRole: lanchat.RoleHuman, Status: lanchat.StatusApproved}); tmpl != "  [approved] %s" || len(args) != 1 || args[0] != "id2" {
		t.Fatalf("approved without a sender = %q %v", tmpl, args)
	}
	if tmpl, args := lanChatReceiptEvent(lanchat.Receipt{MessageID: "id3", FromNick: "bob", FromRole: lanchat.RoleHuman, Status: lanchat.StatusRejected}); tmpl != "  [rejected] %s from %s: (no reason given)" || len(args) != 2 {
		t.Fatalf("rejected without a reason = %q %v", tmpl, args)
	}
	if tmpl, args := lanChatReceiptEvent(lanchat.Receipt{MessageID: "id4", FromNick: "bob", FromRole: lanchat.RoleHuman, Status: lanchat.StatusRejected, Reason: "busy"}); tmpl != "  [rejected] %s from %s: %s" || args[2] != "busy" {
		t.Fatalf("rejected with a reason = %q %v", tmpl, args)
	}
	if tmpl, _ := lanChatReceiptEvent(lanchat.Receipt{MessageID: "id5", FromNick: "bob", FromRole: lanchat.RoleAgent, Status: lanchat.StatusCompleted}); tmpl != "" {
		t.Fatalf("an agent's receipt must not be shown, got %q", tmpl)
	}
	if tmpl, _ := lanChatReceiptEvent(lanchat.Receipt{MessageID: "id6", FromNick: "bob", FromRole: lanchat.RoleHuman, Status: "something-else"}); tmpl != "" {
		t.Fatalf("an unknown status must not be shown, got %q", tmpl)
	}
	for _, status := range []string{lanchat.StatusDelivered, lanchat.StatusPending, lanchat.StatusApproved, lanchat.StatusProcessing, lanchat.StatusCompleted} {
		if tmpl, _ := lanChatReceiptEvent(lanchat.Receipt{MessageID: "x", FromNick: "a", FromRole: lanchat.RoleHuman, Status: status}); !strings.HasPrefix(tmpl, "  [") || !strings.HasSuffix(tmpl, "] %s from %s") {
			t.Fatalf("status %q = %q, want the legacy \"[...] id from nick\" shape", status, tmpl)
		}
	}
}

// The /lanchat report's online peers block is sorted by nick: Participants()
// comes out of a map, so two peers whose nicks sort opposite to their
// insertion order must still list alphabetically, with the self seat and the
// offline peers left out (#6219 review).
func TestLanChatOnlinePeersBlockSortedByNick(t *testing.T) {
	peers := []lanchat.Participant{
		{NodeID: "self", HumanNick: "me", Online: true},
		{NodeID: "zeta", HumanNick: "zeta", Role: "dev", Model: "glm-5.4", Online: true, AgentBusy: true},
		{NodeID: "alpha", HumanNick: "alpha", Role: "ops", Online: true, AgentStatus: lanchat.AgentStatusQuota},
		{NodeID: "gamma", HumanNick: "gamma", Online: false},
		{NodeID: "beta", AgentNick: "beta_agent", Online: true},
	}
	want := "online peers (3):\n  • alpha (ops) · quota\n  • beta_agent\n  • zeta (dev) · glm-5.4 · busy"
	if got := lanChatOnlinePeersBlock(peers, "self"); got != want {
		t.Fatalf("online peers block =\n%s\nwant\n%s", got, want)
	}
	if got := lanChatOnlinePeersBlock(peers[:1], "self"); got != "" {
		t.Fatalf("only the self seat online = %q, want an empty block", got)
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
