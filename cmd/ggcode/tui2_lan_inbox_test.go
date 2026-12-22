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
