package tunnel

// The Room and its agents on the phone (peer-agents tasks.md #19, US8): the
// fleet seam of the share broker, the fleet actions a paired phone sends, the
// cursor replay and the filtered push path. The frames are the fleet's own
// events (EventRoomPost ... EventFleetFocus, #11) plus agent_approval,
// fleet_replay_done, notification, session_search_result and fleet_ack; the
// contract for the app team is docs/guide/mobile.md, "Room and agents". The
// host injects its *peers.Fleet with SetFleetSource and feeds every
// peers.FleetEvent to PushFleetFrame; nothing here imports cmd/ggcode.
//
// The Room is opt-in from the phone (fleetWanted): until a client sends its
// first fleet action - a fleet-aware app sends fleet_resume right after
// `connected` - PushFleetFrame pushes nothing and nothing is sent on connect.
// The current app has no case for a fleet frame and drops it without
// advancing its applied cursor, so the next chat frame looks like an ordinal
// gap and starts a gap-recovery reconnect loop.

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/session"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// FleetSource is the fleet face the share broker needs: the same five methods
// as the WebUI's (server_websocket_fleet.go), so one *peers.Fleet serves both
// clients. The capabilities below are discovered by type assertion; a source
// without one answers feature_unavailable for the action that needs it.
type FleetSource interface {
	// Replay / Cursor build the (re)connect and fleet_resume replay (peers.Fleet.Replay).
	Replay(cursor peers.FleetCursor, maxRoom, maxText int) []peers.FleetEvent
	Cursor() peers.FleetCursor
	// Agent validates an action's agent against the roster.
	Agent(name string) (*peers.Agent, bool)
	// HumanSay posts to the Room as the human.
	HumanSay(text string) (peers.Message, error)
	// SetFocus records which agent the client looks at ("" = the Room).
	SetFocus(name string) error
}

// FleetPrompter delivers a prompt to one agent without the Room - the Reply
// box of its panel. *peers.Fleet through Direct.
type FleetPrompter interface {
	Direct(name, text string) error
}

// FleetSpawner builds and registers an agent - the spawn sheet. *peers.Fleet.
type FleetSpawner interface {
	SpawnBuilt(spec peers.AgentSpec, model string) (*peers.Agent, error)
	// EnsureHost brings up the Room host once two or more agents exist (the
	// TUI's afterSpawn): a spawn from the phone gets the same Room as one
	// from the terminal, the browser or the desktop.
	EnsureHost() (*peers.Agent, error)
}

// FleetCloser removes an agent - the close action. *peers.Fleet.
type FleetCloser interface {
	Close(name, by string, force bool) (bool, error)
}

// FleetRoomController switches Room mode and names the Room - the phone's
// Room mode switch and rename. *peers.Fleet.
type FleetRoomController interface {
	StartRoom() (*peers.Agent, error)
	CloseRoom() error
	SetRoomName(name string) error
	RoomOn() bool
}

// ApprovalResolver applies a decision (DecisionAllow / DecisionDeny) to ONE
// agent's pending approval and reports whether that agent had it. The host
// implements it over the seats' approval dialogs; a card of another agent is
// never touched - the broker refuses a mismatched id before calling it.
type ApprovalResolver interface {
	ResolveApproval(agent, id string, decision string) bool
}

// SessionLister is the read-only session store the spawn sheet's picker
// searches: the session_search tool's lister (*session.JSONLStore).
type SessionLister = toolpkg.SessionLister

var (
	_ FleetSource   = (*peers.Fleet)(nil)
	_ FleetPrompter = (*peers.Fleet)(nil)
	_ FleetSpawner  = (*peers.Fleet)(nil)
	_ FleetCloser   = (*peers.Fleet)(nil)
)

// SetFleetSource injects the fleet whose Room the share carries: its events
// (through PushFleetFrame) are streamed once the client opted in, the fleet
// actions are answered through it and fleet_resume replays its Room. nil
// removes it (no fleet frames, every fleet action answers fleet_unavailable).
func (b *Broker) SetFleetSource(src FleetSource) {
	b.fleetMu.Lock()
	b.fleetSrc = src
	b.fleetMu.Unlock()
}

// SetFleetCommandFn installs the host's runner for slash commands typed in
// the phone's Room composer (/room, /agent, /webui...): without it the text
// is posted to the Room as a human message and the host LLM reads a command
// the human meant for the process. The runner's answer reaches the phone as
// a Room notice row (the host echoes the home shell's output).
func (b *Broker) SetFleetCommandFn(fn func(text string) error) {
	b.fleetMu.Lock()
	b.fleetCommand = fn
	b.fleetMu.Unlock()
}

// SetFleetSessionLister injects the session store behind the spawn sheet's
// picker (session_search); nil disables the search.
func (b *Broker) SetFleetSessionLister(l SessionLister) {
	b.fleetMu.Lock()
	b.fleetSessions = l
	b.fleetMu.Unlock()
}

// SetFleetApprovalResolver injects the per-agent approval seam of the host;
// nil keeps only the legacy path (the home agent's dialog through the host's
// approval_response handler).
func (b *Broker) SetFleetApprovalResolver(r ApprovalResolver) {
	b.fleetMu.Lock()
	b.fleetApprovals = r
	b.fleetMu.Unlock()
}

func (b *Broker) fleetSource() FleetSource {
	b.fleetMu.RLock()
	defer b.fleetMu.RUnlock()
	return b.fleetSrc
}

