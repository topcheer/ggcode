package main

import (
	"fmt"

	"github.com/topcheer/ggcode/internal/lanchat"
)

// peerSeatLanChatSink gives a Room seat the LAN chat surface the home shell
// has, over the process's one hub (seat LAN surface audit 2026-12-31, G3).
// Before this the seat's Options.LANChat was nil, so /lanchat approvals said
// "No pending LAN chat approvals" while /lanchat status counted them, and "#"
// chat answered "LAN chat is unavailable in this session."
//
// The hub callbacks stay the home shell's: receipts and the human DM inbox are
// process-wide by design, and a second SetCallbacks would replace them. This
// adapter adds only the seat's approval and send surface. Approvals prefer the
// home sink (same hub, same Room relay, same receipt arming); without one - a
// seat built before the home sink exists, or a test - the same
// lanChatDispatchApproved path runs with the seat's own shell as the
// local-turn fallback.
type peerSeatLanChatSink struct {
	*tui2LanChatSink
	home *tui2LanChatSink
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
	return &peerSeatLanChatSink{tui2LanChatSink: inner, home: h.deps.lanChatSink}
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
