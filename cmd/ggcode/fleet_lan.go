package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/peers"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// LAN relay of the Room (peer-agents design §3.7, tasks.md #22, revised:
// addressed only; seat identities: every agent of the Room is addressable).
//
// The LAN identity of the process (one nick_role in the hub) is the home
// agent's; every other seat sets its own with set_identity (nick/role/team, the
// standalone meaning) and the hub announces it in the roster. No Room post is
// broadcast. With a fleet, the Room is what an ADDRESSED LAN message talks
// to - the hub's two approval paths
// (a human's DM to our agent after approval, another process's agent once
// verified) deliver into the Room as a post of the remote member ("nick/role"
// for a human, "nick/agent" for another process's agent) and the Room routes
// it: a bare human post reaches the Room agent, an @mention or a named agent
// (Message.ToAgent) wakes that agent, a remote AGENT's DM that named nobody
// wakes the home agent - the owner of the process identity an old peer still
// writes to. The answer goes back to that member only, as a DM to its node
// under the ANSWERING agent's own identity (a seat's name; the home agent's is
// the process nick), so the sender sees the agent it addressed (peers.LANRelay,
// hub.SendAsAgentIdentityMsg). Every agent is published in the process's LAN
// presence (hub.SetFleetRoster), so a peer addresses a seat by name from
// anywhere - old sessions' memories of a standalone instance keep finding it
// after it joined a Room. A seat's DM to a seat of the SAME process loops back
// in the hub and enters the Room as its post to that agent (no HTTP).
//
// The hub's approval rule is unchanged: a human's message to our agent still
// waits for approval, a verified agent's does not. Broadcasts and human-to-
// human DMs never enter the Room (the legacy human inbox shows them).
// Without a fleet the legacy path is taken.

type fleetLAN struct {
	hub   *lanchat.Hub
	fleet *peers.Fleet
	relay *peers.LANRelay
	// onSeatIdentity, when set (startFleet), hears of a seat's set_identity
	// after the fleet re-read its ids: the host renames the seat's panel.
	onSeatIdentity func(seat string)
}

// newFleetLAN wires the relay's outbound side to the hub. nil when either
// side is missing (no LAN chat, or no fleet).
func newFleetLAN(hub *lanchat.Hub, fleet *peers.Fleet) *fleetLAN {
	if hub == nil || fleet == nil {
		return nil
	}
	l := &fleetLAN{hub: hub, fleet: fleet, relay: fleet.LAN()}
	l.relay.SetSender(hubSender{hub: hub, identity: fleet.LANIdentityOf}, procNick(hub.AgentNick()))
	// Seat ids (owner ruling 2027-01-01): every surface shows a seat by its
	// LAN identity and accepts it to address the seat - the fleet reads the
	// identities from the hub (SeatIdentityOf), the home agent's is the process
	// agent nick, and a set_identity rebuilds them at once.
	fleet.SetLANIdentity(func(agent string) (string, string, bool) {
		id, ok := hub.SeatIdentityOf(agent)
		if !ok {
			return "", "", false
		}
		return id.Nick, id.Role, true
	})
	fleet.SetProcessIdentity(hub.AgentNick)
	hub.SetOnSeatIdentity(func(seat string) {
		fleet.RefreshSeatIDs()
		debug.Log("peers", "seat %s: seat ids refreshed after set_identity", seat)
		if l.onSeatIdentity != nil {
			l.onSeatIdentity(seat)
		}
	})
	// An agent that answered the LAN itself (a DM under its own identity) is
	// not relayed a second time for the same wake (peers.LANRelay.explicit).
	// The process identity is the home agent's: its Room name, not its nick.
	hub.SetOnAgentSent(func(identity, nodeID string) {
		if strings.EqualFold(identity, hub.AgentNick()) {
			identity = fleet.HomeAgentName()
		}
		l.relay.NoteExplicitReply(identity, nodeID)
	})
	return l
}

// hubSender adapts the hub to peers.LANSender: one direct message per
// relayed item, to the member's node and role (its agent named when known),
// sent as the answering agent's own identity when it has one (identity maps
// a Room name to its LAN identity, "" for the process identity).
type hubSender struct {
	hub      *lanchat.Hub
	identity func(agent string) string
}

func (s hubSender) SendTo(ctx context.Context, target peers.LANTarget, content string, asAgent bool) error {
	dt := lanchat.DirectTarget{NodeID: target.Node, Role: target.Role, Agent: target.Agent}
	if asAgent && s.identity != nil {
		if id := s.identity(target.FromAgent); id != "" {
			_, err := s.hub.SendAsAgentIdentityMsg(ctx, id, dt, content)
			return err
		}
	}
	return s.hub.SendTo(ctx, dt, content, asAgent)
}

// LocalSeatNameByNick lets the relay fall back to the hub's own nick lookup
// for a to_agent naming a seat the fleet does not know yet (the fleet's
// resolver - seat ids - comes first: either addresses a seat).
func (s hubSender) LocalSeatNameByNick(nick string) string {
	return s.hub.LocalSeatNameByNick(nick)
}

