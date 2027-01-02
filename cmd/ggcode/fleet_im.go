package main

import (
	"strings"
	"sync"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/im"
	imagepkg "github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/webui"
)

// IM = Room (peer-agents US9): the process's IM gateway speaks to the
// process's Room. This file is the whole seam - the RoomBridge over
// *peers.Fleet, the relay's feed of Room events and the per-agent approval
// bridges - plus the hook in startFleet (fleet_ui.go) that installs it.
// internal/im never imports the fleet or the TUI: it only calls RoomBridge.

// fleetIM is the IM side of the fleet: the relay installed on the process's
// IM manager and the fleet it mirrors. It is the relay's RoomBridge.
type fleetIM struct {
	mgr   *im.Manager
	relay *im.RoomRelay
	fleet *peers.Fleet
	host  *peerHost
	ui    *fleetUI

	statusMu sync.Mutex
	status   map[string]string // each agent's status as last seen: the finished / failed rows come from the transitions
}

// newFleetIM installs the Room relay on mgr: from now on every adapter bound
// to this process talks to the Room (one account = one gateway). The relay
// emits through its own emitter over the same manager, so the adapters'
// output modes and language apply to the relayed digests too.
func newFleetIM(mgr *im.Manager, fleet *peers.Fleet, host *peerHost, ui *fleetUI) *fleetIM {
	f := &fleetIM{mgr: mgr, fleet: fleet, host: host, ui: ui}
	if host != nil && host.ui == nil {
		host.ui = ui // the panels agentShell resolves seats through
	}
	f.attach()
	return f
}

// attach installs a fresh relay on the manager (Room mode on).
func (f *fleetIM) attach() {
	lang := f.mgr.Language()
	f.relay = im.NewRoomRelay(f, im.NewIMEmitter(f.mgr, lang, f.fleet.HostWorkspace()), im.ToolLanguage(lang))
	f.mgr.SetRoom(f.relay)
	debug.Log("peers", "im = room: relay installed for %s", f.fleet.HostWorkspace())
}

// detach removes the relay (Room mode closed): the legacy single-agent relay
// takes over again - a chat talks to the process's active session. It used to
// stay installed after /room close, posting into a reset Room nobody read
// (owner report 2026-12-29: the IM stayed dead until restart).
func (f *fleetIM) detach() {
	if f.relay != nil {
		f.relay.Close()
		f.relay = nil
	}
	f.mgr.SetRoom(nil)
	debug.Log("peers", "im = room: relay removed")
}

// AgentForSession implements im.RoomBridge: the id the chat addresses the
// roster agent by - the agent that runs the session a chat was bound to, as
// humans and models read it (its seat id; the Room resolves it).
func (f *fleetIM) AgentForSession(sessionID string) (string, bool) {
	if sessionID == "" {
		return "", false
	}
	for _, a := range f.fleet.Agents() {
		if a.SessionID == sessionID {
			return f.fleet.SeatID(a.Name), true
		}
	}
	return "", false
}

// onFleetEvent feeds one fleet event to the relay: Room posts become IM
// digests and an agent's status change becomes a "[room] x finished / failed"
// row; the other kinds (roster, board, focus) are the clients' business.
func (f *fleetIM) onFleetEvent(ev peers.FleetEvent) {
	if f == nil || f.relay == nil {
		return
	}
	switch ev.Kind {
	case peers.EventRoomPost:
		switch d := ev.Data.(type) {
		case peers.RoomPostData:
			f.relay.Post(imRoomPost(f.fleet, ev.Cursor, d))
		case *peers.RoomPostData:
			if d != nil {
				f.relay.Post(imRoomPost(f.fleet, ev.Cursor, *d))
			}
		}
	case peers.EventAgentStatus:
		var st peers.AgentStatusData
		switch d := ev.Data.(type) {
		case peers.AgentStatusData:
			st = d
		case *peers.AgentStatusData:
			if d == nil {
				return
			}
			st = *d
		default:
			return
		}
		if row := f.statusRow(ev.Agent, st); row != "" {
			f.relay.Notice(row)
		}
	}
}

// statusRow is the digest row for an agent's status change - "x finished"
// when a working agent went idle, "x failed: <reason>" when it failed - and
// "" for the transitions that are noise (idle -> working, the first status
// seen, a departure). Without it a working agent is silent over IM until it
// speaks, which can be minutes. The agent is named by its seat id.
func (f *fleetIM) statusRow(agent string, st peers.AgentStatusData) string {
	f.statusMu.Lock()
	if f.status == nil {
		f.status = map[string]string{}
	}
	prev := f.status[agent]
	f.status[agent] = st.Status
	f.statusMu.Unlock()
	if prev != peers.StatusWorking {
		return ""
	}
	name := f.fleet.SeatID(agent)
	switch st.Status {
	case peers.StatusIdle:
		return name + " finished"
	case peers.StatusFailed:
		if reason := strings.Join(strings.Fields(st.Reason), " "); reason != "" {
			return name + " failed: " + reason
		}
		return name + " failed"
	}
	return ""
}

