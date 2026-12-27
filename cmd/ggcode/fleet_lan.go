package main

import (
	"context"
	"strings"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/peers"
)

// LAN relay of the Room (peer-agents design §3.7, tasks.md #22).
//
// The LAN identity belongs to the process (one nick_role in the hub). With a
// fleet, the Room is what LAN chat talks to: an inbound LAN message enters
// the Room as a post of the remote member ("nick/role" for a human,
// "nick/agent" for another process's agent) and the Room routes it - a bare
// human post reaches the Room agent, an @mention wakes that agent; the local
// posts go out under the process identity ("<agent> text" for an agent's
// post). peer_ask across machines rides the Room's reply token (peers.LANRelay).
//
// The hub's approval flow is unchanged: a message that needs approval still
// waits for it; only the delivery of an approved message changes (the Room
// instead of a home-agent turn). Without a fleet the legacy path is taken.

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

// hubSender adapts the hub to peers.LANSender (the hub's broadcast takes
// attachments).
type hubSender struct{ hub *lanchat.Hub }

func (s hubSender) SendBroadcast(ctx context.Context, content string) error {
	return s.hub.SendBroadcast(ctx, content, nil)
}

func (s hubSender) BroadcastAsAgent(ctx context.Context, content string) error {
	return s.hub.BroadcastAsAgent(ctx, content)
}

// procNick is the process's LAN name: the nick without its _role suffix.
func procNick(nick string) string {
	return strings.TrimSpace(strings.SplitN(nick, "_", 2)[0])
}

// room takes one LAN message into the Room. It reports false (the caller
// keeps the legacy path) without a fleet, for a message the relay refuses,
// and while the fleet has no Room host yet - a single-agent process keeps
// today's behaviour.
func (l *fleetLAN) room(msg lanchat.Message) bool {
	if l == nil || l.relay == nil || l.fleet == nil || strings.TrimSpace(msg.FromNick) == "" {
		return false
	}
	if _, ok := l.fleet.AgentInfo(peers.NameRoom); !ok {
		return false // no Room host yet: nothing routes a bare post
	}
	if _, err := l.relay.Inbound(context.Background(), procNick(msg.FromNick), msg.FromRole, msg.Content); err != nil {
		debug.Log("peers", "lan inbound from %s: %v", msg.FromNick, err)
		return false
	}
	return true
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
