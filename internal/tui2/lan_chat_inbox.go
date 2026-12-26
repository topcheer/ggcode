package tui2

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// LAN chat inbox: inbound human messages from the LAN, the unread counter
// with the "#" reply prefill, and the approval dialog for peer agents' DMs.
// The legacy TUI registered the hub's callbacks (lanchat_panel.go,
// chat_mode.go); tui2 only wired auto-approval, so a peer's message was
// invisible unless the user opened /lanchat and a pending agent DM expired
// unreplied (tui2-retirement audit S4#33, S4#35, F7).

// LANChatPendingMessage is a peer's agent DM waiting for this seat's approval.
type LANChatPendingMessage struct {
	ID         string
	FromNick   string
	FromNodeID string
	FromRole   string
	Content    string
	Received   time.Time
}

// LANChatInboxSink is a LANChatSink that also exposes the hub's approval
// queue for peer agents' DMs.
type LANChatInboxSink interface {
	LANChatSink
	PendingAgentMessages() []LANChatPendingMessage
	ApproveAgentMessage(id string) error
	RejectAgentMessage(id, reason string) error
	// SetPeerApprovalPolicy ("always" or "" for ask) is keyed by nick.
	SetPeerApprovalPolicy(nick, policy string)
	TrustPeer(nodeID string, trusted bool)
}

// LANChatInboundMessage is a message the hub delivered to this seat.
type LANChatInboundMessage struct {
	FromNick   string
	FromNodeID string
	FromRole   string
	Content    string
	// ToAgent marks a DM addressed to this seat's agent: it goes through the
	// auto-approve or approval path, not the human inbox.
	ToAgent bool
}

// InboundLANChat shows a peer's human message in the transcript and counts it
// as unread until the user replies with "#". Called from the hub's onMessage
// callback; safe off the UI thread.
func (s *Shell) InboundLANChat(msg LANChatInboundMessage) {
	if s == nil || msg.ToAgent {
		return
	}
	s.ui(func() {
		nick := strings.TrimSpace(msg.FromNick)
		if nick == "" {
			nick = "(unknown)"
		}
		s.lanChatUnread++
		s.lanChatLastSender = msg
		// An unread LAN message is a pending inbox item (U2) until the user
		// replies ("#") or opens the LAN panel; the counter above stays the
		// reply-prefill state (#6185).
		s.lanChatSeq++
		s.inboxAddNow(InboxItem{
			ID: fmt.Sprintf("lan_dm:%s:%d", msg.FromNodeID, s.lanChatSeq), Kind: InboxLANDM,
			Title:  nick,
			Detail: compactOneLine(msg.Content, 200),
			Open:   func() { s.prefillLANChatReplyTo(msg) },
		})
		s.appendEntry(&Entry{Kind: EntrySystem, Text: fmt.Sprintf(s.trUI("[LAN Chat] %s: %s — # to reply"), nick, msg.Content)}, true)
		s.updateHeaderHint()
		s.toast("LAN chat \u00b7 "+nick, s.theme.Accent)
	})
}

// lanChatEventLimit bounds the LAN chat event log shown in the panel;
// lanChatEventLineRunes bounds one line of it.
const (
	lanChatEventLimit     = 50
	lanChatEventLineRunes = 400
)