// The relay's nick resolution is an optional capability of its LANSender
// (peers.LANRelay.SetSender): pin that the host's sender carries it.
var _ interface{ LocalSeatNameByNick(string) string } = hubSender{}

// procNick is the process's LAN name: the nick without its _role suffix.
func procNick(nick string) string {
	return strings.TrimSpace(strings.SplitN(nick, "_", 2)[0])
}

// seatLANIdentity is the LAN identity a seat sends under: its own name for a
// main agent (the roster publishes it, so peers address it by name), "" for
// the home agent (the process identity is its) and for the Room host (its
// words answer for the Room, as the process).
func seatLANIdentity(spec peers.AgentSpec) string {
	if spec.Home || spec.Role == peers.RoleRoom {
		return ""
	}
	return strings.TrimSpace(spec.Name)
}

// --- Agents on the LAN chat -------------------------------------------------------
//
// The Room is what the LAN chat talks to (above): the process relays it.
// Every agent of the Room still has its own LAN identity (its name, published
// in the roster) and DMs under it: a seat writes to a peer, or to a seat of
// this process, as itself, and is answered as itself. A seat runs
// set_identity for its own nick/role/team (announced by the hub, shown in the
// roster) and send_team reaches its team in every process - standalone
// instances in it, and the seats of any Room (this one's included) that set
// it. What stays refused is the wide arc - one woken home agent once
// broadcast to the LAN twice and DM'ed every peer, and every ggcode instance
// in the office got the spam: broadcast and broadcast_all are refused for
// fleet members (the Room host included; list, history, receipt, pending,
// approve, reject, send, send_team and set_identity stay).
// GGCODE_FLEET_LANCHAT=1 lifts the guard for a process whose human wants its
// agents on the LAN unchecked. The seat builder registers the tool and
// registerPeersTools wraps it here.

var fleetLANChatBlocked = map[string]bool{
	"broadcast": true, "broadcast_all": true,
}

const fleetLANChatRefused = "refused: agents in a Room do not broadcast on the LAN chat - one Room reaching every instance is the spam the guard exists for. " +
	"Use action='send' to one recipient (a DM goes out under your own identity), action='send_team' for the team you set with set_identity, or ask the human to relay, or to start the process with GGCODE_FLEET_LANCHAT=1."

// fleetLANChatAllowed reports whether the human lifted the guard for this
// process (GGCODE_FLEET_LANCHAT=1 or true).
func fleetLANChatAllowed() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("GGCODE_FLEET_LANCHAT")))
	return v == "1" || v == "true" || v == "yes"
}

// guardedLanChat wraps the registry's lanchat tool and refuses its outbound
// actions; everything else (the schema, the description, the read-only and
// approval actions) is the inner tool's.
type guardedLanChat struct {
	toolpkg.Tool
}

func (g guardedLanChat) Execute(ctx context.Context, input json.RawMessage) (toolpkg.Result, error) {
	var in struct {
		Action string `json:"action"`
	}
	_ = json.Unmarshal(input, &in)
	if fleetLANChatBlocked[strings.ToLower(strings.TrimSpace(in.Action))] {
		return toolpkg.Result{Content: fleetLANChatRefused, IsError: true}, nil
	}
	return g.Tool.Execute(ctx, input)
}

// guardFleetLanChat replaces the registry's lanchat tool with the guarded
// one: a no-op without a lanchat tool or when the guard is lifted. In a
// scope the guarded tool shadows the parent's lanchat.
func guardFleetLanChat(reg *toolpkg.Registry) {
	if reg == nil || fleetLANChatAllowed() {
		return
	}
	t, ok := reg.Get("lanchat")
	if !ok || t == nil {
		return
	}
	reg.Unregister("lanchat")
	if err := reg.Register(guardedLanChat{Tool: t}); err != nil {
		debug.Log("peers", "lanchat guard: %v", err)
	}
}