func (b *Broker) fleetSessionLister() SessionLister {
	b.fleetMu.RLock()
	defer b.fleetMu.RUnlock()
	return b.fleetSessions
}

func (b *Broker) fleetApprovalResolver() ApprovalResolver {
	b.fleetMu.RLock()
	defer b.fleetMu.RUnlock()
	return b.fleetApprovals
}

func (b *Broker) fleetHomeName() string {
	b.fleetMu.RLock()
	defer b.fleetMu.RUnlock()
	return b.fleetHome
}

// fleetPendingOwner returns the agent a pending approval card belongs to.
func (b *Broker) fleetPendingOwner(id string) (string, bool) {
	b.fleetMu.RLock()
	defer b.fleetMu.RUnlock()
	agent, ok := b.fleetPending[id]
	return agent, ok
}

func (b *Broker) fleetPendingAdd(id, agent string) {
	if id == "" {
		return
	}
	b.fleetMu.Lock()
	if b.fleetPending == nil {
		b.fleetPending = map[string]string{}
	}
	b.fleetPending[id] = agent
	b.fleetMu.Unlock()
}

func (b *Broker) fleetPendingRemove(id string) {
	if id == "" {
		return
	}
	b.fleetMu.Lock()
	delete(b.fleetPending, id)
	b.fleetMu.Unlock()
}

// ---------------------------------------------------------------------------
// Frames

// PushFleetFrame publishes one fleet event to the share's clients the way the
// subagent_* events travel: a recorded gateway message with an event id (so a
// reconnecting client's last_event_id replay carries it), the agent as the
// stream id, the payload as the data - with the event's cursor and time
// spliced into the data for room_post / agent_text (fleetFrameData). It also
// drives the push path: a Room post that mentions the human or is urgent, an
// approval card, the end of an agent's run and an agent leaving produce a
// notification frame, a plain agent post does not. PushFleetEvent is the
// cursor-less form for a bare payload.
//
// Opt-in: nothing is pushed until the client sent a fleet action (the first
// one sets fleetWanted, Stop clears it). A client that never did cannot
// apply these frames, and a frame it drops without advancing its applied
// cursor makes the next chat frame look like an ordinal gap.
func (b *Broker) PushFleetFrame(ev peers.FleetEvent) {
	if ev.Kind == "" || ev.Data == nil {
		return
	}
	// The home agent's name is learned whatever the gate: the legacy
	// approval_request notification (not a fleet frame) is named after it.
	b.noteFleetHome(ev)
	if !b.fleetWanted.Load() {
		return
	}
	data := fleetFrameData(ev)
	if len(data) == 0 {
		return
	}
	b.waitProjectionSync()
	b.enqueueWithBytes(ev.Kind, fleetStreamID(ev), data, true, false)
	b.fleetSideEffects(ev)
}

// fleetStreamID is the stream id of a fleet event: "room" for a Room message,
// "board" / "focus" for the fleet-wide kinds, the agent otherwise.
func fleetStreamID(ev peers.FleetEvent) string {
	switch ev.Kind {
	case peers.EventRoomPost:
		return "room"
	case peers.EventBoardUpdate:
		return "board"
	case peers.EventFleetFocus:
		return "focus"
	}
	if ev.Agent != "" {
		return ev.Agent
	}
	return "room"
}

// fleetFrameData is the Data of a fleet frame: the payload, with the cursor
// and the time of the cursor-bearing kinds spliced in front. They live inside
// the data because the relay re-encodes the envelope from its own struct (an
// envelope field would be dropped); the WebUI puts them next to the type, the
// phone reads them next to the payload fields. A ring sequence starts at 0,
// so the cursor-bearing kinds carry their cursor even when it is 0:
//
//	{"type":"room_post","stream_id":"room","data":{"cursor":12,"at":"...","from":...}}
func fleetFrameData(ev peers.FleetEvent) json.RawMessage {
	payload, err := json.Marshal(ev.Data)
	if err != nil {
		debug.Log("tunnel", "broker: fleet event %s %s: payload not serializable: %v", ev.Kind, ev.Agent, err)
		return nil
	}
	head := ""
	if ev.Cursor != 0 || ev.Kind == peers.EventRoomPost || ev.Kind == peers.EventAgentText {
		head += fmt.Sprintf(`"cursor":%d,`, ev.Cursor)
	}
	if !ev.At.IsZero() {
		at, _ := json.Marshal(ev.At.UTC().Format(time.RFC3339Nano))
		head += `"at":` + string(at) + `,`
	}
	if head == "" || len(payload) < 2 || payload[0] != '{' {
		return payload
	}
	// Both lengths are bounded before they are summed for the allocation
	// (CodeQL go/allocation-size-overflow); an event past the bound is not
	// framed at all - no client reads a frame that size.
	if len(head) > maxFleetFrameBytes || len(payload) > maxFleetFrameBytes {
		debug.Log("tunnel", "broker: fleet event %s %s: payload too large to frame (%d bytes)", ev.Kind, ev.Agent, len(payload))
		return nil
	}
	out := make([]byte, 0, len(head)+len(payload))
	out = append(out, '{')
	out = append(out, head...)
	out = append(out, payload[1:]...)
	return out
}

// maxFleetFrameBytes bounds each half of a framed fleet event.
const maxFleetFrameBytes = 16 << 20

