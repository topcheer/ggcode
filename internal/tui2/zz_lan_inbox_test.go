package tui2

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

type fakeLANInbox struct {
	pending  []LANChatPendingMessage
	approved []string
	rejected []string
	policies map[string]string
	trusted  []string
	sent     []string
}

func (f *fakeLANInbox) Available() bool                    { return true }
func (f *fakeLANInbox) Participants() []LANChatParticipant { return nil }
func (f *fakeLANInbox) SendBroadcast(text string) error    { f.sent = append(f.sent, text); return nil }
func (f *fakeLANInbox) SendDirect(nodeID, role, text string) error {
	f.sent = append(f.sent, "@"+nodeID+" "+text)
	return nil
}
func (f *fakeLANInbox) PendingAgentMessages() []LANChatPendingMessage { return f.pending }
func (f *fakeLANInbox) ApproveAgentMessage(id string) error {
	f.approved = append(f.approved, id)
	for i, p := range f.pending {
		if p.ID == id {
			f.pending = append(f.pending[:i], f.pending[i+1:]...)
			break
		}
	}
	return nil
}
func (f *fakeLANInbox) RejectAgentMessage(id, reason string) error {
	f.rejected = append(f.rejected, id+":"+reason)
	for i, p := range f.pending {
		if p.ID == id {
			f.pending = append(f.pending[:i], f.pending[i+1:]...)
			break
		}
	}
	return nil
}
func (f *fakeLANInbox) SetPeerApprovalPolicy(nick, policy string) {
	if f.policies == nil {
		f.policies = map[string]string{}
	}
	f.policies[nick] = policy
}
func (f *fakeLANInbox) TrustPeer(nodeID string, trusted bool) { f.trusted = append(f.trusted, nodeID) }

func newLANInboxShell(t *testing.T, inbox *fakeLANInbox) (*Shell, *opentui.App, tcell.SimulationScreen) {
	t.Helper()
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "lan-inbox", Backend: &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}, LANChat: inbox})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	return sh, app, sim
}

// A peer's human message lands in the transcript with the "# to reply" hint
// and the unread counter; a DM to this seat's agent is not shown here (audit S4#33).
func TestInboundLANChatShowsMessageAndCountsUnread(t *testing.T) {
	inbox := &fakeLANInbox{}
	sh, app, sim := newLANInboxShell(t, inbox)
	resizeInboxShell(t, app, sim, sh, 110)
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "alice", FromNodeID: "n1", FromRole: "human", Content: "is CI green?"})
	waitText(t, app, sim, "[LAN Chat] alice: is CI green?")
	if sh.lanChatUnread != 1 || sh.lanChatLastSender.FromNick != "alice" {
		t.Fatalf("unread = %d, last sender = %+v", sh.lanChatUnread, sh.lanChatLastSender)
	}
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "bob_agent", FromNodeID: "n2", FromRole: "agent", Content: "result", ToAgent: true})
	if sh.lanChatUnread != 1 {
		t.Fatalf("an agent DM must not count as a human inbox message, unread = %d", sh.lanChatUnread)
	}
	for _, e := range sh.entries {
		if strings.Contains(e.Text, "bob_agent") {
			t.Fatalf("agent DM leaked into the transcript: %q", e.Text)
		}
	}
	// The unified inbox badge (U2) carries the LAN unread count: one unread
	// lan_dm item, named by kind, on the status bar.
	if got := inboxBadgeText(t, app, sh); !strings.Contains(got, "1 pending (lan_dm)") {
		t.Fatalf("badge = %q, want the LAN unread inbox badge", got)
	}
	waitText(t, app, sim, "1 pending (lan_dm)")
	if n, top, ok := sh.inbox.Unread(); !ok || n != 1 || top != InboxLANDM {
		t.Fatalf("inbox unread = (%d, %v, %v), want one lan_dm item", n, top, ok)
	}
}

// "#" enters chat mode addressed to the last sender and clears the counter.
func TestHashPrefillsReplyToLastSender(t *testing.T) {
	inbox := &fakeLANInbox{}
	sh, app, sim := newLANInboxShell(t, inbox)
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "alice", FromNodeID: "n1", FromRole: "human", Content: "hi"})
	waitForUI(t, app, "unread counted", func() bool { return sh.lanChatUnread == 1 })
	sim.InjectKey(tcell.KeyRune, '#', 0)
	waitForUI(t, app, "chat mode prefilled", func() bool {
		return sh.composerMode == composerChat && sh.composer.Value() == "@alice "
	})
	if sh.lanChatUnread != 0 {
		t.Fatalf("unread after # = %d, want 0", sh.lanChatUnread)
	}
	// The reply resolves the LAN inbox items with the counter (U2).
	if n, _, ok := sh.inbox.Unread(); ok || n != 0 {
		t.Fatalf("inbox still has %d unread after the reply", n)
	}
}