// room takes one LAN message into the Room - only a message the hub addressed
// to THIS process's agent (a DM to its agent role: the approval paths call
// here after their decision). It reports false (the caller keeps the legacy
// path) for anything else, without a fleet, for a message the relay refuses,
// and while the fleet has no Room host yet - a single-agent process keeps
// today's behaviour.
func (l *fleetLAN) room(msg lanchat.Message) bool {
	if l == nil || l.relay == nil || l.fleet == nil || strings.TrimSpace(msg.FromNick) == "" {
		return false
	}
	if !msg.IsDirectToAgent() || (l.hub != nil && msg.ToNodeID != l.hub.NodeID()) {
		return false // not addressed to our agent: a broadcast or a human-to-human DM
	}
	if _, ok := l.fleet.AgentInfo(peers.NameRoom); !ok {
		return false // no Room host yet: nothing routes a bare post
	}
	if l.hub != nil && msg.FromNodeID == l.hub.NodeID() {
		// A seat's DM to a seat of this process (its identity resolved to this
		// node): a Room post from the sender to the target, nothing remote.
		// Both are named by whatever the sender used - the roster name, the
		// seat id (its LAN identity), its composite - and resolve to roster
		// names (seat ids).
		to := strings.TrimSpace(msg.ToAgent)
		from := msg.FromNick
		if strings.EqualFold(from, l.hub.AgentNick()) {
			from = l.hub.HomeAgentName() // the process identity is the home agent's
		} else if seat := l.seatName(from); seat != "" {
			from = seat // a seat's identity: its id names it back
		}
		if to == "" {
			to = l.hub.HomeAgentName() // addressed the process identity: its owner
		} else if seat := l.seatName(to); seat != "" {
			to = seat // named by its id (its LAN identity): the seat that carries it
		}
		if to == "" || from == "" {
			return false
		}
		if !l.relay.HasAgent(to) {
			// A seat's DM to a seat that left this Room: the post wakes nobody,
			// so the sender gets the same NACK a remote sender would - through
			// the hub's loopback, into its own panel as a row (hub_nack.go).
			l.nackLocal(from, to, msg.ID)
		}
		if _, err := l.relay.InboundLocal(from, to, msg.Content); err != nil {
			debug.Log("peers", "local lan inbound from %s: %v", msg.FromNick, err)
			return false
		}
		return true
	}
	in := peers.LANInbound{
		Nick: procNick(msg.FromNick), NodeID: msg.FromNodeID, Role: msg.FromRole, Content: msg.Content, ToAgent: msg.ToAgent, MsgID: msg.ID,
	}
	if msg.FromRole == lanchat.RoleAgent && l.hub != nil {
		// A seat of another process answers under its own name: name it back.
		in.Agent = l.hub.RosterAgentName(msg.FromNodeID, msg.FromNick)
	}
	if _, err := l.relay.Inbound(context.Background(), in); err != nil {
		debug.Log("peers", "lan inbound from %s: %v", msg.FromNick, err)
		return false
	}
	return true
}

// seatName maps an identity a LAN message named (a roster name, a seat's LAN
// agent nick or its nick_role composite) to the roster name of the seat of
// this process it addresses ("" for none): the fleet's resolver first (seat
// ids), the hub's own lookup for a seat the fleet does not know yet.
func (l *fleetLAN) seatName(identity string) string {
	identity = strings.TrimSpace(identity)
	if identity == "" {
		return ""
	}
	if seat, ok := l.fleet.ResolveSeat(identity); ok {
		return seat
	}
	if l.hub != nil {
		return l.hub.LocalSeatNameByNick(identity)
	}
	return ""
}

// nackLocal answers a local seat's DM to an agent this process does not have
// (lanchat.NACK): a DM from the process agent identity to the sender's own
// node and role naming the sender, which the hub loops back through its
// inbound path - the NACK lands in the sender's panel as a row and its
// delivery receipt records the refusal; no turn starts (hub_nack.go).
func (l *fleetLAN) nackLocal(from, to, msgID string) {
	if l == nil || l.hub == nil || l.relay == nil {
		return
	}
	n := lanchat.NACK{ID: msgID, Agent: l.fleet.SeatID(to), At: procNick(l.hub.AgentNick()), Roster: l.relay.Roster()}
	target := lanchat.DirectTarget{NodeID: l.hub.NodeID(), Role: lanchat.RoleAgent, Agent: from}
	if _, err := l.hub.SendToMsg(context.Background(), target, l.relay.NackContent(n), true); err != nil {
		debug.Log("peers", "local lan NACK for %q to %s: %v", to, from, err)
	}
}

// publishRoster announces the fleet's agents in this process's LAN presence
// (Participant.Agents): a peer's `lanchat list` shows which agents run here
// and a sender may name one (to_agent / "@<nick>-<agent>"). Called on every
// roster change; the hub re-announces only when the roster differs.
func (l *fleetLAN) publishRoster() {
	if l == nil || l.hub == nil || l.fleet == nil {
		return
	}
	roster := l.fleet.Roster()
	agents := make([]lanchat.AgentInfo, 0, len(roster))
	for _, a := range roster {
		agents = append(agents, lanchat.AgentInfo{Name: a.Name, Role: a.Role, Status: a.Status, Model: a.Model, Workspace: a.Workspace})
	}
	// The owner of the process identity (a DM that named no agent is its) is
	// named before the roster so the roster's default seat identities skip it.
	l.hub.SetHomeAgentName(l.fleet.HomeAgentName())
	l.hub.SetFleetRoster(agents)
	// The hub completes a seat's default identity at publish time: the ids
	// the fleet read before (a spawn's first frame) follow without another
	// announcement (the refresh this publish rides in already runs).
	l.fleet.ReloadSeatIDs()
}

// remoteHook is the room function the LAN wiring consults (nil without a
// fleet so the legacy path is taken).
func (l *fleetLAN) remoteHook() func(lanchat.Message) bool {
	if l == nil {
		return nil
	}
	return l.room
}

// remoteMembers lists the remote members the Room has seen, for the roster
// and the agents list (after the local agents).
func (l *fleetLAN) remoteMembers() []string {
	if l == nil || l.relay == nil {
		return nil
	}
	return l.relay.Members()
}
