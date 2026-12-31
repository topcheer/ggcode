package lanchat

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
)

// Seat identities: every agent of a Room (a seat) owns a LAN identity with
// the same meaning a standalone instance's has - a nick, a role and a team
// (set_identity). The nick_role composite is what its messages carry as
// FromNick and what the roster announces (AgentInfo.Nick), so a peer reads
// a seat exactly like it read a standalone agent; the team is what send_team
// fans out over, across every process that has a member of it. The hub
// announces a change at once (presence to every online peer plus a nick
// change for the seat), like it always did for the process identity.

// SeatIdentity is one seat's LAN identity.
type SeatIdentity struct {
	Nick string
	Role string
	Team string
}

// Composite is the nick_role a standalone agent of this identity would carry
// (the human nick of the pair); LANNick is the agent nick its messages go
// out as.
func (s SeatIdentity) Composite() string { return s.Nick + "_" + s.Role }
func (s SeatIdentity) LANNick() string   { return AgentNick(s.Composite()) }

// identityPart cleans one nick/role/team value: one printable line, bounded,
// and free of the "_" the composite splits on.
func identityPart(kind, value string) (string, error) {
	value = sanitizePeerMeta(value, peerMetaMaxRunes)
	if strings.Contains(value, "_") {
		return "", fmt.Errorf("%s must not contain '_' (the nick_role composite reserves it): %q", kind, value)
	}
	return value, nil
}

// SetSeatIdentity sets the LAN identity of a seat of THIS process (an agent
// of the roster) and announces it: the roster entry carries the identity
// (Nick, Team) in the presence sent to every online peer, and a nick change
// for the seat goes out over /lanchat/nick so peers render "X is now known
// as Y" as they do for a standalone instance. An empty nick keeps the seat's
// name, an empty role keeps the current one (DefaultRole first time), an
// empty team keeps the current one. A same-value re-set announces nothing
// (#5625).
func (h *Hub) SetSeatIdentity(seat, nick, role, team string) (SeatIdentity, error) {
	seatName := sanitizePeerMeta(seat, peerMetaMaxRunes)
	if _, ok := h.LocalRosterAgent(seatName); !ok {
		return SeatIdentity{}, fmt.Errorf("%q is not an agent of this process", seat)
	}
	key := strings.ToLower(seatName)
	h.mu.RLock()
	cur := h.seatIdentity[key]
	h.mu.RUnlock()

	nick, role, team, err := completeSeatIdentity(cur, seatName, nick, role, team)
	if err != nil {
		return SeatIdentity{}, err
	}
	next := SeatIdentity{Nick: nick, Role: role, Team: team}
	if next == cur {
		return next, nil
	}

	h.mu.Lock()
	if h.seatIdentity == nil {
		h.seatIdentity = make(map[string]SeatIdentity)
	}
	h.seatIdentity[key] = next
	// Copy-on-write: a presence goroutine may be marshalling the roster it
	// read under the lock, so the published slice is never mutated in place.
	agents := make([]AgentInfo, len(h.agents))
	copy(agents, h.agents)
	for i := range agents {
		if strings.ToLower(agents[i].Name) == key {
			agents[i].Nick, agents[i].Team = next.LANNick(), next.Team
		}
	}
	h.agents = agents
	h.mu.Unlock()

	h.broadcastPresence()
	safego.Go("lanchat.broadcastSeatNickChange", func() { h.broadcastSeatNickChange(seatName, next) })
	debug.Log("lanchat", "seat %s identity: nick=%s role=%s team=%s", seatName, next.Nick, next.Role, next.Team)
	return next, nil
}

// completeSeatIdentity fills the parts a set_identity left empty from the
// seat's current identity (its name and DefaultRole the first time) and
// validates the ones it set.
func completeSeatIdentity(cur SeatIdentity, seatName, nick, role, team string) (string, string, string, error) {
	var err error
	if nick = strings.TrimSpace(nick); nick != "" {
		if nick, err = identityPart("nick", nick); err != nil {
			return "", "", "", err
		}
	} else if nick = cur.Nick; nick == "" {
		// A seat's name may carry "_" (creator_dev_agent); the composite
		// nick_role splits at it, so the default nick turns it into "-".
		nick = strings.ReplaceAll(seatName, "_", "-")
	}
	if role = strings.TrimSpace(role); role != "" {
		if role, err = identityPart("role", role); err != nil {
			return "", "", "", err
		}
	} else if role = cur.Role; role == "" {
		role = DefaultRole
	}
	if team = strings.TrimSpace(team); team != "" {
		if team, err = identityPart("team", team); err != nil {
			return "", "", "", err
		}
	} else {
		team = cur.Team
	}
	return nick, role, team, nil
}

// SeatIdentityOf returns the LAN identity a seat of this process set (ok
// false when it never did: it then sends under its bare name).
func (h *Hub) SeatIdentityOf(seat string) (SeatIdentity, bool) {
	key := strings.ToLower(strings.TrimSpace(seat))
	h.mu.RLock()
	defer h.mu.RUnlock()
	id, ok := h.seatIdentity[key]
	return id, ok
}

