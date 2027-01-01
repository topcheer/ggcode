package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/tui2"
)

// peerSeatLanChatSink gives a Room seat the LAN chat surface the home shell
// has, over the process's one hub (seat LAN surface audit 2026-12-31, G3).
// Before this the seat's Options.LANChat was nil, so /lanchat approvals said
// "No pending LAN chat approvals" while /lanchat status counted them, and "#"
// chat answered "LAN chat is unavailable in this session."
//
// The hub callbacks are registered once, by the home shell
// (wireOpenTUILanChatInboxRouted), and route by seat: a reply to a seat's DM
// and a receipt for a seat's message land on that seat's shell, never on
// home's human inbox - in Room mode the home agent is an ordinary seat and a
// LAN chat reply goes back to whoever asked (owner ruling 2027-01-01). For
// that to be possible a seat's own "#" DM goes out under the seat's LAN
// identity (SendDirect / SendDirectTo), the way its lanchat send does, so the
// hub records the seat as the sender (Hub.SeatForInbound / SeatForReceipt)
// and the peer sees which agent asked. Broadcasts keep the process human
// identity, as the home shell's do. Approvals prefer the home sink (same hub,
// same Room relay, same receipt arming); without one - a seat built before
// the home sink exists, or a test - the same lanChatDispatchApproved path
// runs with the seat's own shell as the local-turn fallback.
type peerSeatLanChatSink struct {
	*tui2LanChatSink
	home *tui2LanChatSink
	// seat is the seat's roster name: the LAN identity its DMs go out under.
	seat string
}

// newPeerSeatLanChatSink wires a seat's LAN chat over the process hub. The
// shell is resolved lazily because wireSeatHostOptions runs before tui2.New
// creates it; the Room relay is resolved per approval so a fleetLAN installed
// after the seat is built is still used.
func newPeerSeatLanChatSink(h *peerHost, s *peerSeat) *peerSeatLanChatSink {
	if h == nil || s == nil {
		return nil
	}
	inner := newTUI2LanChatSink(h.deps.lanchat)
	if inner == nil {
		return nil
	}
	inner.submit = func(text string) string {
		if sh := s.shell; sh != nil {
			return sh.SubmitExternalFromResult("", text)
		}
		return ""
	}
	inner.room = func(msg lanchat.Message) bool {
		return h.deps.fleetLAN.room(msg)
	}
	return &peerSeatLanChatSink{tui2LanChatSink: inner, home: h.deps.lanChatSink, seat: strings.TrimSpace(s.spec.Name)}
}

// SendDirect sends the seat's "#" DM under the seat's own LAN identity, not
// the process human's: the peer sees the agent that asked, the hub records
// the seat as the sender of this message and as the peer's last writer, and
// the reply and the receipts come back to this seat's panel.
func (s *peerSeatLanChatSink) SendDirect(nodeID, role, text string) error {
	return s.sendAsSeat(lanchat.DirectTarget{NodeID: nodeID, Role: role}, text)
}

// SendDirectTo is SendDirect naming an agent of the recipient's process (a
// seat of a peer's Room, by roster name) with to_agent.
func (s *peerSeatLanChatSink) SendDirectTo(nodeID, role, agent, text string) error {
	return s.sendAsSeat(lanchat.DirectTarget{NodeID: nodeID, Role: role, Agent: agent}, text)
}

// sendAsSeat delivers one DM as the seat (hub.SendAsAgentIdentityMsg); with
// no seat name (a host without one) it is the process human's DM, as before.
func (s *peerSeatLanChatSink) sendAsSeat(target lanchat.DirectTarget, text string) error {
	if !s.Available() {
		return fmt.Errorf("LAN chat unavailable")
	}
	if s.seat == "" {
		return s.hub.SendTo(context.Background(), target, text, false)
	}
	_, err := s.hub.SendAsAgentIdentityMsg(context.Background(), s.seat, target, text)
	return err
}

// ApproveAgentMessage dispatches exactly like the home sink's approval path:
// the home sink when the process has one, otherwise the seat's own sink over
// the same hub and the same lanChatDispatchApproved call.
func (s *peerSeatLanChatSink) ApproveAgentMessage(id string) error {
	if s == nil {
		return fmt.Errorf("LAN chat unavailable")
	}
	if s.home != nil && (s.home.room != nil || s.home.submit != nil) {
		return s.home.ApproveAgentMessage(id)
	}
	return s.tui2LanChatSink.ApproveAgentMessage(id)
}

// lanSeatShell resolves a seat's shell for the LAN chat router by roster
// name: the mounted panel's, else the built seat's (a seat whose panel is
// not mounted yet still owns its replies); nil when no seat carries the name,
// so the router falls back to the home shell.
func (h *peerHost) lanSeatShell(name string) *tui2.Shell {
	if h == nil || strings.TrimSpace(name) == "" {
		return nil
	}
	if sh := h.agentShell(name); sh != nil {
		return sh
	}
	h.seatsMu.Lock()
	defer h.seatsMu.Unlock()
	if seat := h.seats[name]; seat != nil {
		return seat.shell
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	for n, seat := range h.seats {
		if strings.EqualFold(strings.TrimSpace(n), lower) {
			return seat.shell
		}
	}
	return nil
}
