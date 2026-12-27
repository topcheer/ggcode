package webui

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// Fleet / Room client events (peer-agents tasks.md #11). A host injects its
// fleet with SetFleetSource and forwards every peers.FleetEvent to
// EmitFleetEvent (the fleet has one sink; the host fans it out - cmd/ggcode
// feeds this server and the mobile share broker). Every connected chat socket
// then receives the fleet frames next to the chat stream, exactly where the
// subagent_delta frames ride, and a (re)connecting client gets the events
// after the cursor it saw last:
//
//	?cursor=room=12;alice=40   (the newest room_post cursor and, per agent,
//	                            the newest agent_text cursor the client has)
//
// Frame contract (the payload flattened next to the envelope):
//
//	{"type":"room_post","agent":from,"cursor":n,"at":ts,"kind":"post","text":...}
//	{"type":"agent_spawn","agent":name,"role":...,"model":...,"workspace":...,"status":...}
//	{"type":"agent_status","agent":name,"status":...,"inflight":...,"unread":n,
//	 "approvals":n,"model":...,"workspace":...,"role":...}
//	{"type":"agent_text","agent":name,"cursor":k,"at":ts,"kind":"text|reasoning|
//	 tool_call|tool_result","text":...,"tool":...,"tool_id":...,"is_error":...}
//	{"type":"board_update","reason":"leave|change|replay","plans":[...]}
//	{"type":"fleet_focus","agent":name}          ("" = the Room view)
//	{"type":"fleet_replay_done","cursor":"room=..;alice=.."}   (end of the replay)
//
// Actions (client -> host) carry the agent they address:
//
//	{"type":"room_post","text":"...","agent":"optional"}   -> fleet_ack / error
//	{"type":"fleet_focus","agent":"name"}                  -> fleet_ack / error
//
// An unknown agent is answered with {"type":"error","error":...,"agent":...}.

// wsFleetReplayDone closes the connect-time replay and carries the cursor a
// client resumes from after consuming every replayed frame.
const wsFleetReplayDone = "fleet_replay_done"

// wsFleetAck acknowledges a fleet action.
const wsFleetAck = "fleet_ack"

// fleetEventSendTimeout bounds how long a state frame (everything but the
// delta-like agent_text) waits for a connection's write buffer.
const fleetEventSendTimeout = 5 * time.Second

// FleetSource is the fleet face the WebUI needs; *peers.Fleet implements it.
type FleetSource interface {
	// Replay / Cursor build the connect-time replay (see peers.Fleet.Replay).
	Replay(cursor peers.FleetCursor, maxRoom, maxText int) []peers.FleetEvent
	Cursor() peers.FleetCursor
	// Agent validates an action's agent against the roster.
	Agent(name string) (*peers.Agent, bool)
	// HumanSay posts to the Room as the human.
	HumanSay(text string) (peers.Message, error)
	// SetFocus records which agent the client looks at ("" = the Room).
	SetFocus(name string) error
}

var _ FleetSource = (*peers.Fleet)(nil)

// fleetHub is the fleet face of one Server: the injected source and the
// connected sockets receiving frames. It lives in a package-level table keyed
// by the Server because server.go is outside the file list of #11 - the two
// fields belong on Server with the next change there.
type fleetHub struct {
	mu    sync.Mutex
	src   FleetSource
	sinks map[*wsOutbound]struct{}
}

var fleetHubs sync.Map // *Server -> *fleetHub

func (s *Server) fleet() *fleetHub {
	if h, ok := fleetHubs.Load(s); ok {
		return h.(*fleetHub)
	}
	h, _ := fleetHubs.LoadOrStore(s, &fleetHub{sinks: map[*wsOutbound]struct{}{}})
	return h.(*fleetHub)
}

// SetFleetSource injects the fleet whose events this server replays on
// (re)connect and whose actions it dispatches; nil removes it. Live frames
// arrive through EmitFleetEvent (the host owns the fleet's single sink).
func (s *Server) SetFleetSource(src FleetSource) {
	h := s.fleet()
	h.mu.Lock()
	h.src = src
	h.mu.Unlock()
}

// registerFleetSink adds a connection's outbound channel to the fleet frame
// recipients; the returned function removes it. Without a source nothing is
// registered (the host has no fleet: no frames, no replay, as before).
func (s *Server) registerFleetSink(out *wsOutbound) func() {
	h := s.fleet()
	h.mu.Lock()
	src := h.src
	if src != nil {
		h.sinks[out] = struct{}{}
	}
	h.mu.Unlock()
	if src == nil {
		return func() {}
	}
	return func() {
		h.mu.Lock()
		delete(h.sinks, out)
		h.mu.Unlock()
	}
}

// EmitFleetEvent broadcasts one fleet event to every connected socket. The
// state frames (spawn / status / post / board / focus) wait for buffer space
// like the queue events - losing one would leave a client stale until it
// reconnects; agent_text is delta-like and dropped when the buffer is full:
// the gap in its cursor tells the client to resync through the cursor replay.
func (s *Server) EmitFleetEvent(ev peers.FleetEvent) {
	h := s.fleet()
	h.mu.Lock()
	sinks := make([]*wsOutbound, 0, len(h.sinks))
	for out := range h.sinks {
		sinks = append(sinks, out)
	}
	h.mu.Unlock()
	if len(sinks) == 0 {
		return
	}
	frame := fleetFrame(ev)
	if ev.Kind == peers.EventAgentText {
		for _, out := range sinks {
			out.send(frame)
		}
		return
	}
	for _, out := range sinks {
		out := out
		safego.Go("webui.fleetEvent", func() {
			if !out.sendWait(frame, fleetEventSendTimeout) {
				debug.Log("webui", "ws write channel unavailable (closed or full after %s), dropped fleet event %s %s", fleetEventSendTimeout, ev.Kind, ev.Agent)
			}
		})
	}
}

