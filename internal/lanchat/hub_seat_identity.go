package lanchat

import (
	"fmt"
	"path/filepath"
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
	// A seat that never set one completes from its default (its name, roster
	// role and its own workspace's team), so set_identity("boss") keeps the
	// rest.
	h.mu.RLock()
	cur, _ := h.seatIdentityForLocked(key)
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
	sessionDir := h.seatSessionDir[key]
	h.persistSeatIdentityLocked(key, next)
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

	h.logSeatIdentity(seatIdentityEvent{kind: "set", seat: seatName, dir: sessionDir, id: next, ok: true, source: "set", prev: cur})
	h.broadcastPresence()
	safego.Go("lanchat.broadcastSeatNickChange", func() { h.broadcastSeatNickChange(seatName, next) })
	debug.Log("lanchat", "seat %s identity: nick=%s role=%s team=%s", seatName, next.Nick, next.Role, next.Team)
	// The host's fleet re-reads its seat ids (the id every surface shows for
	// the seat changed at once: fleet.SeatID) and re-announces the roster.
	h.mu.RLock()
	onChange := h.onSeatIdentity
	h.mu.RUnlock()
	if onChange != nil {
		onChange(seatName)
	}
	return next, nil
}

// SetOnSeatIdentity installs the hook the hub calls after a seat of this
// process changed its LAN identity (SetSeatIdentity): the host rebuilds the
// fleet's seat ids from it. nil removes it.
func (h *Hub) SetOnSeatIdentity(fn func(seat string)) {
	h.mu.Lock()
	h.onSeatIdentity = fn
	h.mu.Unlock()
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
		// The team is not part of the nick_role composite, so it may carry
		// "_" (a workspace-derived team does: "Other_Proj"); it is bounded
		// like every self-reported field.
		team = sanitizePeerMeta(team, peerMetaMaxRunes)
	} else {
		team = cur.Team
	}
	return nick, role, team, nil
}

// SeatIdentityOf returns the LAN identity a seat of this process sends
// under: the one its session persisted or it set, else its default (its
// name, roster role and its own workspace's team). ok is false for the home
// agent (the process identity is its), the Room host and a name outside the
// roster.
func (h *Hub) SeatIdentityOf(seat string) (SeatIdentity, bool) {
	key := strings.ToLower(strings.TrimSpace(seat))
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.seatIdentityForLocked(key)
}

// seatDefaultIdentity is the identity a seat without one sends under: its
// name as the nick ("_" -> "-"), its roster role, and the team derived from
// ITS OWN workspace - the team a standalone instance started in that
// directory would join (owner report 2027-01-01: every seat of a Room got
// the process's team "ggcode", whatever directory the seat actually ran
// in). The process workspace is the fallback for a roster row without one.
func seatDefaultIdentity(name, role, workspace, fallbackWorkspace string) (SeatIdentity, bool) {
	if workspace == "" {
		workspace = fallbackWorkspace
	}
	team := DefaultTeamFor(workspace)
	nick, r, tm, err := completeSeatIdentity(SeatIdentity{}, name, "", role, team)
	if err != nil {
		// A roster role the composite cannot carry ("_"): the default role.
		nick, r, tm, err = completeSeatIdentity(SeatIdentity{}, name, "", "", team)
		if err != nil {
			return SeatIdentity{}, false
		}
	}
	return SeatIdentity{Nick: nick, Role: r, Team: tm}, true
}

// seatIdentityForLocked is SeatIdentityOf under the lock.
func (h *Hub) seatIdentityForLocked(key string) (SeatIdentity, bool) {
	if id, ok := h.seatIdentity[key]; ok {
		return id, true
	}
	if key == "" || key == strings.ToLower(h.homeAgent) {
		return SeatIdentity{}, false
	}
	for i := range h.agents {
		if strings.ToLower(h.agents[i].Name) != key {
			continue
		}
		if h.agents[i].Role == "room" {
			return SeatIdentity{}, false
		}
		return seatDefaultIdentity(h.agents[i].Name, h.agents[i].Role, h.agents[i].Workspace, h.workspace)
	}
	return SeatIdentity{}, false
}

// persistSeatIdentityLocked writes a seat's identity into the lanchat
// session directory it restores from (RestoreSeatIdentity): the same files
// a standalone instance's set_identity writes, so the identity survives a
// restart or a session switch. A seat whose session directory is not known
// keeps it in memory only.
func (h *Hub) persistSeatIdentityLocked(key string, id SeatIdentity) {
	dir := h.seatSessionDir[key]
	if dir == "" {
		return
	}
	if err := SaveNick(dir, id.Composite()); err != nil {
		debug.Log("lanchat", "seat %s: persist nick in %s: %v", key, dir, err)
	}
	if err := SaveRole(dir, id.Role); err != nil {
		debug.Log("lanchat", "seat %s: persist role in %s: %v", key, dir, err)
	}
	if err := SaveTeam(dir, id.Team); err != nil {
		debug.Log("lanchat", "seat %s: persist team in %s: %v", key, dir, err)
	}
	if err := SaveTeamExplicit(dir); err != nil {
		debug.Log("lanchat", "seat %s: persist team marker in %s: %v", key, dir, err)
	}
}