// seatLANNick is the FromNick a seat sends under: its identity's agent nick
// when it set one, its bare name otherwise ("" for none).
func (h *Hub) seatLANNick(seat string) string {
	if id, ok := h.SeatIdentityOf(seat); ok {
		return id.LANNick()
	}
	return sanitizePeerMeta(seat, peerMetaMaxRunes)
}

// applySeatIdentitiesLocked writes every stored seat identity into the
// roster entries and forgets the ones whose seat left the roster.
func (h *Hub) applySeatIdentitiesLocked(agents []AgentInfo) []AgentInfo {
	if len(h.seatIdentity) == 0 {
		return agents
	}
	applied := make([]AgentInfo, len(agents))
	copy(applied, agents)
	present := make(map[string]bool, len(applied))
	for i := range applied {
		key := strings.ToLower(applied[i].Name)
		present[key] = true
		if id, ok := h.seatIdentity[key]; ok {
			applied[i].Nick, applied[i].Team = id.LANNick(), id.Team
		}
	}
	for key := range h.seatIdentity {
		if !present[key] {
			delete(h.seatIdentity, key)
		}
	}
	return applied
}

// LocalSeatNameByNick maps a LAN nick (a seat's nick_role composite or agent
// nick, as it appears in FromNick) to the seat of THIS process that carries
// it ("" for none).
func (h *Hub) LocalSeatNameByNick(nick string) string {
	lower := strings.ToLower(strings.TrimSpace(nick))
	if lower == "" {
		return ""
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, a := range h.agents {
		if strings.ToLower(a.Nick) == lower {
			return a.Name
		}
	}
	return ""
}

// LocalRosterAgents copies this process's roster with the seat identities
// applied (what the presence announces).
func (h *Hub) LocalRosterAgents() []AgentInfo {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return append([]AgentInfo(nil), h.agents...)
}

// broadcastSeatNickChange tells every online peer that a seat changed its
// LAN identity: a NickChange naming the seat (Agent), so the peer updates
// that roster entry and renders the rename like a standalone instance's.
func (h *Hub) broadcastSeatNickChange(seat string, id SeatIdentity) {
	h.mu.RLock()
	change := NickChange{
		NodeID:    h.nodeID,
		Agent:     seat,
		HumanNick: id.Composite(),
		AgentNick: id.LANNick(),
		Role:      id.Role,
		Team:      id.Team,
		Timestamp: time.Now().UnixMilli(),
	}
	peers := make([]Participant, 0, len(h.peers))
	for _, p := range h.peers {
		if p.Online {
			peers = append(peers, *p)
		}
	}
	h.mu.RUnlock()
	for _, peer := range peers {
		h.postNickChange(peer, change)
	}
}

// ensureSeatIdentitiesLocked gives every roster agent that has no identity
// yet the default one: its name as the nick ("_" -> "-", the composite's
// separator), its roster role else DefaultRole, the workspace default team.
// Before this, a seat had an identity only once its own model happened to
// run set_identity, so a Room of 24 seats showed two nicks and the rest sent
// under bare names (owner report 2026-12-31). The home agent (the process
// identity) and the Room host get none. A default is not a rename: nothing
// is announced beyond the presence that follows, and a later set_identity /
// SetSeatIdentity still overrides it.
func (h *Hub) ensureSeatIdentitiesLocked(agents []AgentInfo) []AgentInfo {
	home := strings.ToLower(h.homeAgent)
	// The team a seat joins by default is the one the process identity is
	// in (its /nick or persisted team) - what "send_team to my team" means
	// in that Room - else the workspace default.
	team := strings.TrimSpace(h.team)
	if team == "" {
		team = DefaultTeamFor(h.workspace)
	}
	missing := false
	for i := range agents {
		key := strings.ToLower(agents[i].Name)
		if key == home || agents[i].Role == "room" {
			continue
		}
		if _, ok := h.seatIdentity[key]; !ok {
			missing = true
			break
		}
	}
	if !missing {
		return agents
	}
	if h.seatIdentity == nil {
		h.seatIdentity = make(map[string]SeatIdentity)
	}
	applied := make([]AgentInfo, len(agents))
	copy(applied, agents)
	for i := range applied {
		key := strings.ToLower(applied[i].Name)
		if _, ok := h.seatIdentity[key]; ok || key == home || applied[i].Role == "room" {
			continue
		}
		nick, role, tm, err := completeSeatIdentity(SeatIdentity{}, applied[i].Name, "", applied[i].Role, team)
		if err != nil {
			// A roster role the composite cannot carry ("_"): the default role.
			nick, role, tm, err = completeSeatIdentity(SeatIdentity{}, applied[i].Name, "", "", team)
			if err != nil {
				continue
			}
		}
		id := SeatIdentity{Nick: nick, Role: role, Team: tm}
		h.seatIdentity[key] = id
		applied[i].Nick, applied[i].Team = id.LANNick(), id.Team
	}
	return applied
}
