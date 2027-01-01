package lanchat

import (
	"regexp"
	"strings"
	"time"
)

// NACK (owner ruling 2027-01-01): a LAN direct message that names an agent
// the receiving process does not have - a seat that left, a rename, a typo -
// used to wake nobody while the sender saw a transport receipt and waited.
// The receiving Room (peers.LANRelay) now answers the sender with a direct
// message whose content carries a machine head:
//
//	[ggcode nack] id=<message id> agent=<name> at=<nick> roster=<a,b,c> - <sentence>
//
// The prefix is the marker. The head names the DM refused (its id on the
// sender's hub, so the delivery receipt can record the failure), the agent
// the sender named, the LAN nick of the process that has no such agent and
// its roster; the sentence is the receiving host's translation of NACKRowKey,
// for humans and for builds without NACK support - those treat the answer as
// any other agent DM, which is today's behaviour. A build with NACK support:
//
//   - the hub never takes a NACK through the approval path (no turn starts),
//     records the refusal in the sender's receipt trail for the DM it answers
//     (noteNACKLocked: failed, "no agent <name> at <nick>", final) and hands
//     it to the onMessage callback like any plain DM;
//   - the host files it in the panel of the seat it names (ToAgent is the
//     sender's own identity, hub_seat_reply.go) as a system row.
const NACKPrefix = "[ggcode nack] "

// NACKRowKey is the sentence of a NACK and the row the sender's host shows:
// the unknown agent, the nick of the process that lacks it, its roster. A
// catalog key of the host's language (the ten tui2 catalogs).
const NACKRowKey = "not delivered: no agent %s at %s (agents here: %s)"

// NACK is the machine head of a NACK content.
type NACK struct {
	// ID is the refused DM's id on the sender's hub ("" when the receiver
	// did not know it): the sender's receipt trail records the failure under
	// it.
	ID     string
	Agent  string   // the agent the sender named
	At     string   // the LAN nick of the process that has no such agent
	Roster []string // that process's agents, roster order
}

// nackHeadRE reads the head; the sentence after " - " is optional.
var nackHeadRE = regexp.MustCompile(`^\[ggcode nack\] id=(\S*) agent=(\S*) at=(\S*) roster=(\S*)(?: - (.*))?$`)

// nackToken keeps one header value a single token: peer meta sanitized and
// spaces dropped, so a peer-supplied name cannot blur the head's grammar.
func nackToken(s string) string {
	return strings.ReplaceAll(sanitizePeerMeta(s, peerMetaMaxRunes), " ", "")
}

// Content is the LAN content of the NACK: the head and the sentence.
func (n NACK) Content(sentence string) string {
	roster := make([]string, len(n.Roster))
	for i, name := range n.Roster {
		roster[i] = nackToken(name)
	}
	return NACKPrefix + "id=" + nackToken(n.ID) + " agent=" + nackToken(n.Agent) + " at=" + nackToken(n.At) +
		" roster=" + strings.Join(roster, ",") + " - " + sentence
}

// ParseNACK returns the head of a NACK content and its sentence; ok is false
// without the marker or with a head that does not parse.
func ParseNACK(content string) (n NACK, sentence string, ok bool) {
	m := nackHeadRE.FindStringSubmatch(content)
	if m == nil {
		return NACK{}, "", false
	}
	n = NACK{ID: m[1], Agent: m[2], At: m[3]}
	if m[4] != "" {
		n.Roster = strings.Split(m[4], ",")
	}
	return n, m[5], true
}

// IsNACK reports whether msg is a NACK: a direct message (never a
// broadcast) whose content carries the marker.
func IsNACK(msg Message) bool {
	return !msg.IsBroadcast() && strings.HasPrefix(msg.Content, NACKPrefix)
}

// noteNACKLocked records the refusal a NACK carries in the sender's own
// receipt trail: the DM it answers (NACK.ID) failed at the node that
// answered, with the reason, so the next receipt query (the lanchat tool's
// receipt action, a pending-delivery report) shows it instead of the
// "completed" the answering process sent before it noticed the agent was
// missing. A NACK is final: the record replaces whatever ACK the DM
// collected, and a later ACK for it is dropped (storeReceiptLocked). A NACK
// from anything but an agent role (a human typing the marker) records
// nothing. Under h.mu.
func (h *Hub) noteNACKLocked(msg Message) {
	if msg.FromRole != RoleAgent || msg.FromNodeID == "" {
		return
	}
	n, _, ok := ParseNACK(msg.Content)
	if !ok || n.ID == "" {
		return
	}
	r := Receipt{MessageID: n.ID, Status: StatusFailed, FromNodeID: msg.FromNodeID, FromNick: msg.FromNick, FromRole: msg.FromRole,
		ToNodeID: h.nodeID, ToRole: msg.ToRole, Timestamp: time.Now().UnixMilli(), Reason: "no agent " + n.Agent + " at " + n.At}
	if h.nackFinal == nil {
		h.nackFinal = map[string]map[string]bool{}
	}
	if h.nackFinal[n.ID] == nil {
		h.nackFinal[n.ID] = map[string]bool{}
	}
	h.nackFinal[n.ID][msg.FromNodeID] = true
	// The legacy single record (GetReceipt) and the per-recipient one the
	// receipt query reads - written past the no-regress rule on purpose.
	if h.receipts == nil {
		h.receipts = map[string]Receipt{}
	}
	if _, exists := h.receipts[n.ID]; !exists {
		h.receiptOrder = append(h.receiptOrder, n.ID)
	}
	h.receipts[n.ID] = r
	h.putDeliveryReceiptLocked(n.ID, msg.FromNodeID, r)
}