// PushAgentApproval is the per-agent approval card: the host mirrors a seat's
// approval dialog with it (the home agent's legacy approval_request keeps its
// own frame; both take the push path). The card is recorded for replay; the
// broker remembers which agent owns the id so a decision reaches that agent
// only.
func (b *Broker) PushAgentApproval(agent, id, toolName, input string) {
	agent, id = strings.TrimSpace(agent), strings.TrimSpace(id)
	if agent == "" || id == "" {
		return
	}
	b.PushFleetFrame(peers.FleetEvent{Kind: EventAgentApproval, Agent: agent,
		Data: AgentApprovalData{Agent: agent, ID: id, ToolName: toolName, Input: input}})
}

// PushAgentApprovalResolved announces how a card ended (the TUI, the IM or
// another client decided): the phone dismisses it; no notification.
func (b *Broker) PushAgentApprovalResolved(agent, id, decision string) {
	agent, id = strings.TrimSpace(agent), strings.TrimSpace(id)
	if agent == "" || id == "" {
		return
	}
	b.PushFleetFrame(peers.FleetEvent{Kind: EventAgentApproval, Agent: agent,
		Data: AgentApprovalData{Agent: agent, ID: id, Resolved: true, Decision: decision}})
}

// fleetSideEffects is what a pushed fleet frame means beyond the stream: the
// home agent's name (its agent_spawn), the push path for a mention / urgent
// post, for the end of an agent's run and for an agent leaving or failing, the
// ownership of a pending approval, and the view of a run that the "done"
// notification is built from (the agent's open tool call and its last line).
func (b *Broker) fleetSideEffects(ev peers.FleetEvent) {
	switch ev.Kind {
	case peers.EventRoomPost:
		if p, ok := ev.Data.(RoomPostData); ok {
			if p.From != peers.Human && p.From != peers.SystemFrom {
				b.fleetNoteText(p.From, p.Text)
			}
			b.notifyRoomPost(p, ev.Cursor)
		}
	case peers.EventAgentText:
		if d, ok := ev.Data.(AgentTextData); ok {
			b.agentTextPushed(ev.Agent, d)
		}
	case peers.EventAgentStatus:
		if d, ok := ev.Data.(AgentStatusData); ok {
			b.agentStatusPushed(ev.Agent, d)
		}
	case EventAgentApproval:
		if d, ok := ev.Data.(AgentApprovalData); ok {
			b.agentApprovalPushed(d)
		}
	}
}

func (b *Broker) noteFleetHome(ev peers.FleetEvent) {
	if ev.Kind != peers.EventAgentSpawn {
		return
	}
	d, ok := ev.Data.(AgentSpawnData)
	if !ok || !d.Home || d.Name == "" {
		return
	}
	b.fleetMu.Lock()
	b.fleetHome = d.Name
	b.fleetMu.Unlock()
}

// notificationMaxRunes bounds the banner text of a notification.
const notificationMaxRunes = 160

// notifyRoomPost is the push path of the Room: only a post that @mentions the
// human or is flagged urgent becomes a notification, named after its speaker;
// the human's own posts and every plain agent post stay in the stream.
func (b *Broker) notifyRoomPost(p RoomPostData, cursor int64) {
	if p.From == peers.Human || p.From == peers.SystemFrom {
		return
	}
	kind := ""
	for _, m := range p.Mentions {
		if m == peers.Human {
			kind = NotifyMention
			break
		}
	}
	if kind == "" && p.Urgent {
		kind = NotifyUrgent
	}
	if kind == "" {
		return
	}
	b.pushNotification(NotificationData{Kind: kind, Agent: p.From, Text: oneLine(p.Text, notificationMaxRunes), Cursor: cursor})
}

func (b *Broker) agentApprovalPushed(d AgentApprovalData) {
	if d.ID == "" {
		return
	}
	if d.Resolved {
		b.fleetPendingRemove(d.ID)
		return
	}
	b.fleetPendingAdd(d.ID, d.Agent)
	b.pushNotification(NotificationData{Kind: NotifyApproval, Agent: d.Agent, ID: d.ID, Text: oneLine(d.ToolName+" "+d.Input, notificationMaxRunes)})
}

// agentTextPushed watches an agent's transcript for the push path: a text
// item is the line its "done" notification carries, a tool call is the open
// work whose end (an agent_status without it) announces the run is over. A
// tool result does not close it - the run ends with the status, not with the
// tool.
func (b *Broker) agentTextPushed(agent string, d AgentTextData) {
	switch d.Kind {
	case peers.TextKindText:
		b.fleetNoteText(agent, d.Text)
	case peers.TextKindToolCall:
		if d.Tool != "" {
			b.fleetSetInflight(agent, d.Tool)
		}
	}
}

// agentStatusPushed is the push path of an agent's status. A working agent's
// status carries the tool it has open; the status that ends the run (idle,
// no tool) while one was open is one "done" notification carrying the
// agent's last line - once per run: a status while still working never closes
// the open work, even when the tool already returned. An agent that left the
// roster or failed is one "left" notification carrying the reason; both
// forget the agent.
func (b *Broker) agentStatusPushed(agent string, d AgentStatusData) {
	if agent == "" {
		return
	}
	if d.Status == peers.StatusClosed || d.Status == peers.StatusFailed {
		text := oneLine(d.Reason, notificationMaxRunes)
		if text == "" {
			text = "left the Room"
			if d.Status == peers.StatusFailed {
				text = "failed"
			}
		}
		b.pushNotification(NotificationData{Kind: NotifyLeft, Agent: agent, Text: text})
		b.fleetForget(agent)
		return
	}
	b.fleetMu.Lock()
	if d.Status == peers.StatusWorking && d.Inflight != "" {
		if b.fleetInflight == nil {
			b.fleetInflight = map[string]string{}
		}
		b.fleetInflight[agent] = d.Inflight
	}
	open, text := b.fleetInflight[agent], b.fleetLastText[agent]
	if d.Status != peers.StatusWorking {
		delete(b.fleetInflight, agent)
	}
	b.fleetMu.Unlock()
	if d.Status != peers.StatusIdle || open == "" {
		return
	}
	if text == "" {
		text = "finished its run"
	}
	b.pushNotification(NotificationData{Kind: NotifyDone, Agent: agent, Text: text})
}