// A pending agent DM opens the approval dialog; enter approves once, a sets
// "always" for the nick, n rejects with a reason; the dialog closes when the
// queue is empty (audit S4#35, F7).
func TestLANChatApprovalDialogDecisions(t *testing.T) {
	inbox := &fakeLANInbox{pending: []LANChatPendingMessage{
		{ID: "m1", FromNick: "bob_agent", FromNodeID: "node-bob-123456", FromRole: "agent", Content: "run the tests"},
		{ID: "m2", FromNick: "carol_agent", FromNodeID: "node-carol", FromRole: "agent", Content: "deploy"},
	}}
	sh, app, sim := newLANInboxShell(t, inbox)
	sh.RequestLANChatApproval()
	waitForUI(t, app, "approval dialog open", func() bool { return sh.lanChatApproval != nil })
	waitText(t, app, sim, "run the tests")
	waitText(t, app, sim, "2 pending")

	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "first approved", func() bool { return len(inbox.approved) == 1 && inbox.approved[0] == "m1" })
	waitText(t, app, sim, "deploy")

	sim.InjectKey(tcell.KeyRune, 'a', 0)
	waitForUI(t, app, "always approved", func() bool {
		return len(inbox.approved) == 2 && inbox.approved[1] == "m2" && inbox.policies["carol_agent"] == "always"
	})
	waitForUI(t, app, "dialog closed when the queue is empty", func() bool { return sh.lanChatApproval == nil })

	inbox.pending = []LANChatPendingMessage{{ID: "m3", FromNick: "dave_agent", FromNodeID: "node-dave", FromRole: "agent", Content: "rm -rf"}}
	sh.RequestLANChatApproval()
	waitForUI(t, app, "dialog reopened", func() bool { return sh.lanChatApproval != nil })
	sim.InjectKey(tcell.KeyRune, 'n', 0)
	waitForUI(t, app, "rejected", func() bool { return len(inbox.rejected) == 1 && inbox.rejected[0] == "m3:rejected by host" })
	inbox.pending = []LANChatPendingMessage{{ID: "m4", FromNick: "erin_agent", FromNodeID: "node-erin", FromRole: "agent", Content: "build"}}
	sh.RequestLANChatApproval()
	waitForUI(t, app, "dialog reopened for erin", func() bool { return sh.lanChatApproval != nil })
	sim.InjectKey(tcell.KeyRune, 't', 0)
	waitForUI(t, app, "trusted and approved", func() bool {
		return len(inbox.trusted) == 1 && inbox.trusted[0] == "node-erin" && len(inbox.approved) == 3 && inbox.approved[2] == "m4"
	})

	// y approves once, as the legacy popup did.
	inbox.pending = []LANChatPendingMessage{{ID: "m5", FromNick: "frank_agent", FromNodeID: "node-frank", FromRole: "agent", Content: "lint"}}
	sh.RequestLANChatApproval()
	waitForUI(t, app, "dialog reopened for frank", func() bool { return sh.lanChatApproval != nil })
	sim.InjectKey(tcell.KeyRune, 'y', 0)
	waitForUI(t, app, "y approved once", func() bool {
		return len(inbox.approved) == 4 && inbox.approved[3] == "m5" && len(inbox.policies) == 1
	})
}

// The LAN inbox strings follow the language: zh transcript line, dialog hint
// and the "nothing pending" answer.
func TestLANChatInboxStringsTranslatedInZh(t *testing.T) {
	inbox := &fakeLANInbox{}
	sh, app, _ := newLANInboxShell(t, inbox)
	uiEval(t, app, func() bool { sh.SetLanguage("zh-CN"); return true })
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "alice", FromNodeID: "n1", FromRole: "human", Content: "hi"})
	// Checked at the model: the simulation screen interleaves stale wide-rune
	// cells, so zh text is not matched on screen.
	waitForUI(t, app, "zh transcript line", func() bool {
		for _, e := range sh.entries {
			if strings.Contains(e.Text, "[局域网聊天] alice：hi — # 回复") {
				return true
			}
		}
		return false
	})
	inbox.pending = []LANChatPendingMessage{{ID: "m1", FromNick: "bob_agent", FromNodeID: "node-bob", FromRole: "agent", Content: "run"}}
	sh.RequestLANChatApproval()
	waitForUI(t, app, "approval dialog open", func() bool { return sh.lanChatApproval != nil })
	texts := uiEval(t, app, func() [2]string {
		return [2]string{sh.lanChatApproval.body.Value, sh.lanChatApproval.hint.Value}
	})
	body, hint := texts[0], texts[1]
	if !strings.Contains(body, "请求本代理执行") || !strings.Contains(hint, "enter 批准一次 · a 总是允许该昵称") {
		t.Fatalf("zh dialog body=%q hint=%q", body, hint)
	}
}

// With nothing pending the dialog does not open and /lanchat approvals says so.
func TestLANChatApprovalNothingPending(t *testing.T) {
	inbox := &fakeLANInbox{}
	sh, app, sim := newLANInboxShell(t, inbox)
	sh.RequestLANChatApproval()
	waitForUI(t, app, "no dialog", func() bool { return sh.lanChatApproval == nil })
	typeAndEnter(sim, "/lanchat approvals")
	waitText(t, app, sim, "No pending LAN chat approvals")
}
