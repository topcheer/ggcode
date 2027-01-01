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
// The console actions of tasks.md #20 (agent_spawn, agent_close, agent_focus,
// session_search, board_action, catch_up) live in server_websocket_fleet_actions.go.
// An unknown agent is answered with {"type":"error","error":...,"agent":...};
// every error of a fleet action also names the action it answers.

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

// fleetHub is the fleet face of one Server: the injected source, the optional
// session lister and the connected sockets receiving frames. Built lazily by
// Server.fleet() (tests build zero-value Servers too); every field is guarded
// by mu.
type fleetHub struct {
	mu     sync.Mutex
	src    FleetSource
	lister SessionLister
	sinks  map[*wsOutbound]struct{}
	// command runs a slash command typed in a browser's Room composer on the
	// host (nil: slashes are posted as text, the pre-Room behaviour).
	command func(text string) error
}

func (s *Server) fleet() *fleetHub {
	s.fleetOnce.Do(func() {
		s.fleetHub = &fleetHub{sinks: map[*wsOutbound]struct{}{}}
	})
	return s.fleetHub
}

// fleetSource returns the injected fleet source (nil: the host has no fleet).
func (s *Server) fleetSource() FleetSource {
	h := s.fleet()
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.src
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

// SetFleetCommandFn installs the host's runner for slash commands typed in a
// browser's Room composer (/room, /agent, /webui...): without it the text is
// posted to the Room as a human message and the host LLM reads a command the
// human meant for the process. The runner posts its answer to the Room
// itself (a notice row, or the home shell's output echoed by the host).
func (s *Server) SetFleetCommandFn(fn func(text string) error) {
	h := s.fleet()
	h.mu.Lock()
	h.command = fn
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
// fleet_focus and the console actions of server_websocket_fleet_actions.go) and
// reports whether the message was one; every outcome answers the client
// (fleet_ack or error) on the spot.
func (s *Server) handleFleetAction(msgBytes []byte, send func(interface{})) bool {
	var head struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(msgBytes, &head) != nil {
		return false
	}
	if !fleetActionTypes[head.Type] {
		return false
	}
	src := s.fleetSource()
	if src == nil {
		send(fleetErrorFrame(head.Type, "", "fleet not available"))
		return true
	}
	switch head.Type {
	case tunnel.CmdRoomPost:
		s.fleetRoomPost(src, msgBytes, send)
	case tunnel.CmdFleetFocus, wsActAgentFocus:
		s.fleetFocus(src, msgBytes, send)
	default:
		return s.handleFleetConsoleAction(src, head.Type, msgBytes, send)
	}
	return true
}

// fleetRoomPost posts text to the Room as the human; with an agent the text
// becomes an @mention so the Room's own routing wakes that agent (the post
// stays in the log for everyone).
func (s *Server) fleetRoomPost(src FleetSource, msgBytes []byte, send func(interface{})) {
	var act tunnel.RoomPostActionData
	if err := json.Unmarshal(msgBytes, &act); err != nil {
		send(fleetErrorFrame(tunnel.CmdRoomPost, "", "invalid room_post action"))
		return
	}
	text := strings.TrimSpace(act.Text)
	if text == "" {
		send(fleetErrorFrame(tunnel.CmdRoomPost, "", "message must contain text"))
		return
	}
	// A slash command is for the host, never a prompt for the Room host LLM
	// (the TUI composer does the same). Without a runner the text is posted
	// as before, so a host without the fleet command set keeps working.
	if strings.HasPrefix(text, "/") && strings.TrimSpace(act.Agent) == "" {
		h := s.fleet()
		h.mu.Lock()
		command := h.command
		h.mu.Unlock()
		if command != nil {
			if err := command(text); err != nil {
				send(fleetErrorFrame(tunnel.CmdRoomPost, "", err.Error()))
				return
			}
			send(map[string]interface{}{"type": wsFleetAck, "action": tunnel.CmdRoomPost, "cursor": src.Cursor().Room})
			return
		}
	}
	if agent := strings.TrimSpace(act.Agent); agent != "" {
		// A browser may name the agent by its seat id (the id it shows); the
		// Room routes by roster name (peers.Fleet.ResolveSeat).
		agent = peers.ResolveSeatFrom(src, agent)
		if _, ok := src.Agent(agent); !ok {
			send(unknownAgentFrame(tunnel.CmdRoomPost, agent))
			return
		}
		// Addressed through the Room's own routing: the mention wakes
		// the agent and the post stays in the log for everyone. The mention
		// names the seat by its id (what humans and models read).
		if !peers.AddressedThrough(src, peers.Message{Text: text}, agent) {
			text = "@" + peers.SeatIDFrom(src, agent) + " " + text
		}
	}
	msg, err := src.HumanSay(text)
	if err != nil {
		send(fleetErrorFrame(tunnel.CmdRoomPost, "", err.Error()))
		return
	}
	// The room_post event itself reaches the sender like every other
	// subscriber; the ack names the cursor its message got.
	send(map[string]interface{}{"type": wsFleetAck, "action": tunnel.CmdRoomPost, "cursor": msg.ID})
}

// fleetFocus records which agent the client looks at ("" / "room" = the Room
// view); the fleet_focus event reaches every subscriber.
func (s *Server) fleetFocus(src FleetSource, msgBytes []byte, send func(interface{})) {
	var act tunnel.FleetFocusActionData
	if err := json.Unmarshal(msgBytes, &act); err != nil {
		send(fleetErrorFrame(tunnel.CmdFleetFocus, "", "invalid fleet_focus action"))
		return
	}
	agent := strings.TrimSpace(act.Agent)
	if agent == "room" {
		agent = ""
	}
	if agent != "" {
		if _, ok := src.Agent(agent); !ok {
			send(unknownAgentFrame(tunnel.CmdFleetFocus, agent))
			return
		}
	}
	if err := src.SetFocus(agent); err != nil {
		send(fleetErrorFrame(tunnel.CmdFleetFocus, agent, err.Error()))
		return
	}
	send(map[string]interface{}{"type": wsFleetAck, "action": tunnel.CmdFleetFocus, "agent": agent})
}

func unknownAgentFrame(action, agent string) map[string]interface{} {
	return fleetErrorFrame(action, agent, fmt.Sprintf("unknown agent %q", agent))
}

// fleetErrorFrame is the error answer of a fleet action: it names the action
// and, when there is one, the agent the action addressed.
func fleetErrorFrame(action, agent, errText string) map[string]interface{} {
	m := map[string]interface{}{"type": "error", "error": errText}
	if action != "" {
		m["action"] = action
	}
	if agent != "" {
		m["agent"] = agent
	}
	return m
}