// imRoomPost converts one room_post event into the relay's RoomPost: the
// speaker is named by its seat id (what humans and models read for it); the
// roster role feeds the name_role prefix only where the id does not already
// carry one (the Room agent is shown as "host", the way the agents list
// shows it).
func imRoomPost(fleet *peers.Fleet, id int64, d peers.RoomPostData) im.RoomPost {
	from, role := d.From, ""
	if fleet != nil {
		if info, ok := fleet.AgentInfo(d.From); ok {
			role = info.Role
			if info.Role == peers.RoleRoom {
				role = "host"
			} else if info.SeatID != "" && info.SeatID != info.Name {
				// A seat's id is its nick_role agent nick: no second role.
				from, role = info.SeatID, ""
			}
		}
	}
	return im.RoomPost{ID: id, From: from, Role: role, Kind: string(d.Kind), Text: d.Text,
		Mentions: d.Mentions, InReplyTo: d.InReplyTo, Urgent: d.Urgent, Images: d.Images}
}

// HumanSay implements im.RoomBridge: the same path the Room composer uses.
func (f *fleetIM) HumanSay(text string) (int64, error) {
	m, err := f.fleet.HumanSay(text)
	return m.ID, err
}

// AttachmentsDir implements im.RoomImageBridge: the Room's attachments
// directory under its data dir, where the relay saves the images of an IM
// message (image.SaveAttachment) before the post names them.
func (f *fleetIM) AttachmentsDir() string { return imagepkg.AttachmentsDir(f.fleet.RoomDir()) }

// HumanSayImages implements im.RoomImageBridge: the composer's paste path -
// the post carries the image paths, every seat it wakes reads them.
func (f *fleetIM) HumanSayImages(text string, images []string) (int64, error) {
	m, err := f.fleet.HumanSayImages(text, images)
	return m.ID, err
}

// HumanReplyImages implements im.RoomImageBridge: the threaded answer with
// its images.
func (f *fleetIM) HumanReplyImages(text string, images []string, replyTo int64) (int64, error) {
	m, err := f.fleet.HumanReplyImages(text, images, replyTo)
	return m.ID, err
}

// HumanReply implements im.RoomBridge: the human's threaded answer.
func (f *fleetIM) HumanReply(text string, replyTo int64) (int64, error) {
	m, err := f.fleet.Room().PostReply(peers.Human, text, replyTo)
	return m.ID, err
}

// Agents implements im.RoomBridge: the roster, the Room agent as "host", every
// agent named by its seat id (ID) for the lines the relay prints.
func (f *fleetIM) Agents() []im.RoomAgent {
	agents := f.fleet.Agents()
	out := make([]im.RoomAgent, 0, len(agents))
	for _, a := range agents {
		role := a.Role
		if a.IsRoom() {
			role = "host"
		}
		out = append(out, im.RoomAgent{Name: a.Name, ID: f.fleet.SeatID(a.Name), Role: role, Status: a.Status})
	}
	return out
}

// ResolveApproval implements im.RoomBridge: the answer goes to the agent's
// own shell (its panel, or the home shell for home) by request id.
func (f *fleetIM) ResolveApproval(agent, id, decision string) bool {
	sh := f.shell(agent)
	if sh == nil {
		return false
	}
	switch decision {
	case im.RoomDecisionAllow:
		return sh.ResolveApprovalByID(id, permission.Allow, false)
	case im.RoomDecisionAlways:
		return sh.ResolveApprovalByID(id, permission.Allow, true)
	case im.RoomDecisionDeny:
		return sh.ResolveApprovalByID(id, permission.Deny, false)
	}
	return false
}

// shell returns the agent's shell: a peer's mounted panel, the home shell,
// or nil when the agent has no seat.
func (f *fleetIM) shell(name string) *tui2.Shell {
	if f == nil {
		return nil
	}
	return f.host.agentShell(name)
}

// agentShell returns the agent's shell: a peer's mounted panel, the home
// shell for home, or nil when the agent has no seat.
func (h *peerHost) agentShell(name string) *tui2.Shell {
	if h == nil {
		return nil
	}
	if h.ui != nil {
		if sh, _, ok := h.ui.panel(name); ok {
			return sh
		}
	}
	if name == homeAgentName && h.homeShell != nil {
		return h.homeShell()
	}
	return nil
}

