package lanchat

import (
	"strings"
	"time"
)

// Seat replies (owner ruling 2027-01-01): in Room mode the home agent is an
// ordinary seat, and a LAN chat reply goes back to whoever asked. The hub is
// the one place that knows which seat of this process sent a DM and to which
// peer, so it keeps two sender-local records - nothing of this travels on the
// wire - and the host's callback layer asks it where an inbound message or
// receipt belongs (SeatForInbound, SeatForReceipt):
//
//   - seatSents: message id -> the seat that sent it, so a receipt for that
//     message (delivered / approved / completed / rejected) is shown in that
//     seat's panel, not in home's.
//   - dmSenders: peer node -> the local sender that last wrote it a DM (a
//     seat's name, "" for the process identity), so a reply from that peer
//     that names no agent - a human's "#" answer typed at the process nick,
//     the only address an older build can prefill - still reaches the seat
//     that asked. A DM the process identity sends (the home human's "#", the
//     home agent's lanchat send) moves the record back to home, so home's own
//     conversations stay home's; the record lapses after seatReplyWindow.
//
// A reply that names a seat outright (Message.ToAgent, a "#" reply to a seat's
// LAN nick on a current build) is routed by that name and needs no record.

// seatReplyWindow is how long after a seat's DM an un-addressed reply from
// the same peer is still that seat's answer. A conversation can run for a
// while, so it is an hour; a peer writing later than that is starting a new
// thread with the process, which is home's. A var for the tests.
var seatReplyWindow = time.Hour

// seatSentCap bounds the message id -> seat record (one entry per DM a seat
// sent; receipts for older messages than this fall back to home's panel).
const seatSentCap = 512

// seatDM is the last local sender a peer was written to: a seat's roster
// name, "" for the process identity (the home agent's or the human's).
type seatDM struct {
	seat string
	at   time.Time
}

// noteSeatSend records that seat (a roster name of this process) sent msg to
// a peer: the message id for its receipts and, for another node, the seat as
// that peer's last sender.
func (h *Hub) noteSeatSend(seat string, msg Message) {
	seat = sanitizePeerMeta(seat, peerMetaMaxRunes)
	if seat == "" || msg.ID == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.noteSeatSentLocked(seat, msg.ID)
	if msg.ToNodeID != "" && msg.ToNodeID != h.nodeID {
		h.noteDMSenderLocked(msg.ToNodeID, seat)
	}
}

// noteProcessSend records that the process identity (the home human's "#" or
// the home agent's send) wrote msg to a peer: home is that peer's last sender
// again, so a reply to it is home's and not the seat that asked before.
func (h *Hub) noteProcessSend(msg Message) {
	if msg.ID == "" || msg.IsBroadcast() || msg.ToNodeID == h.nodeID {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.noteDMSenderLocked(msg.ToNodeID, "")
}

// noteSeatSentLocked is the message id half of noteSeatSend under the lock.
func (h *Hub) noteSeatSentLocked(seat, id string) {
	if h.seatSents == nil {
		h.seatSents = make(map[string]string)
	}
	if _, ok := h.seatSents[id]; !ok {
		h.seatSentOrder = append(h.seatSentOrder, id)
	}
	h.seatSents[id] = seat
	for len(h.seatSentOrder) > seatSentCap {
		delete(h.seatSents, h.seatSentOrder[0])
		h.seatSentOrder = h.seatSentOrder[1:]
	}
}

// noteDMSenderLocked is the peer half under the lock.
func (h *Hub) noteDMSenderLocked(nodeID, seat string) {
	if h.dmSenders == nil {
		h.dmSenders = make(map[string]seatDM)
	}
	h.dmSenders[nodeID] = seatDM{seat: seat, at: time.Now()}
}

// SeatForReceipt returns the seat of this process that sent the message a
// receipt is about ("" when it was the process identity's, a peer's, or a
// message older than the record keeps): the receipt line belongs to that
// seat's panel.
func (h *Hub) SeatForReceipt(r Receipt) string {
	if h == nil || r.MessageID == "" {
		return ""
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.seatSents[r.MessageID]
}

// SeatAddressed returns the seat of this process a message names with
// Message.ToAgent - its roster name, by name or LAN nick - whatever the
// message's role; "" when it names nobody, the home agent (its panel is
// home's) or the Room host. The approval paths' local-turn fallback goes by
// it, so a DM addressed to a seat never starts a home turn.
func (h *Hub) SeatAddressed(msg Message) string {
	if h == nil || strings.TrimSpace(msg.ToAgent) == "" {
		return ""
	}
	seat, _ := h.localSeatByAnyName(msg.ToAgent)
	return seat
}

// SeatForInbound returns the seat of this process an inbound message is the
// answer to - the seat whose panel it belongs to - or "" when it is home's:
//
//   - a DM naming a local agent (Message.ToAgent, the reply a "#" on a
//     current build composes for a seat's LAN nick) is that agent's, unless
//     the name is the home agent's or the Room host's;
//   - a DM naming nobody from a peer a seat of this process last wrote to
//     within seatReplyWindow is that seat's;
//   - a broadcast, a loopback (a seat of this process writing to another),
//     a DM to this process's agent role (the approval paths own it) and a
//     DM from a peer home last wrote to are home's.
//
// FromNick and ToAgent are peer-supplied; the name is only matched against
// this process's own roster, never trusted as an identity.
func (h *Hub) SeatForInbound(msg Message) string {
	if h == nil || msg.IsBroadcast() || msg.ToNodeID != h.nodeID {
		return ""
	}
	if IsNACK(msg) {
		// A NACK (hub_nack.go) names the seat whose DM it answers with ToAgent -
		// the sender's own identity - whatever its role, a loopback included (a
		// seat's DM to a departed seat of this process). The host files it in
		// that seat's panel as a row; it starts no turn.
		return h.SeatAddressed(msg)
	}
	if msg.FromNodeID == h.nodeID || msg.IsDirectToAgent() {
		return ""
	}
	if strings.TrimSpace(msg.ToAgent) != "" {
		return h.SeatAddressed(msg)
	}
	h.mu.RLock()
	last, ok := h.dmSenders[msg.FromNodeID]
	h.mu.RUnlock()
	if !ok || last.seat == "" || time.Since(last.at) > seatReplyWindow {
		return ""
	}
	return last.seat
}

// localSeatByAnyName maps a name or LAN nick to the roster name of the seat
// of this process it identifies - its roster name, its LAN agent nick or its
// nick_role composite; false for the home agent (its panel is home's), the
// Room host and a name outside the roster.
func (h *Hub) localSeatByAnyName(name string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return "", false
	}
	home := strings.ToLower(h.homeAgent)
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, a := range h.agents {
		if !h.rosterRowMatchesLocked(a, lower) {
			continue
		}
		if a.Role == "room" || strings.ToLower(a.Name) == home {
			return "", false
		}
		return a.Name, true
	}
	return "", false
}