// fleetSetInflight records an agent's open tool call (its agent_text
// tool_call); fleetNoteText its last line for the "done" notification.
func (b *Broker) fleetSetInflight(agent, tool string) {
	b.fleetMu.Lock()
	if b.fleetInflight == nil {
		b.fleetInflight = map[string]string{}
	}
	b.fleetInflight[agent] = tool
	b.fleetMu.Unlock()
}

func (b *Broker) fleetNoteText(agent, text string) {
	if agent == "" || strings.TrimSpace(text) == "" {
		return
	}
	b.fleetMu.Lock()
	if b.fleetLastText == nil {
		b.fleetLastText = map[string]string{}
	}
	b.fleetLastText[agent] = oneLine(text, notificationMaxRunes)
	b.fleetMu.Unlock()
}

// fleetForget drops the push path's view of an agent that left the roster.
func (b *Broker) fleetForget(agent string) {
	b.fleetMu.Lock()
	delete(b.fleetInflight, agent)
	delete(b.fleetLastText, agent)
	b.fleetMu.Unlock()
}

// pushNotification sends one notification frame. It is never recorded for the
// projection replay: a (re)connecting phone is not re-notified about old
// events (the stream still carries them).
func (b *Broker) pushNotification(n NotificationData) {
	b.pushUnrecorded(EventNotification, n.Agent, n)
}

func (b *Broker) pushUnrecorded(kind, stream string, data interface{}) {
	raw, err := json.Marshal(data)
	if err != nil {
		debug.Log("tunnel", "broker: marshal %s: %v", kind, err)
		return
	}
	b.enqueueWithBytes(kind, stream, raw, false, false)
}

// pushFleetFrameUnrecorded sends a replayed fleet event (roster on connect,
// fleet_resume page, panel page): the live event was recorded when it
// happened, the replay itself is not part of the projection.
func (b *Broker) pushFleetFrameUnrecorded(ev peers.FleetEvent) {
	data := fleetFrameData(ev)
	if len(data) == 0 {
		return
	}
	b.enqueueWithBytes(ev.Kind, fleetStreamID(ev), data, false, false)
}

// oneLine collapses whitespace and bounds the text to max runes.
func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max]) + "…"
}

// ---------------------------------------------------------------------------
// Inbound: the fleet actions of a paired phone

// dispatchInbound routes one client message: the fleet actions are answered
// by the broker itself through its FleetSource (handleFleetAction); every
// other command goes to the host's handler.
func (b *Broker) dispatchInbound(msg GatewayMessage) {
	if b.handleFleetAction(msg) {
		return
	}
	b.callbackMu.RLock()
	fn := b.onCommand
	b.callbackMu.RUnlock()
	if fn != nil {
		fn(msg)
	}
}

func isFleetCommand(cmdType string) bool {
	switch cmdType {
	case CmdRoomPost, CmdFleetFocus, CmdPrompt, CmdApprove, CmdReject, CmdSessionSearch, CmdAgentSpawn, CmdAgentClose, CmdFleetResume, CmdRoomMode:
		return true
	}
	return false
}

// handleFleetAction dispatches the fleet actions of a client and reports
// whether the message was one; every outcome answers the client on the spot
// (fleet_ack, session_search_result or error). The first fleet action is the
// client's opt-in to the Room.
// FleetWanted reports whether a client opted into the Room (sent a fleet
// action); until then no fleet frame leaves the broker.
func (b *Broker) FleetWanted() bool { return b.fleetWanted.Load() }

func (b *Broker) handleFleetAction(msg GatewayMessage) bool {
	if !isFleetCommand(msg.Type) {
		return false
	}
	// Opt-in before the action runs: a replay the action builds must never
	// race a live frame that the gate drops meanwhile.
	b.fleetWanted.Store(true)
	if msg.Type == CmdSessionSearch {
		b.fleetSessionSearch(msg.Data)
		return true
	}
	src := b.fleetSource()
	if src == nil {
		b.fleetError(ErrCodeFleetUnavailable, "this share has no Room (no fleet on the host)", "")
		return true
	}
	switch msg.Type {
	case CmdRoomPost:
		b.fleetRoomPost(src, msg.Data)
	case CmdFleetFocus:
		b.fleetFocus(src, msg.Data)
	case CmdPrompt:
		b.fleetPrompt(src, msg.Data)
	case CmdApprove, CmdReject:
		b.fleetApprove(src, msg.Type, msg.Data)
	case CmdAgentSpawn:
		b.fleetSpawn(src, msg.Data)
	case CmdAgentClose:
		b.fleetClose(src, msg.Data)
	case CmdFleetResume:
		b.fleetResume(src, msg.Data)
	case CmdRoomMode:
		b.fleetRoomMode(src, msg.Data)
	}
	return true
}