// RestoreSeatIdentity loads a seat's LAN identity from the session it now
// runs: the files a standalone instance in that session restores by
// (SetSessionID) - lanchat-nick (the nick_role composite), lanchat-role,
// lanchat-team and the explicit-team marker under <baseDir>/sessions/
// <sessionID>. The same rules apply: the persisted nick and role win, the
// persisted team wins only when it was set explicitly, else the team
// follows the seat's own workspace. From then on the seat's set_identity
// persists there too (persistSeatIdentityLocked). A session that never
// persisted an identity leaves the seat on its default and forgets what the
// previous session left (a seat switching sessions must not carry the old
// one's identity). Nothing is announced beyond the presence. ok is false
// for the home agent, the Room host and a name outside the roster.
func (h *Hub) RestoreSeatIdentity(seat, baseDir, sessionID, workspace, role string) (SeatIdentity, bool) {
	return h.restoreSeatIdentity(seat, baseDir, sessionID, workspace, role, false)
}

// PreloadSeatIdentity is RestoreSeatIdentity for the spawn path, run BEFORE
// the seat joins the roster (the host builds the seat - its session known -
// then Fleet.Add publishes it; seat ids, owner ruling 2027-01-01): the
// identity its session persisted is loaded at once, so SeatIdentityOf answers
// with it before the first roster publish - the panel label, the Room rows and
// the fleet's seat id carry the right id from the first frame, no nick-change
// flash follows - and the pending entry makes the publish after the Add apply
// it to the row (applySeatIdentitiesLocked). The later RestoreSeatIdentity of
// the activation path is idempotent. A seat already in the roster is restored
// like RestoreSeatIdentity does. ok is false for the home agent, the Room host
// and a name outside the roster.
func (h *Hub) PreloadSeatIdentity(seat, baseDir, sessionID, workspace, role string) (SeatIdentity, bool) {
	return h.restoreSeatIdentity(seat, baseDir, sessionID, workspace, role, true)
}

func (h *Hub) restoreSeatIdentity(seat, baseDir, sessionID, workspace, role string, preload bool) (SeatIdentity, bool) {
	seatName := sanitizePeerMeta(seat, peerMetaMaxRunes)
	if seatName == "" {
		return SeatIdentity{}, false
	}
	key := strings.ToLower(seatName)
	dir := ""
	if baseDir != "" && sessionID != "" && !strings.ContainsAny(sessionID, `\/`) && !strings.Contains(sessionID, "..") {
		dir = filepath.Join(baseDir, "sessions", sessionID)
	}

	h.mu.Lock()
	if key == strings.ToLower(h.homeAgent) || role == "room" {
		h.mu.Unlock()
		return SeatIdentity{}, false
	}
	if h.seatPending == nil {
		h.seatPending = make(map[string]seatPending)
	}
	if h.seatSessionDir == nil {
		h.seatSessionDir = make(map[string]string)
	}
	if h.seatIdentity == nil {
		h.seatIdentity = make(map[string]SeatIdentity)
	}
	if !h.rosterAgentLocked(key) {
		// Not in the roster yet: the seat build runs before the fleet adds
		// it (Fleet.Restore / Spawn build, then Add), so remember where to
		// load from; the roster publish that follows the Add applies it
		// (applySeatIdentitiesLocked). Pending entries are kept while the
		// seat is absent - a status change of another seat publishes the
		// roster in between - and never pruned by absence: a seat that is
		// never added leaves one small entry.
		h.seatPending[key] = seatPending{dir: dir, workspace: workspace, role: role}
		if !preload {
			h.mu.Unlock()
			h.logSeatIdentity(seatIdentityEvent{kind: "restore", seat: seatName, dir: dir, source: "pending"})
			return SeatIdentity{}, false
		}
		// The preload (the spawn path) loads the identity now as well, so the
		// seat is known by it from the moment it is built: the publish after
		// the Add re-reads the same files (idempotent).
		if dir != "" {
			h.seatSessionDir[key] = dir
		}
		h.loadSeatIdentityLocked(key, seatName, dir, workspace, role)
		_, persisted := h.seatIdentity[key]
		if !persisted {
			// Nothing persisted: the default the row will carry once added
			// (seatDefaultIdentity), known early for the same reason.
			if id, ok := seatDefaultIdentity(seatName, role, workspace, h.workspace); ok {
				h.seatIdentity[key] = id
			}
		}
		id := h.seatIdentity[key]
		h.mu.Unlock()
		h.logSeatIdentity(seatIdentityEvent{kind: "preload", seat: seatName, dir: dir, id: id, ok: id != SeatIdentity{}, source: seatIdentitySource(persisted, id != SeatIdentity{})})
		debug.Log("lanchat", "seat %s identity preloaded from %s: nick=%s role=%s team=%s", seatName, dir, id.Nick, id.Role, id.Team)
		return id, id != SeatIdentity{}
	}
	delete(h.seatPending, key)
	if dir != "" {
		h.seatSessionDir[key] = dir
	}
	h.loadSeatIdentityLocked(key, seatName, dir, workspace, role)
	_, persisted := h.seatIdentity[key]
	agents := make([]AgentInfo, len(h.agents))
	copy(agents, h.agents)
	for i := range agents {
		if strings.ToLower(agents[i].Name) != key {
			continue
		}
		agents[i].Nick, agents[i].Team = "", ""
		if id, ok := h.seatIdentityForLocked(key); ok {
			agents[i].Nick, agents[i].Team = id.LANNick(), id.Team
		}
	}
	changed := !rosterEqual(h.agents, agents)
	h.agents = agents
	id, ok := h.seatIdentityForLocked(key)
	h.mu.Unlock()
	h.logSeatIdentity(seatIdentityEvent{kind: "restore", seat: seatName, dir: dir, id: id, ok: ok, source: seatIdentitySource(persisted, ok)})
	if changed {
		h.broadcastPresence()
	}
	debug.Log("lanchat", "seat %s identity restored from %s: nick=%s role=%s team=%s", seatName, dir, id.Nick, id.Role, id.Team)
	return id, ok
}