// connectFleetFrames builds the (re)connect replay after cursorStr (the
// `cursor` query parameter; empty or malformed replays from the start) and
// the fleet_replay_done marker. No source -> nil.
func (s *Server) connectFleetFrames(cursorStr string) []map[string]interface{} {
	h := s.fleet()
	h.mu.Lock()
	src := h.src
	h.mu.Unlock()
	if src == nil {
		return nil
	}
	cursor, err := peers.ParseFleetCursor(cursorStr)
	if err != nil {
		debug.Log("webui", "fleet cursor %q: %v (replaying from the start)", cursorStr, err)
		cursor = peers.FleetCursor{Text: map[string]uint64{}}
	}
	events := src.Replay(cursor, 0, 0)
	frames := make([]map[string]interface{}, 0, len(events)+1)
	for _, ev := range events {
		frames = append(frames, fleetFrame(ev))
	}
	frames = append(frames, map[string]interface{}{"type": wsFleetReplayDone, "cursor": src.Cursor().String()})
	return frames
}

// fleetFrame flattens one fleet event into its WS frame: type, agent, the
// cursor of the cursor-bearing kinds, the time, then the payload's fields.
func fleetFrame(ev peers.FleetEvent) map[string]interface{} {
	m := map[string]interface{}{"type": ev.Kind, "agent": ev.Agent}
	switch ev.Kind {
	case peers.EventRoomPost, peers.EventAgentText:
		m["cursor"] = ev.Cursor
	}
	if !ev.At.IsZero() {
		m["at"] = ev.At.UTC().Format(time.RFC3339Nano)
	}
	if ev.Data != nil {
		raw, err := json.Marshal(ev.Data)
		if err != nil {
			debug.Log("webui", "fleet event %s %s: payload not serializable: %v", ev.Kind, ev.Agent, err)
			return m
		}
		fields := map[string]interface{}{}
		if json.Unmarshal(raw, &fields) != nil {
			return m
		}
		for k, v := range fields {
			if _, envelope := m[k]; !envelope {
				m[k] = v
			}
		}
	}
	return m
}

// handleFleetAction dispatches the fleet actions of a client (room_post,
// fleet_focus) and reports whether the message was one; every outcome answers
// the client (fleet_ack or error) on the spot.
func (s *Server) handleFleetAction(msgBytes []byte, send func(interface{})) bool {
	var head struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(msgBytes, &head) != nil {
		return false
	}
	if head.Type != tunnel.CmdRoomPost && head.Type != tunnel.CmdFleetFocus {
		return false
	}
	h := s.fleet()
	h.mu.Lock()
	src := h.src
	h.mu.Unlock()
	if src == nil {
		send(map[string]interface{}{"type": "error", "error": "fleet not available"})
		return true
	}
	switch head.Type {
	case tunnel.CmdRoomPost:
		var act tunnel.RoomPostActionData
		if err := json.Unmarshal(msgBytes, &act); err != nil {
			send(map[string]interface{}{"type": "error", "error": "invalid room_post action"})
			return true
		}
		text := strings.TrimSpace(act.Text)
		if text == "" {
			send(map[string]interface{}{"type": "error", "error": "message must contain text"})
			return true
		}
		if agent := strings.TrimSpace(act.Agent); agent != "" {
			if _, ok := src.Agent(agent); !ok {
				send(unknownAgentFrame(agent))
				return true
			}
			// Addressed through the Room's own routing: the mention wakes
			// the agent and the post stays in the log for everyone.
			if !peers.Addressed(peers.Message{Text: text}, agent) {
				text = "@" + agent + " " + text
			}
		}
		msg, err := src.HumanSay(text)
		if err != nil {
			send(map[string]interface{}{"type": "error", "error": err.Error()})
			return true
		}
		// The room_post event itself reaches the sender like every other
		// subscriber; the ack names the cursor its message got.
		send(map[string]interface{}{"type": wsFleetAck, "action": tunnel.CmdRoomPost, "cursor": msg.ID})
	case tunnel.CmdFleetFocus:
		var act tunnel.FleetFocusActionData
		if err := json.Unmarshal(msgBytes, &act); err != nil {
			send(map[string]interface{}{"type": "error", "error": "invalid fleet_focus action"})
			return true
		}
		agent := strings.TrimSpace(act.Agent)
		if agent == "room" {
			agent = ""
		}
		if agent != "" {
			if _, ok := src.Agent(agent); !ok {
				send(unknownAgentFrame(agent))
				return true
			}
		}
		if err := src.SetFocus(agent); err != nil {
			send(map[string]interface{}{"type": "error", "error": err.Error(), "agent": agent})
			return true
		}
		send(map[string]interface{}{"type": wsFleetAck, "action": tunnel.CmdFleetFocus, "agent": agent})
	}
	return true
}

func unknownAgentFrame(agent string) map[string]interface{} {
	return map[string]interface{}{"type": "error", "error": fmt.Sprintf("unknown agent %q", agent), "agent": agent}
}