// fleetRoomMode applies the room_mode action: on turns Room mode on (the
// host comes up beside home; on when already on is a no-op) or off (the
// Room closes and its persisted state goes - only when it is on: a spawn
// fleet is never closed from here), name renames the Room. The host takes a
// moment to build, so the work runs off the socket's read loop; the
// room_meta event that follows reaches every client.
func (b *Broker) fleetRoomMode(src FleetSource, raw json.RawMessage) {
	var act RoomModeActionData
	if err := json.Unmarshal(raw, &act); err != nil {
		b.fleetInvalid(CmdRoomMode, "invalid room_mode action", "")
		return
	}
	if act.On == nil && strings.TrimSpace(act.Name) == "" {
		b.fleetInvalid(CmdRoomMode, "room_mode needs on or name", "")
		return
	}
	ctrl, ok := src.(FleetRoomController)
	if !ok {
		b.fleetError(ErrCodeFeatureUnavailable, "this host cannot switch Room mode from the share", "")
		return
	}
	safego.Go("tunnel.broker.roomMode", func() {
		ack := FleetAckData{Action: CmdRoomMode}
		if act.On != nil {
			if *act.On {
				if !ctrl.RoomOn() {
					if _, err := ctrl.StartRoom(); err != nil {
						b.fleetInvalid(CmdRoomMode, err.Error(), "")
						return
					}
				}
				ack.Note = "room mode on"
			} else if ctrl.RoomOn() {
				if err := ctrl.CloseRoom(); err != nil {
					b.fleetInvalid(CmdRoomMode, err.Error(), "")
					return
				}
				ack.Note = "room closed"
			} else {
				ack.Note = "room mode is off"
			}
		}
		if name := strings.TrimSpace(act.Name); name != "" {
			if err := ctrl.SetRoomName(name); err != nil {
				b.fleetInvalid(CmdRoomMode, err.Error(), "")
				return
			}
			ack.Note = strings.TrimSpace(ack.Note + " named " + name)
		}
		b.fleetAck(ack)
	})
}

func (b *Broker) fleetError(code, message, agent string) {
	b.pushUnrecorded(EventError, "", ErrorData{Message: message, Code: code, Agent: agent})
}

func (b *Broker) fleetInvalid(action, message, agent string) {
	b.fleetError(ErrCodeInvalidAction, action+": "+message, agent)
}

func (b *Broker) fleetUnknownAgent(agent string) {
	b.fleetError(ErrCodeUnknownAgent, fmt.Sprintf("unknown agent %q", agent), agent)
}

func (b *Broker) fleetAck(ack FleetAckData) {
	b.pushUnrecorded(EventFleetAck, ack.Agent, ack)
}

// maxRoomPostRunes bounds a phone's Room post (the log is persisted).
const maxRoomPostRunes = 8192

// fleetRoomPost posts to the Room as the human; with an agent the text is
// delivered as an @mention of it (the Room's own routing wakes the agent and
// the post stays in the log for everyone), as the WebUI does.
func (b *Broker) fleetRoomPost(src FleetSource, raw json.RawMessage) {
	var act RoomPostActionData
	if err := json.Unmarshal(raw, &act); err != nil {
		b.fleetInvalid(CmdRoomPost, "invalid room_post action", "")
		return
	}
	text := strings.TrimSpace(act.Text)
	if text == "" {
		b.fleetInvalid(CmdRoomPost, "message must contain text", "")
		return
	}
	if utf8.RuneCountInString(text) > maxRoomPostRunes {
		b.fleetInvalid(CmdRoomPost, fmt.Sprintf("message too long (max %d characters)", maxRoomPostRunes), "")
		return
	}
	// A slash command is for the host, never a prompt for the Room host LLM
	// (the TUI composer does the same). Without a runner the text is posted
	// as before, so a host without the fleet command set keeps working.
	if strings.HasPrefix(text, "/") && strings.TrimSpace(act.Agent) == "" {
		b.fleetMu.RLock()
		command := b.fleetCommand
		b.fleetMu.RUnlock()
		if command != nil {
			if err := command(text); err != nil {
				b.fleetInvalid(CmdRoomPost, err.Error(), "")
				return
			}
			b.fleetAck(FleetAckData{Action: CmdRoomPost, Cursor: src.Cursor().Room})
			return
		}
	}
	agent := strings.TrimSpace(act.Agent)
	if agent != "" {
		// A client may name the agent by its seat id (the id it shows); the
		// Room routes by roster name (peers.Fleet.ResolveSeat).
		agent = peers.ResolveSeatFrom(src, agent)
		if _, ok := src.Agent(agent); !ok {
			b.fleetUnknownAgent(agent)
			return
		}
		if !peers.AddressedThrough(src, peers.Message{Text: text}, agent) {
			// The mention names the seat by its id (what humans and models read).
			text = "@" + peers.SeatIDFrom(src, agent) + " " + text
		}
	}
	m, err := src.HumanSay(text)
	if err != nil {
		b.fleetInvalid(CmdRoomPost, err.Error(), agent)
		return
	}
	// The room_post event itself reaches the sender like every other
	// subscriber; the ack names the cursor its message got.
	b.fleetAck(FleetAckData{Action: CmdRoomPost, Agent: agent, Cursor: m.ID})
}