// seatPending is a restore waiting for its seat to join the roster.
type seatPending struct {
	dir, workspace, role string
}

// rosterAgentLocked reports whether a roster row carries the key.
func (h *Hub) rosterAgentLocked(key string) bool {
	for i := range h.agents {
		if strings.ToLower(h.agents[i].Name) == key {
			return true
		}
	}
	return false
}

// loadSeatIdentityLocked reads a seat's identity from its session
// directory into h.seatIdentity (the rules of RestoreSeatIdentity); a
// session without persisted files clears the stored one so the default
// applies. dir "" is a seat without a session yet.
func (h *Hub) loadSeatIdentityLocked(key, seatName, dir, workspace, role string) {
	var nick, r, team string
	explicit := false
	if dir != "" {
		nick, _ = LoadNick(dir)
		r, _ = LoadRole(dir)
		team, _ = LoadTeam(dir)
		explicit = LoadTeamExplicit(dir)
	}
	if nick == "" && r == "" && !explicit {
		// Nothing persisted: the default, recomputed from the roster row.
		delete(h.seatIdentity, key)
		return
	}
	// The composite's tail is the role it was announced with: the role file
	// wins when the two agree, the composite keeps its LAN nick when they do
	// not (creator_dev2 with role "dev" stays creator_dev2).
	compRole := ""
	if i := strings.LastIndex(nick, "_"); i >= 0 {
		nick, compRole = nick[:i], nick[i+1:]
	}
	if compRole != "" && compRole != r {
		r = compRole
	}
	if r == "" {
		// A composite without "_" and no role file: the role the seat was
		// built with, else the default role.
		r = role
	}
	if !explicit {
		// A team the session never chose follows the seat's workspace, like
		// a standalone instance's (SetSessionID).
		if workspace == "" {
			workspace = h.workspace
		}
		team = DefaultTeamFor(workspace)
	}
	if n, ro, tm, err := completeSeatIdentity(SeatIdentity{}, seatName, nick, r, team); err == nil {
		h.seatIdentity[key] = SeatIdentity{Nick: n, Role: ro, Team: tm}
	} else {
		debug.Log("lanchat", "seat %s: persisted identity %q/%q/%q unusable: %v", seatName, nick, r, team, err)
		delete(h.seatIdentity, key)
	}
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
// roster entries and forgets the in-memory identity of a seat that left the
// roster. Its session directory stays registered (bounded by the seat names
// of this process; a restore of the same name replaces it): when the row
// comes back - a roster rebuilt, a publish that left the seat out - the
// persisted identity is reloaded from there instead of the seat drifting to
// its default (owner report 2027-01-01: a seat came back as `<team>_dev`).
func (h *Hub) applySeatIdentitiesLocked(agents []AgentInfo) ([]AgentInfo, []seatIdentityEvent) {
	if len(h.seatIdentity) == 0 && len(h.seatPending) == 0 && len(h.seatSessionDir) == 0 {
		return agents, nil
	}
	applied := make([]AgentInfo, len(agents))
	copy(applied, agents)
	present := make(map[string]bool, len(applied))
	// The reloads this publish performed, for the identity log once the lock
	// is released (logSeatIdentityEvents; the file write never runs under h.mu).
	var events []seatIdentityEvent
	for i := range applied {
		key := strings.ToLower(applied[i].Name)
		present[key] = true
		loaded, dir := false, ""
		// A restore recorded before the seat joined the roster loads now -
		// unless the row turns out to be the Room host (the build passed an
		// empty role): it never carries a seat identity.
		if p, ok := h.seatPending[key]; ok && applied[i].Role != "room" {
			delete(h.seatPending, key)
			dir = p.dir
			if p.dir != "" {
				if h.seatSessionDir == nil {
					h.seatSessionDir = make(map[string]string)
				}
				h.seatSessionDir[key] = p.dir
			}
			h.loadSeatIdentityLocked(key, applied[i].Name, p.dir, p.workspace, p.role)
			loaded = true
		} else if _, ok := h.seatIdentity[key]; !ok && applied[i].Role != "room" {
			// The row left a publish and came back: its in-memory identity
			// was forgotten with the row, its session directory stayed - the
			// persisted one wins over the default.
			if d := h.seatSessionDir[key]; d != "" {
				dir = d
				h.loadSeatIdentityLocked(key, applied[i].Name, d, applied[i].Workspace, applied[i].Role)
				loaded = true
			}
		}
		id, has := h.seatIdentity[key]
		if loaded {
			// A reload only ever stores a persisted identity (loadSeatIdentityLocked
			// clears the entry when the directory holds none).
			source := "none"
			if has {
				source = "persisted"
			}
			events = append(events, seatIdentityEvent{kind: "reload", seat: applied[i].Name, dir: dir, id: id, ok: has, source: source})
		}
		if has {
			applied[i].Nick, applied[i].Team = id.LANNick(), id.Team
		}
	}
	for key := range h.seatIdentity {
		if !present[key] {
			// A preloaded identity (PreloadSeatIdentity, before the seat's Add)
			// stays until the seat joins: its pending entry marks it.
			if _, pend := h.seatPending[key]; !pend {
				delete(h.seatIdentity, key)
			}
		}
	}
	return applied, events
}

// seatIdentitySource names where a restore's identity came from, for the
// identity log: the session directory's files, the row's default, or none.
func seatIdentitySource(persisted, has bool) string {
	switch {
	case persisted:
		return "persisted"
	case has:
		return "default"
	}
	return "none"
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
		if h.rosterRowMatchesLocked(a, lower) {
			return a.Name
		}
	}
	return ""
}