// InboundLANChatEvent records a receipt line (delivered /
// approved / completed) in two places the legacy TUI had: the LAN chat panel's
// Events section and the main transcript as a system row (the legacy
// chat-mode buffer showed both messages and these lines together,
// tui2-retirement audit S4#34). Presence rows (peer online / offline, nick
// change) used to ride the same intake; the host no longer forwards them
// (owner decision, 2026-12-26). They never become inbox items - a receipt is a
// confirmation, not something that waits on the user - and they leave the LAN
// unread counter alone.
func (s *Shell) InboundLANChatEvent(text string) {
	if s == nil {
		return
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	// Receipt reasons come from the network (handlers.go accepts up to 1 MiB);
	// the panel needs a line, not a payload.
	if r := []rune(text); len(r) > lanChatEventLineRunes {
		text = string(r[:lanChatEventLineRunes]) + "…"
	}
	s.ui(func() {
		s.lanChatEvents = append(s.lanChatEvents, text)
		if len(s.lanChatEvents) > lanChatEventLimit {
			s.lanChatEvents = append([]string(nil), s.lanChatEvents[len(s.lanChatEvents)-lanChatEventLimit:]...)
		}
		// Transcript row without a forced scroll: the list keeps following
		// while the user is at the bottom, and someone reading history is not
		// yanked down by a notice (TestLANChatEventFollowsOnlyAtBottom).
		s.appendEntry(&Entry{Kind: EntrySystem, Text: text, Done: true}, false)
	})
}

// InboundLANChatEventf is InboundLANChatEvent for a notice the host composes
// from a template: the template is translated in the shell's language (the
// zh catalog keys on the English wording) and the args fill it, so the
// receipt rows are not English-only while the DM row was translated already
// (#6219 review). An empty template records nothing.
func (s *Shell) InboundLANChatEventf(template string, args ...any) {
	if s == nil || template == "" {
		return
	}
	s.InboundLANChatEvent(fmt.Sprintf(s.trUI(template), args...))
}

// lanChatEventsSection renders the newest events first for the panel.
func (s *Shell) lanChatEventsSection() string {
	if len(s.lanChatEvents) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Events (newest first)\n")
	for i := len(s.lanChatEvents) - 1; i >= 0; i-- {
		b.WriteString(s.lanChatEvents[i])
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

// LanChatEventsText is the panel's Events section for callers outside the
// shell (the host's end-to-end tests read it to prove a row was not filed).
func (s *Shell) LanChatEventsText() string {
	if s == nil {
		return ""
	}
	return s.lanChatEventsSection()
}

// prefillLANChatReply addresses the last sender and clears the counter.
func (s *Shell) prefillLANChatReply() {
	if s.lanChatUnread == 0 {
		return
	}
	s.clearLANChatUnread()
	s.prefillLANChatReplyTo(s.lanChatLastSender)
}

// prefillLANChatReplyTo addresses one sender (the "#" path for the last one,
// the inbox's open action for any unread message).
func (s *Shell) prefillLANChatReplyTo(msg LANChatInboundMessage) {
	s.clearLANChatUnread()
	nick := strings.TrimSpace(msg.FromNick)
	if nick == "" {
		return
	}
	s.composer.SetValue("@" + nick + " ")
}

// clearLANChatUnread zeroes the counter and resolves the LAN inbox items
// (every unread message counts as read once the user is in the LAN panel or
// replying).
func (s *Shell) clearLANChatUnread() {
	s.lanChatUnread = 0
	s.inboxResolveKindNow(InboxLANDM, nil)
	s.updateHeaderHint()
}

// syncLANApprovalItems mirrors the hub's pending peer-DM queue into the inbox:
// every pending request is an item (dedupe keeps re-adds cheap), a request
// that left the queue (decided here or expired) resolves its item. The hub
// pushes new requests but not expirations, so a lan_dm_approval that lapses
// there resolves on the next sync only - the next request, or the user
// opening the surface (/lanchat approvals, the item's open), which is why
// OpenLANChatApprovals syncs before anything else: a lapsed item self-heals
// on open.
func (s *Shell) syncLANApprovalItems() {
	inbox := s.lanChatInbox()
	pending := map[string]bool{}
	if inbox != nil {
		for _, p := range inbox.PendingAgentMessages() {
			p := p
			pending["lan_dm_approval:"+p.ID] = true
			nick := p.FromNick
			if nick == "" {
				nick = "(unknown)"
			}
			s.inboxAddNow(InboxItem{
				ID: "lan_dm_approval:" + p.ID, Kind: InboxLANDMApproval,
				Title:  fmt.Sprintf(s.trUI("%s asks this agent"), nick),
				Detail: compactOneLine(p.Content, 200),
				Open:   func() { s.OpenLANChatApprovals() },
			})
		}
	}
	s.inboxResolveKindNow(InboxLANDMApproval, func(item InboxItem) bool { return !pending[item.ID] })
}

type lanChatApprovalState struct {
	dialog *widgets.Dialog
	body   *widgets.Text
	hint   *widgets.Text
	idx    int
}

// RequestLANChatApproval opens (or refreshes) the approval dialog for peer
// agents' DMs. Called from the hub's onApprovalReq callback.
func (s *Shell) RequestLANChatApproval() {
	if s == nil {
		return
	}
	s.ui(func() {
		s.syncLANApprovalItems()
		if st := s.lanChatApproval; st != nil {
			s.refreshLANChatApproval(st)
			return
		}
		if s.approval != nil || s.liveTopLayer() != nil {
			// A tool approval or another dialog has the floor; the request
			// stays pending in the hub and /lanchat approvals reopens it.
			s.toast(s.trUI("LAN chat approval waiting \u00b7 /lanchat approvals"), s.theme.Warning)
			return
		}
		s.openLANChatApproval()
	})
}

func (s *Shell) lanChatInbox() LANChatInboxSink {
	if s == nil || s.lanChat == nil {
		return nil
	}
	inbox, ok := s.lanChat.(LANChatInboxSink)
	if !ok {
		return nil
	}
	return inbox
}

func (s *Shell) openLANChatApproval() {
	inbox := s.lanChatInbox()
	if inbox == nil || len(inbox.PendingAgentMessages()) == 0 {
		return
	}
	th := s.theme
	var st *lanChatApprovalState
	cleanup := func() {
		if s.lanChatApproval == st {
			s.lanChatApproval = nil
		}
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "lanchat-approval",
		Title:       s.trUI("LAN chat \u00b7 approval"),
		Width:       72,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Warning},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	dlg.Body.Style.Gap = 1
	body := widgets.NewText("lanchat.approval.body", widgets.TextOptions{
		Style: core.Style{Fg: th.Text},
		Wrap:  textutil.WrapWord,
	})
	dlg.Body.AddChild(body.Node)
	hint := widgets.NewText("lanchat.approval.hint", widgets.TextOptions{
		Text:  s.trUI("enter approve once \u00b7 a always for nick \u00b7 t trust node \u00b7 n reject \u00b7 \u2191\u2193 browse \u00b7 esc later"),
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	dlg.Body.AddChild(hint.Node)
	// hint is kept for tests and for a language switch while open.
	btn := func(id, label string, style core.Style, fn func()) *widgets.Button {
		b := widgets.NewButton(id, widgets.ButtonOptions{
			Label: label, Style: style, Hover: style, Padding: core.Symmetric(0, 1), OnClick: fn,
		})
		dlg.Footer.AddChild(b.Node)
		return b
	}
	once := btn("lanchat.approval.once", s.trUI("Approve"), core.Style{Fg: th.Bg, Bg: th.Success, Bold: true}, nil)
	always := btn("lanchat.approval.always", s.trUI("Always"), core.Style{Fg: th.Text, Bg: th.Panel}, nil)
	trust := btn("lanchat.approval.trust", s.trUI("Trust node"), core.Style{Fg: th.Text, Bg: th.Panel}, nil)
	reject := btn("lanchat.approval.reject", s.trUI("Reject"), core.Style{Fg: th.Bg, Bg: th.Danger, Bold: true}, nil)
	btn("lanchat.approval.later", s.trUI("Later"), core.Style{Fg: th.Text, Bg: th.Panel}, func() { dlg.Close() })

	st = &lanChatApprovalState{dialog: dlg, body: body, hint: hint}
	once.OnClick = func() { s.resolveLANChatApproval(st, lanChatApproveOnce) }
	always.OnClick = func() { s.resolveLANChatApproval(st, lanChatApproveAlways) }
	trust.OnClick = func() { s.resolveLANChatApproval(st, lanChatApproveTrust) }
	reject.OnClick = func() { s.resolveLANChatApproval(st, lanChatReject) }
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		switch ev.Key {
		case core.KeyEsc:
			dlg.Close()
			return true
		case core.KeyEnter:
			s.resolveLANChatApproval(st, lanChatApproveOnce)
			return true
		case core.KeyUp:
			if st.idx > 0 {
				st.idx--
			}
			s.renderLANChatApproval(st)
			return true
		case core.KeyDown:
			if st.idx < len(inbox.PendingAgentMessages())-1 {
				st.idx++
			}
			s.renderLANChatApproval(st)
			return true
		case core.KeyRune:
			switch ev.Rune {
			case 'a', 'A':
				s.resolveLANChatApproval(st, lanChatApproveAlways)
				return true
			case 'y', 'Y':
				// The legacy popup also accepted y (lanchat_panel.go).
				s.resolveLANChatApproval(st, lanChatApproveOnce)
				return true
			case 't', 'T':
				s.resolveLANChatApproval(st, lanChatApproveTrust)
				return true
			case 'n', 'N', 'r', 'R':
				s.resolveLANChatApproval(st, lanChatReject)
				return true
			}
		}
		return false
	}
	s.lanChatApproval = st
	s.syncLANApprovalItems()
	s.renderLANChatApproval(st)
	s.SetStatus(s.trUI("LAN chat approval"))
	r := route.Route{Kind: route.Dialog, ID: "lanchat.approval"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: once.Node, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}

func (s *Shell) renderLANChatApproval(st *lanChatApprovalState) {
	inbox := s.lanChatInbox()
	pending := []LANChatPendingMessage{}
	if inbox != nil {
		pending = inbox.PendingAgentMessages()
	}
	if st.idx >= len(pending) {
		st.idx = len(pending) - 1
	}
	if st.idx < 0 {
		st.body.SetText(s.trUI("No pending requests."))
		return
	}
	p := pending[st.idx]
	nick := p.FromNick
	if nick == "" {
		nick = "(unknown)"
	}
	role := p.FromRole
	if role == "" {
		role = "agent"
	}
	text := fmt.Sprintf(s.trUI("%s (%s, node %s) asks this agent:\n\n%s"), nick, role, shortNodeID(p.FromNodeID), p.Content)
	if len(pending) > 1 {
		text += fmt.Sprintf(s.trUI("\n\n%d of %d pending"), st.idx+1, len(pending))
	}
	st.body.SetText(text)
	st.body.Node.MarkDirty()
}

// shortNodeIDLen is how much of a node id the approval dialog shows.
const shortNodeIDLen = 12

func shortNodeID(id string) string {
	if len(id) > shortNodeIDLen {
		return id[:shortNodeIDLen]
	}
	return id
}

type lanChatApprovalAction int

const (
	lanChatApproveOnce lanChatApprovalAction = iota
	lanChatApproveAlways
	lanChatApproveTrust
	lanChatReject
)

func (s *Shell) resolveLANChatApproval(st *lanChatApprovalState, action lanChatApprovalAction) {
	inbox := s.lanChatInbox()
	if inbox == nil {
		st.dialog.Close()
		return
	}
	pending := inbox.PendingAgentMessages()
	if st.idx < 0 || st.idx >= len(pending) {
		// The request expired while the dialog was open.
		s.refreshLANChatApproval(st)
		return
	}
	p := pending[st.idx]
	var err error
	switch action {
	case lanChatApproveOnce:
		err = inbox.ApproveAgentMessage(p.ID)
	case lanChatApproveAlways:
		inbox.SetPeerApprovalPolicy(p.FromNick, "always")
		err = inbox.ApproveAgentMessage(p.ID)
	case lanChatApproveTrust:
		inbox.TrustPeer(p.FromNodeID, true)
		err = inbox.ApproveAgentMessage(p.ID)
	case lanChatReject:
		err = inbox.RejectAgentMessage(p.ID, "rejected by host")
	}
	if err != nil {
		s.toast("LAN chat approval failed: "+err.Error(), s.theme.Danger)
	} else {
		s.inboxResolveNow("lan_dm_approval:" + p.ID)
	}
	s.SetStatus(func() string {
		switch action {
		case lanChatReject:
			return s.trUI("LAN chat request rejected")
		case lanChatApproveAlways:
			return fmt.Sprintf(s.trUI("Always approving %s"), p.FromNick)
		case lanChatApproveTrust:
			return fmt.Sprintf(s.trUI("Trusted node %s"), shortNodeID(p.FromNodeID))
		default:
			return fmt.Sprintf(s.trUI("Approved %s"), p.FromNick)
		}
	}())
	s.refreshLANChatApproval(st)
}

// refreshLANChatApproval re-reads the queue after a decision or a new
// request; the dialog closes when nothing is pending.
func (s *Shell) refreshLANChatApproval(st *lanChatApprovalState) {
	s.syncLANApprovalItems()
	inbox := s.lanChatInbox()
	if inbox == nil || len(inbox.PendingAgentMessages()) == 0 {
		st.dialog.Close()
		return
	}
	if st.idx >= len(inbox.PendingAgentMessages()) {
		st.idx = 0
	}
	s.renderLANChatApproval(st)
}

// LANChatApprovalOpen reports whether the approval dialog is on screen.
func (s *Shell) LANChatApprovalOpen() bool { return s != nil && s.lanChatApproval != nil }

// OpenLANChatApprovals is the "/lanchat approvals" entry: opens the dialog
// when requests are pending, otherwise says so.
func (s *Shell) OpenLANChatApprovals() {
	// Sync before the early returns: a request that lapsed in the hub leaves
	// its item behind until the next sync, and opening the surface is the
	// user's way of asking "what is pending" - the answer must be the hub's,
	// not the stale item's.
	s.syncLANApprovalItems()
	if s.liveTopLayer() != nil {
		s.toast(s.trUI("LAN chat approval waiting \u00b7 /lanchat approvals"), s.theme.Warning)
		return
	}
	inbox := s.lanChatInbox()
	if inbox == nil || len(inbox.PendingAgentMessages()) == 0 {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("No pending LAN chat approvals.")}, true)
		s.SetStatus(s.trUI("No LAN chat approvals"))
		return
	}
	s.openLANChatApproval()
}