// fleetFocus switches the panel the phone shows: "" (or "room") is the Room
// view; an agent gets that agent's newest transcript page right after the
// focus event, then its live agent_text. The focus itself is recorded in the
// fleet (SetFocus emits fleet_focus to every client).
func (b *Broker) fleetFocus(src FleetSource, raw json.RawMessage) {
	var act FleetFocusActionData
	if err := json.Unmarshal(raw, &act); err != nil {
		b.fleetInvalid(CmdFleetFocus, "invalid fleet_focus action", "")
		return
	}
	agent := strings.TrimSpace(act.Agent)
	if agent == "room" {
		agent = ""
	}
	if agent != "" {
		if _, ok := src.Agent(agent); !ok {
			b.fleetUnknownAgent(agent)
			return
		}
	}
	if err := src.SetFocus(agent); err != nil {
		b.fleetInvalid(CmdFleetFocus, err.Error(), agent)
		return
	}
	b.fleetAck(FleetAckData{Action: CmdFleetFocus, Agent: agent})
	if agent != "" {
		b.fleetPanelPage(src, agent)
	}
}

// fleetPanelPage sends the newest transcript page of the agent a panel opened
// on (peers.DefaultReplayText ring items); the Room stream is not part of it.
func (b *Broker) fleetPanelPage(src FleetSource, agent string) {
	cursor := peers.FleetCursor{Room: math.MaxInt64, Text: map[string]uint64{agent: 0}}
	for _, ev := range src.Replay(cursor, 1, 0) {
		if ev.Kind != peers.EventAgentText || ev.Agent != agent {
			continue
		}
		b.pushFleetFrameUnrecorded(ev)
	}
}

// fleetPrompt is the Reply box of an agent's panel: the text goes to that
// agent verbatim (Direct - the same wake path as /agent <name>, not through
// the Room); the phone's optimistic message id is acknowledged like a chat
// message.
func (b *Broker) fleetPrompt(src FleetSource, raw json.RawMessage) {
	var act PromptActionData
	if err := json.Unmarshal(raw, &act); err != nil {
		b.fleetInvalid(CmdPrompt, "invalid prompt action", "")
		return
	}
	agent, text := strings.TrimSpace(act.Agent), strings.TrimSpace(act.Text)
	if agent == "" || text == "" {
		b.fleetInvalid(CmdPrompt, "prompt needs an agent and text", agent)
		return
	}
	if _, ok := src.Agent(agent); !ok {
		b.fleetUnknownAgent(agent)
		return
	}
	director, ok := src.(FleetPrompter)
	if !ok {
		b.fleetError(ErrCodeFeatureUnavailable, "this host cannot prompt an agent from the share", agent)
		return
	}
	if err := director.Direct(agent, text); err != nil {
		b.fleetInvalid(CmdPrompt, err.Error(), agent)
		return
	}
	b.fleetAck(FleetAckData{Action: CmdPrompt, Agent: agent})
	if id := NormalizeClientMessageID(act.MessageID); id != "" {
		b.PushServerAck(id)
	}
}

// fleetApprove applies the phone's decision to ONE agent's pending card. An
// id the broker saw on another agent's card is refused before anything is
// called; without the host's resolver only the home agent is reachable, through
// the legacy approval_response path of the host.
func (b *Broker) fleetApprove(src FleetSource, cmdType string, raw json.RawMessage) {
	var act ApprovalActionData
	if err := json.Unmarshal(raw, &act); err != nil {
		b.fleetInvalid(cmdType, "invalid "+cmdType+" action", "")
		return
	}
	agent, id := strings.TrimSpace(act.Agent), strings.TrimSpace(act.ID)
	if agent == "" || id == "" {
		b.fleetInvalid(cmdType, cmdType+" needs an agent and an approval id", agent)
		return
	}
	if _, ok := src.Agent(agent); !ok {
		b.fleetUnknownAgent(agent)
		return
	}
	if owner, pending := b.fleetPendingOwner(id); pending && owner != agent {
		b.fleetError(ErrCodeNotPending, fmt.Sprintf("approval %q belongs to %s", id, owner), agent)
		return
	}
	decision := DecisionAllow
	if cmdType == CmdReject {
		decision = DecisionDeny
	}
	resolver := b.fleetApprovalResolver()
	if resolver == nil {
		if agent != b.fleetHomeName() {
			b.fleetError(ErrCodeFeatureUnavailable, "approvals of "+agent+" are not reachable from this share", agent)
			return
		}
		raw, _ := json.Marshal(ApprovalResponseData{ID: id, Decision: decision})
		b.dispatchInbound(GatewayMessage{Type: CmdApprovalResponse, Data: raw})
		b.fleetAck(FleetAckData{Action: cmdType, Agent: agent, ID: id})
		return
	}
	if !resolver.ResolveApproval(agent, id, decision) {
		b.fleetError(ErrCodeNotPending, fmt.Sprintf("%s has no pending approval %q", agent, id), agent)
		return
	}
	b.fleetPendingRemove(id)
	b.fleetAck(FleetAckData{Action: cmdType, Agent: agent, ID: id})
}

// agentRoleRE is the role an agent is spawned with (the agent_spawn tool's);
// it doubles as the default name.
var agentRoleRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// maxPhoneSpawnRoster caps the roster a phone builds up with agent_spawn
// (SpawnBuilt itself has no limit): with this many agents in it the action is
// refused until one is closed.
const maxPhoneSpawnRoster = 8

// fleetRosterSize counts the roster through the source's replay (an
// agent_spawn per agent; the page bounds keep the content at one item each).
func fleetRosterSize(src FleetSource) int {
	n := 0
	for _, ev := range src.Replay(peers.FleetCursor{Room: math.MaxInt64, Text: map[string]uint64{}}, 1, 1) {
		if ev.Kind == peers.EventAgentSpawn {
			n++
		}
	}
	return n
}