// rosterRowMatchesLocked reports whether a roster row is named by lower (a
// lowercased id): its roster name, the LAN agent nick it announces, or the
// nick_role composite of its identity - the three forms every surface may
// address a seat by (seat ids, owner ruling 2027-01-01). Under h.mu.
func (h *Hub) rosterRowMatchesLocked(a AgentInfo, lower string) bool {
	if strings.ToLower(a.Name) == lower || strings.ToLower(a.Nick) == lower {
		return true
	}
	key := strings.ToLower(a.Name)
	id, stored := h.seatIdentity[key]
	if !stored {
		// A seat on its default (never stored: computed per publish).
		if a.Role == "room" || key == strings.ToLower(h.homeAgent) {
			return false
		}
		var ok bool
		if id, ok = seatDefaultIdentity(a.Name, a.Role, a.Workspace, h.workspace); !ok {
			return false
		}
	}
	return strings.EqualFold(id.Composite(), lower)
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

// ensureSeatIdentitiesLocked gives every roster row without an identity the
// default one in the published roster: its name as the nick ("_" -> "-"),
// its roster role, the team of ITS OWN workspace (seatDefaultIdentity).
// Before this, a seat had an identity only once its own model happened to
// run set_identity, so a Room of 24 seats showed two nicks and the rest sent
// under bare names (owner report 2026-12-31). The home agent (the process
// identity) and the Room host get none. The default is computed per publish
// and never stored: it follows the row (a seat that switches workspace or
// session changes team with it), a later set_identity / RestoreSeatIdentity
// replaces it, and nothing is announced beyond the presence that follows.
func (h *Hub) ensureSeatIdentitiesLocked(agents []AgentInfo) []AgentInfo {
	home := strings.ToLower(h.homeAgent)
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
	applied := make([]AgentInfo, len(agents))
	copy(applied, agents)
	for i := range applied {
		key := strings.ToLower(applied[i].Name)
		if key == home || applied[i].Role == "room" {
			continue
		}
		if id, ok := h.seatIdentity[key]; ok {
			applied[i].Nick, applied[i].Team = id.LANNick(), id.Team
			continue
		}
		if id, ok := seatDefaultIdentity(applied[i].Name, applied[i].Role, applied[i].Workspace, h.workspace); ok {
			applied[i].Nick, applied[i].Team = id.LANNick(), id.Team
		}
	}
	return applied
}
