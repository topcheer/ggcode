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
// addressed only).
//
// The LAN identity belongs to the process (one nick_role in the hub), and so
// does the Room: no Room post is broadcast. With a fleet, the Room is what
// an ADDRESSED LAN message talks to - the hub's two approval paths (a human's
// DM to our agent after approval, another process's agent once verified)
// deliver into the Room as a post of the remote member ("nick/role" for a
// human, "nick/agent" for another process's agent) and the Room routes it:
// a bare human post reaches the Room agent, an @mention wakes that agent.
// The Room's answer goes back to that member only, as a DM to its node
// (peers.LANRelay); the process's agents are published in its LAN presence
// so a peer knows which one to address (hub.SetFleetRoster).
//
// The hub's approval rule is unchanged: a human's message to our agent still
// waits for approval, a verified agent's does not. Broadcasts and human-to-
// human DMs never enter the Room (the legacy human inbox shows them).
// Without a fleet the legacy path is taken.

type fleetLAN struct {
	hub   *lanchat.Hub
	fleet *peers.Fleet
	relay *peers.LANRelay
}

// newFleetLAN wires the relay's outbound side to the hub. nil when either
// side is missing (no LAN chat, or no fleet).
func newFleetLAN(hub *lanchat.Hub, fleet *peers.Fleet) *fleetLAN {
	if hub == nil || fleet == nil {
		return nil
	}
	l := &fleetLAN{hub: hub, fleet: fleet, relay: fleet.LAN()}
	l.relay.SetSender(hubSender{hub}, procNick(hub.AgentNick()))
	return l
}

// hubSender adapts the hub to peers.LANSender: one direct message per
// relayed item, to the member's node and role (its agent named when known).
type hubSender struct{ hub *lanchat.Hub }

func (s hubSender) SendTo(ctx context.Context, target peers.LANTarget, content string, asAgent bool) error {
	return s.hub.SendTo(ctx, lanchat.DirectTarget{NodeID: target.Node, Role: target.Role, Agent: target.Agent}, content, asAgent)
}

// procNick is the process's LAN name: the nick without its _role suffix.
func procNick(nick string) string {
	return strings.TrimSpace(strings.SplitN(nick, "_", 2)[0])
}

// --- Agents on the LAN chat -------------------------------------------------------
//
// The Room is what the LAN chat talks to (above): the process relays it.
// A fleet member driving lanchat itself duplicates that at best - at worst
// one woken home agent DM'ed every peer on the LAN and broadcast twice, and
// every ggcode instance in the office got the spam. Fleet members (the Room
// host included) therefore get a lanchat tool whose outbound actions are
// refused (list, history, receipt, pending, approve and reject stay);
// GGCODE_FLEET_LANCHAT=1 lifts the guard for a process whose human wants its
// agents on the LAN. The seat builder registers the tool and
// registerPeersTools wraps it here.

var fleetLANChatBlocked = map[string]bool{
	"send": true, "broadcast": true, "broadcast_all": true, "send_team": true, "set_identity": true,
}

const fleetLANChatRefused = "refused: agents in a Room do not use the LAN chat themselves - the Room answers the LAN for them (an addressed message enters the Room; its reply goes back to the sender). " +
	"Ask the human to relay, or to start the process with GGCODE_FLEET_LANCHAT=1."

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
	if _, err := l.relay.Inbound(context.Background(), peers.LANInbound{
		Nick: procNick(msg.FromNick), NodeID: msg.FromNodeID, Role: msg.FromRole, Content: msg.Content, ToAgent: msg.ToAgent,
	}); err != nil {
		debug.Log("peers", "lan inbound from %s: %v", msg.FromNick, err)
		return false
	}
	return true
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
	l.hub.SetFleetRoster(agents)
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
