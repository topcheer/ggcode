package peers

import (
	"strings"

	"github.com/topcheer/ggcode/internal/lanchat"
)

// Seat ids (owner ruling 2027-01-01, option B): the id a human or a model
// reads for a seat - and the one every surface accepts to address it - is the
// seat's LAN identity, the nick_role agent nick its messages go out as and its
// roster row announces (lanchat.SeatIdentity.LANNick, "DapperPanda_developer_agent").
// The roster name stays what the fleet keys on (byName, the Board's owner and
// coordinator fields, the hub's seatIdentity map, the roster file) and is never
// shown: a surface that prints a seat renders it through SeatID, a surface that
// takes an id resolves it through ResolveSeat.
//
// Both read one lock-free index (an atomic pointer rebuilt under f.mu on every
// roster or identity change), so the Room can resolve a mention under its own
// lock - the fleet's routing holds f.mu and takes the Room's lock, never the
// other way round - and a notice can render a seat id from anywhere.

// seatIndex is the lock-free view SeatID and ResolveSeat read.
type seatIndex struct {
	// ids maps a roster name (lowercased) to the id every surface shows.
	ids map[string]string
	// names maps every id a surface may be addressed by (the roster name, the
	// nick_role composite, the LAN agent nick; lowercased) to the roster name.
	names map[string]string
	// identity is the host's identity hook as installed at the last reindex:
	// SeatID asks it for a seat the fleet does not roster yet (built, not
	// added - a preloaded identity is known before the Add).
	identity LANIdentity
}

// LANIdentity maps a roster name to the LAN identity of the seat carrying it
// (the nick and the role of its nick_role); ok is false for a seat without an
// identity of its own - the home agent, the Room host, a name outside the
// roster. The host sets it from lanchat.Hub.SeatIdentityOf; nil keeps the
// roster names as the ids.
type LANIdentity func(agent string) (nick, role string, ok bool)

// ProcessIdentity returns the LAN agent nick of the process (lanchat.Hub.
// AgentNick): the home agent's id, the identity it sends under. nil keeps the
// roster name.
type ProcessIdentity func() string

// SetLANIdentity installs the identity hook and rebuilds the seat ids.
func (f *Fleet) SetLANIdentity(fn LANIdentity) {
	f.mu.Lock()
	f.LANIdentity = fn
	f.reindexLocked()
	f.mu.Unlock()
}

// SetProcessIdentity installs the process identity hook and rebuilds the seat ids.
func (f *Fleet) SetProcessIdentity(fn ProcessIdentity) {
	f.mu.Lock()
	f.ProcessIdentity = fn
	f.reindexLocked()
	f.mu.Unlock()
}

// RefreshSeatIDs rebuilds the seat ids from the roster and the hooks and
// announces the change: the host calls it when a seat's identity changed
// (set_identity). Presentation is computed from the index, so every surface
// follows at once; the UI and the LAN presence re-read the roster.
func (f *Fleet) RefreshSeatIDs() {
	f.ReloadSeatIDs()
	f.changed()
}

// ReloadSeatIDs rebuilds the seat index without announcing anything: the
// host calls it after the hub published the roster (the hub computes a
// seat's default identity at publish time, so the ids a spawn read before
// it are completed by it).
func (f *Fleet) ReloadSeatIDs() {
	f.mu.Lock()
	f.reindexLocked()
	f.mu.Unlock()
}

// reindexLocked rebuilds the seat index under f.mu.
func (f *Fleet) reindexLocked() {
	idx := seatIndex{ids: make(map[string]string, len(f.agents)), names: make(map[string]string, 3*len(f.agents)), identity: f.LANIdentity}
	for _, a := range f.agents {
		id := a.Name
		aliases := []string{}
		switch {
		case a.IsRoom():
			id = NameRoom
		case a.Home:
			if f.ProcessIdentity != nil {
				if p := strings.TrimSpace(f.ProcessIdentity()); p != "" {
					id, aliases = p, []string{p}
				}
			}
		default:
			if f.LANIdentity != nil {
				if nick, role, ok := f.LANIdentity(a.Name); ok {
					if seat := seatIDOf(nick, role); seat != "" {
						composite := strings.TrimSpace(nick)
						if r := strings.TrimSpace(role); r != "" {
							composite += "_" + r
						}
						id, aliases = seat, []string{composite, seat}
					}
				}
			}
		}
		idx.ids[strings.ToLower(a.Name)] = id
		// The roster name resolves first; an id two seats would share (two
		// names that differ only in "_" and "-") keeps the first seat.
		idx.names[strings.ToLower(a.Name)] = a.Name
		for _, alias := range aliases {
			key := strings.ToLower(alias)
			if _, taken := idx.names[key]; !taken {
				idx.names[key] = a.Name
			}
		}
	}
	f.seatIdx.Store(&idx)
}

// seatIDOf is the id of a nick_role identity: its LAN agent nick ("" without
// a nick).
func seatIDOf(nick, role string) string {
	nick = strings.TrimSpace(nick)
	if nick == "" {
		return ""
	}
	if role = strings.TrimSpace(role); role != "" {
		nick += "_" + role
	}
	return lanchat.AgentNick(nick)
}