// agentApprovalBridge is the tui2.ApprovalBridge of one agent's shell: with a
// Room over IM the relay numbers the request under the agent's name and the
// numbered reply resolves it on the agent's shell; the mobile share gets the
// per-agent card (tasks.md #19) and the browser tabs the card named after the
// agent (US10). A hidden panel opens its approval dialog on its own frame
// whenever one of these surfaces is live (IsForeground, peer_seat.go).
type agentApprovalBridge struct {
	agent string
	host  *peerHost
	// emitter / private: the agent's own chat (im.BindAgentSession). With
	// one bound, its approvals go to that chat the legacy way (the prompt
	// the agent's standalone instance always sent, answered by its own
	// shell); otherwise to the Room relay's numbered cards.
	emitter *im.IMEmitter
	private func() bool
	lang    string
}

// relay is the process's Room relay right now: the relay is replaced on
// /room close -> /room, and a pointer kept from build time went stale -
// it sent numbered cards into the old relay that the new one could not
// answer (research 2026-12-29, Q5.2).
func (b *agentApprovalBridge) relay() *im.RoomRelay {
	if b == nil || b.host == nil {
		return nil
	}
	return b.host.imRoom()
}

func (b *agentApprovalBridge) ownChat() bool {
	return b != nil && b.emitter != nil && b.private != nil && b.private()
}

func (b *agentApprovalBridge) ApprovalRequested(id, toolName, input string) {
	if b == nil || b.host == nil {
		return
	}
	if b.ownChat() {
		_ = b.emitter.EmitCriticalText(im.FormatApprovalRequest(tui2IMLanguage(b.lang), toolName, input))
	} else if r := b.relay(); r != nil {
		r.ApprovalRequested(b.agent, id, toolName, input)
	}
	if br := b.host.tunnelBroker(); br != nil {
		br.PushAgentApproval(b.agent, id, toolName, input)
	}
	if w := b.host.webuiBridge(); w != nil {
		w.PublishInteraction(webui.InteractionEvent{
			Agent: b.agent, Kind: webui.InteractionKindApproval, ID: id, ToolName: toolName, Input: input,
		})
	}
}

func (b *agentApprovalBridge) ApprovalResolved(id, toolName, decision string) {
	if b == nil || b.host == nil {
		return
	}
	if b.ownChat() {
		if msg := im.FormatApprovalResult(tui2IMLanguage(b.lang), toolName, decision); msg != "" {
			_ = b.emitter.EmitText(msg)
		}
	} else if r := b.relay(); r != nil {
		r.ApprovalResolved(b.agent, id, toolName, decision)
	}
	if br := b.host.tunnelBroker(); br != nil {
		br.PushAgentApprovalResolved(b.agent, id, decision)
	}
	if w := b.host.webuiBridge(); w != nil {
		w.ResolveInteraction(webui.InteractionKindApproval, id, decision)
	}
}

// approvalBridgeFor returns the approval bridge of agent's shell: the IM
// relay when the process has a Room over IM, plus the mobile and browser
// mirrors (a no-op bridge without any of them, so every seat behaves the
// same).
func (h *peerHost) approvalBridgeFor(agent string, seat *peerSeat) tui2.ApprovalBridge {
	b := &agentApprovalBridge{agent: agent, host: h}
	if seat != nil && seat.imEmitter != nil {
		b.emitter = seat.imEmitter
		b.lang = seat.cfg.Language
		b.private = func() bool {
			mgr := h.deps.imMgr
			return mgr != nil && seat.ag != nil && mgr.SessionHasActiveBinding(seat.ag.SessionID())
		}
	}
	return b
}

// remoteBound reports whether a human outside the terminal can answer an
// approval right now: over IM (the Room relay is installed), on the phone
// (an active mobile share) or in a browser (the hosted WebUI). A hidden
// panel then opens its approval dialog right away - on its own hidden frame,
// as the home panel always did - so the request reaches them instead of
// waiting for someone to open the panel (fleet_ui.go ShowAgent / ResumeApprovals
// still work for the terminal).
func (h *peerHost) remoteBound() bool {
	if h.imRoom() != nil {
		return true
	}
	if h.deps.shareBroker != nil && h.deps.shareBroker() != nil {
		return true
	}
	return h.webuiBridge() != nil
}

// webuiBridge is the home chat bridge of the hosted WebUI (nil without one).
func (h *peerHost) webuiBridge() *webui.TUIChatBridge {
	if h == nil || h.deps.webuiBridge == nil {
		return nil
	}
	return h.deps.webuiBridge()
}

// imRoom is the process's Room relay over IM (fleet_im.go, installed by the
// startFleet hook); nil without an IM manager or without a fleet.
func (h *peerHost) imRoom() *im.RoomRelay {
	if h == nil || h.deps.imMgr == nil {
		return nil
	}
	return h.deps.imMgr.Room()
}

// imBound reports whether a remote human can answer over IM (the Room relay
// is installed).
func (h *peerHost) imBound() bool { return h.imRoom() != nil }