// fleetSpawn validates the spawn sheet and builds the agent off the relay
// read goroutine (a runtime takes seconds); the ack or the error follows when
// it is done, the agent_spawn / agent_status events through the host's sink.
func (b *Broker) fleetSpawn(src FleetSource, raw json.RawMessage) {
	var act AgentSpawnActionData
	if err := json.Unmarshal(raw, &act); err != nil {
		b.fleetInvalid(CmdAgentSpawn, "invalid agent_spawn action", "")
		return
	}
	role, charter := strings.TrimSpace(act.Role), strings.TrimSpace(act.Charter)
	if role == "" || charter == "" {
		b.fleetInvalid(CmdAgentSpawn, "agent_spawn needs role and charter", "")
		return
	}
	if !agentRoleRE.MatchString(role) {
		b.fleetInvalid(CmdAgentSpawn, fmt.Sprintf("invalid role %q (lowercase letters, digits and '-', starting with a letter or digit, up to 32 characters)", role), "")
		return
	}
	name := strings.TrimSpace(act.Name)
	if name == "" {
		name = role
	}
	spec := peers.AgentSpec{Name: name, Role: role, Workspace: strings.TrimSpace(act.Workspace), Model: strings.TrimSpace(act.Model),
		SessionID: strings.TrimSpace(act.SessionID), Charter: charter, SpawnedBy: peers.Human}
	if err := spec.Validate(); err != nil {
		b.fleetInvalid(CmdAgentSpawn, err.Error(), name)
		return
	}
	if _, exists := src.Agent(name); exists {
		b.fleetInvalid(CmdAgentSpawn, fmt.Sprintf("agent %s already exists", name), name)
		return
	}
	if n := fleetRosterSize(src); n >= maxPhoneSpawnRoster {
		b.fleetInvalid(CmdAgentSpawn, fmt.Sprintf("the roster is full (%d agents; the phone spawns up to %d) - close an agent first", n, maxPhoneSpawnRoster), "")
		return
	}
	spawner, ok := src.(FleetSpawner)
	if !ok {
		b.fleetError(ErrCodeFeatureUnavailable, "this host cannot spawn agents from the share", name)
		return
	}
	safego.Go("tunnel.broker.agentSpawn", func() {
		a, err := spawner.SpawnBuilt(spec, spec.Model)
		if err != nil {
			// Verbatim: invalid name, duplicate, unknown session, build failure.
			b.fleetError(ErrCodeSpawnFailed, err.Error(), name)
			return
		}
		// The Room host exists once two or more agents do (the TUI's afterSpawn,
		// the WebUI's spawn): without it bare posts from the phone fall back to
		// home and the Room shows no host.
		if _, err := spawner.EnsureHost(); err != nil {
			debug.Log("tunnel", "room host after spawning %q: %v", a.Name, err)
		}
		b.fleetAck(FleetAckData{Action: CmdAgentSpawn, Agent: a.Name, Workspace: a.Workspace})
	})
}

// fleetClose removes an agent as the human: an idle agent closes at once. A
// working one is held back unless force is set - Fleet.Close only asks the
// Room for callers that are neither the spawner nor the human, so from the
// phone this check is the pending path; its note asks for force, which
// cancels the run.
func (b *Broker) fleetClose(src FleetSource, raw json.RawMessage) {
	var act AgentCloseActionData
	if err := json.Unmarshal(raw, &act); err != nil {
		b.fleetInvalid(CmdAgentClose, "invalid agent_close action", "")
		return
	}
	agent := strings.TrimSpace(act.Agent)
	if agent == "" {
		b.fleetInvalid(CmdAgentClose, "agent_close needs an agent", "")
		return
	}
	a, ok := src.Agent(agent)
	if !ok {
		b.fleetUnknownAgent(agent)
		return
	}
	if a.Busy() && !act.Force {
		b.fleetAck(FleetAckData{Action: CmdAgentClose, Agent: agent, Pending: true,
			Note: "working - resend with force:true to cancel its run"})
		return
	}
	closer, ok := src.(FleetCloser)
	if !ok {
		b.fleetError(ErrCodeFeatureUnavailable, "this host cannot close agents from the share", agent)
		return
	}
	safego.Go("tunnel.broker.agentClose", func() {
		pending, err := closer.Close(agent, peers.Human, act.Force)
		if err != nil {
			b.fleetInvalid(CmdAgentClose, err.Error(), agent)
			return
		}
		ack := FleetAckData{Action: CmdAgentClose, Agent: agent}
		if pending {
			ack.Pending = true
			ack.Note = "asked in the Room"
		}
		b.fleetAck(ack)
	})
}

// fleetResume replays the Room stream and the per-agent text after the
// client's cursor ("" = the newest page): roster, Room messages, ring items,
// board digest, focus, then fleet_replay_done with the cursor to resume from.
// It is the only replay - nothing of the Room is sent on connect - so a
// (re)connecting app sees exactly one marker per resume.
func (b *Broker) fleetResume(src FleetSource, raw json.RawMessage) {
	var act FleetResumeActionData
	if err := json.Unmarshal(raw, &act); err != nil {
		b.fleetInvalid(CmdFleetResume, "invalid fleet_resume action", "")
		return
	}
	cursor, err := peers.ParseFleetCursor(strings.TrimSpace(act.Cursor))
	if err != nil {
		debug.Log("tunnel", "broker: fleet cursor %q: %v (replaying from the start)", act.Cursor, err)
		cursor = peers.FleetCursor{Text: map[string]uint64{}}
	}
	b.replayFleet(src, cursor)
}