// SeatID is the id every surface shows for name: the seat's LAN identity
// (its nick_role agent nick), "room" for the Room host, the process agent nick
// for the home agent, and name as it is for anything else - the human, a
// system row, a remote LAN member, a name outside the roster. A seat that has
// an identity is never shown by its roster name: one the fleet does not roster
// yet (built, not added) is asked from the identity hook, which knows a
// preloaded identity (lanchat.Hub.PreloadSeatIdentity) before the first
// publish.
func (f *Fleet) SeatID(name string) string {
	if name == "" || name == Human || name == SystemFrom {
		return name
	}
	idx := f.seatIdx.Load()
	if idx == nil {
		return name
	}
	if id, ok := idx.ids[strings.ToLower(name)]; ok {
		return id
	}
	if idx.identity != nil && !strings.Contains(name, RemoteSep) {
		if nick, role, ok := idx.identity(name); ok {
			if id := seatIDOf(nick, role); id != "" {
				return id
			}
		}
	}
	return name
}

// ResolveSeat maps an id a surface was given to the roster name it addresses:
// the roster name itself (what every earlier surface still sends), the seat's
// nick_role composite, its LAN agent nick - case-insensitively - and the home
// agent and the Room host by their ids. ok is false for the human, a remote
// member and an unknown name.
func (f *Fleet) ResolveSeat(id string) (string, bool) {
	key := strings.ToLower(strings.TrimSpace(id))
	if key == "" {
		return "", false
	}
	if idx := f.seatIdx.Load(); idx != nil {
		if name, ok := idx.names[key]; ok {
			return name, true
		}
	}
	return "", false
}

// DisplayAgent is SeatID for a roster agent the fleet hands out (an *Agent):
// the id every surface shows for it.
func (f *Fleet) DisplayAgent(a *Agent) string {
	if a == nil {
		return ""
	}
	return f.SeatID(a.Name)
}

// addressedBy is Addressed with a seat resolver: @all, the member's own name,
// or a mention that resolves to it (its seat id, its LAN nick) - the roster
// name, the composite and the agent nick all address the seat.
func addressedBy(msg Message, member string, resolve func(string) (string, bool)) bool {
	mentions := msg.Mentions
	if mentions == nil {
		mentions = ParseMentions(msg.Text)
	}
	for _, n := range mentions {
		if strings.EqualFold(n, member) || strings.EqualFold(n, AllMention) {
			return true
		}
		if resolve != nil {
			if name, ok := resolve(n); ok && name == member {
				return true
			}
		}
	}
	return false
}

// Addressed reports whether msg addresses the roster agent member the way the
// Room routes it: @all, @<roster name>, or the seat's id (@DapperPanda_
// developer_agent - ResolveSeat). Lock-free.
func (f *Fleet) Addressed(msg Message, member string) bool {
	return addressedBy(msg, member, f.ResolveSeat)
}

// mentionedLocked is Addressed without @all for a roster agent, under f.mu
// allowed (the index is read without the lock).
func (f *Fleet) mentionedLocked(msg Message, member string) bool {
	mentions := msg.Mentions
	if mentions == nil {
		mentions = ParseMentions(msg.Text)
	}
	for _, n := range mentions {
		if strings.EqualFold(n, member) {
			return true
		}
		if name, ok := f.ResolveSeat(n); ok && name == member {
			return true
		}
	}
	return false
}

// resolveName maps an id a caller passed (a tool argument, a slash command, a
// client action) to the roster name; an id that resolves to nothing is
// returned as it came, so the caller's own "not found" names it.
func (f *Fleet) resolveName(id string) string {
	if name, ok := f.ResolveSeat(id); ok {
		return name
	}
	return id
}

// SeatName is the roster name of the agent an id addresses (its roster name
// or its seat id), or the id as it came when nothing does: for a host that
// keys its panels and seats by roster name (the TUI's fleet UI).
func (f *Fleet) SeatName(id string) string { return f.resolveName(id) }

// ResolveSeatID maps an id a client action named (the WebUI's websocket, the
// phone's broker) to the roster agent it addresses when src resolves seat ids
// (a *Fleet does); a src without the resolver - a test fake, a host without
// seat ids - gets the id back as it came.
func ResolveSeatFrom(src any, id string) string {
	if r, ok := src.(interface{ ResolveSeat(string) (string, bool) }); ok {
		if name, ok := r.ResolveSeat(id); ok {
			return name
		}
	}
	return id
}

// AddressedThrough is Addressed through src's own resolver when it has one (a
// seat's id addresses it like its roster name), the plain name match otherwise.
func AddressedThrough(src any, msg Message, member string) bool {
	if a, ok := src.(interface{ Addressed(Message, string) bool }); ok {
		return a.Addressed(msg, member)
	}
	return Addressed(msg, member)
}

// SeatIDFrom is the id every surface shows for name through src when src
// knows seat ids (a *Fleet does - SeatID); a src without it gets the name as
// it came. For the client handlers that render a roster name a payload
// carries (the Board detail's owners and coordinators).
func SeatIDFrom(src any, name string) string {
	if f, ok := src.(interface{ SeatID(string) string }); ok {
		return f.SeatID(name)
	}
	return name
}