// replayFleet sends src.Replay(cursor) and the fleet_replay_done marker. The
// replayed frames are not recorded: the live events were.
func (b *Broker) replayFleet(src FleetSource, cursor peers.FleetCursor) {
	// Read before the page is built: everything up to this cursor is then
	// either in the page or was seen live, so a client resuming from it never
	// loses an event (it may see a duplicate, which it dedupes).
	done := src.Cursor().String()
	for _, ev := range src.Replay(cursor, 0, 0) {
		b.noteFleetHome(ev)
		b.pushFleetFrameUnrecorded(ev)
	}
	b.pushUnrecorded(EventFleetReplayDone, "", FleetReplayDoneData{Cursor: done})
}

// ---------------------------------------------------------------------------
// session_search: the spawn sheet's session picker

// Bounds of a session_search page (the session_search tool's).
const (
	defaultSessionSearchLimit = 20
	maxSessionSearchLimit     = 100
	sessionSnippetRunes       = 160
	sessionSnippetMessages    = 50
)

// fleetSessionSearch answers the picker's keyword search over the persisted
// sessions of every workspace off the relay read goroutine (it reads every
// transcript); the result frame follows when it is done and echoes the
// action's request id - each search is its own goroutine, so a type-ahead
// client matches results by that id, not by order.
func (b *Broker) fleetSessionSearch(raw json.RawMessage) {
	var act SessionSearchActionData
	if err := json.Unmarshal(raw, &act); err != nil {
		b.fleetInvalid(CmdSessionSearch, "invalid session_search action", "")
		return
	}
	lister := b.fleetSessionLister()
	if lister == nil {
		b.fleetError(ErrCodeFeatureUnavailable, "this share cannot search sessions", "")
		return
	}
	requestID := strings.TrimSpace(act.RequestID)
	safego.Go("tunnel.broker.sessionSearch", func() {
		res, err := searchFleetSessions(lister, act.Query, act.Workspace, act.Limit)
		if err != nil {
			b.fleetInvalid(CmdSessionSearch, err.Error(), "")
			return
		}
		res.RequestID = requestID
		b.pushUnrecorded(EventSessionSearchResult, "", res)
	})
}

// searchFleetSessions is the session_search tool's ranking for the phone:
// keywords ANDed on titles, then transcript hits, then (no query) recency;
// inside a tier the most recently updated session first; child runs hidden.
func searchFleetSessions(lister SessionLister, query, workspace string, limit int) (SessionSearchResultData, error) {
	all, err := lister.List()
	if err != nil {
		return SessionSearchResultData{}, err
	}
	if limit <= 0 {
		limit = defaultSessionSearchLimit
	}
	if limit > maxSessionSearchLimit {
		limit = maxSessionSearchLimit
	}
	query = strings.TrimSpace(query)
	ws := strings.ToLower(strings.TrimSpace(workspace))

	type ranked struct {
		s    *session.Session
		tier int
	}
	cands := make([]ranked, 0, len(all))
	for _, s := range all {
		if isChildRunSession(s) {
			continue
		}
		if ws != "" && !strings.Contains(strings.ToLower(s.Workspace), ws) {
			continue
		}
		cands = append(cands, ranked{s: s, tier: 2})
	}
	if query != "" {
		keywords := strings.Fields(strings.ToLower(query))
		transcript := map[string]bool{}
		hits, err := lister.SearchSessions(query, 0)
		if err != nil {
			return SessionSearchResultData{}, err
		}
		for _, h := range hits {
			transcript[h.SessionID] = true
		}
		kept := cands[:0]
		for _, c := range cands {
			switch {
			case titleHasAll(c.s.Title, keywords):
				c.tier = 0
			case transcript[c.s.ID]:
				c.tier = 1
			default:
				continue
			}
			kept = append(kept, c)
		}
		cands = kept
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].tier != cands[j].tier {
			return cands[i].tier < cands[j].tier
		}
		return cands[i].s.UpdatedAt.After(cands[j].s.UpdatedAt)
	})
	rows := make([]SessionRow, 0, min(len(cands), limit))
	for _, c := range cands {
		if len(rows) >= limit {
			break
		}
		rows = append(rows, SessionRow{SessionID: c.s.ID, Title: c.s.Title, Workspace: c.s.Workspace,
			Updated: c.s.UpdatedAt, Snippet: firstUserSnippet(lister, c.s.ID)})
	}
	return SessionSearchResultData{Query: query, Sessions: rows, Count: len(rows)}, nil
}

func titleHasAll(title string, keywords []string) bool {
	title = strings.ToLower(title)
	for _, k := range keywords {
		if !strings.Contains(title, k) {
			return false
		}
	}
	return true
}

// isChildRunSession hides branches, sub-agent and teammate runs (the
// session_search tool's rule).
func isChildRunSession(s *session.Session) bool {
	if s == nil {
		return true
	}
	if strings.TrimSpace(s.ParentSessionID) != "" {
		return true
	}
	return strings.Contains(s.ID, "-tm-") || strings.HasPrefix(s.ID, "sa-")
}

// firstUserSnippet is the first user prompt among the session's recent
// messages as one line, or "".
func firstUserSnippet(lister SessionLister, id string) string {
	for _, m := range lister.RecentMessages(id, sessionSnippetMessages) {
		if m.Role != "user" {
			continue
		}
		return oneLine(m.Content, sessionSnippetRunes)
	}
	return ""
}
