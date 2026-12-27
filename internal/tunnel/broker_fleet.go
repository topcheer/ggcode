package tunnel

// The Room and its agents on the phone (peer-agents tasks.md #19, US8): the
// fleet seam of the share broker, the fleet actions a paired phone sends, the
// connect-time and cursor replay, and the filtered push path. The frames are
// the fleet's own events (EventRoomPost ... EventFleetFocus, #11) plus
// agent_approval, fleet_replay_done, notification, session_search_result and
// fleet_ack; the contract for the app team is docs/guide/mobile.md, "Room and
// agents". The host injects its *peers.Fleet with SetFleetSource and feeds
// every peers.FleetEvent to PushFleetFrame; nothing here imports cmd/ggcode.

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
}

// FleetCloser removes an agent - the close action. *peers.Fleet.
type FleetCloser interface {
	Close(name, by string, force bool) (bool, error)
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
// (through PushFleetFrame) are streamed, a (re)connecting phone gets its
// roster and the fleet actions are answered through it. nil removes it (no
// fleet frames, every fleet action answers fleet_unavailable).
func (b *Broker) SetFleetSource(src FleetSource) {
	b.fleetMu.Lock()
	b.fleetSrc = src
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
// drives the push path: a Room post that mentions the human or is urgent and
// an approval card produce a notification frame, a plain agent post does not.
// PushFleetEvent is the cursor-less form for a bare payload.
func (b *Broker) PushFleetFrame(ev peers.FleetEvent) {
	if ev.Kind == "" || ev.Data == nil {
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
	out := make([]byte, 0, len(head)+len(payload))
	out = append(out, '{')
	out = append(out, head...)
	out = append(out, payload[1:]...)
	return out
}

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
// post and for an approval card, the ownership of a pending approval.
func (b *Broker) fleetSideEffects(ev peers.FleetEvent) {
	b.noteFleetHome(ev)
	switch ev.Kind {
	case peers.EventRoomPost:
		if p, ok := ev.Data.(RoomPostData); ok {
			b.notifyRoomPost(p, ev.Cursor)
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
	case CmdRoomPost, CmdFleetFocus, CmdPrompt, CmdApprove, CmdReject, CmdSessionSearch, CmdAgentSpawn, CmdAgentClose, CmdFleetResume:
		return true
	}
	return false
}

// handleFleetAction dispatches the fleet actions of a client and reports
// whether the message was one; every outcome answers the client on the spot
// (fleet_ack, session_search_result or error).
func (b *Broker) handleFleetAction(msg GatewayMessage) bool {
	if !isFleetCommand(msg.Type) {
		return false
	}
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
	}
	return true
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
	agent := strings.TrimSpace(act.Agent)
	if agent != "" {
		if _, ok := src.Agent(agent); !ok {
			b.fleetUnknownAgent(agent)
			return
		}
		if !peers.Addressed(peers.Message{Text: text}, agent) {
			text = "@" + agent + " " + text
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
		b.fleetAck(FleetAckData{Action: CmdAgentSpawn, Agent: a.Name, Workspace: a.Workspace})
	})
}

// fleetClose removes an agent as the human: a working agent closes only with
// force; otherwise the Room is asked and the action is pending.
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
	if _, ok := src.Agent(agent); !ok {
		b.fleetUnknownAgent(agent)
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
	b.replayFleet(src, cursor, true)
}

// fleetOnConnect is the (re)connect half: the roster (agent_spawn /
// agent_status for every agent), the board digest and the focus, then
// fleet_replay_done with the host's cursor - the phone sends fleet_resume
// with its own cursor for the Room stream and the per-agent text it lacks.
func (b *Broker) fleetOnConnect() {
	src := b.fleetSource()
	if src == nil {
		return
	}
	b.replayFleet(src, peers.FleetCursor{Text: map[string]uint64{}}, false)
}

// replayFleet sends src.Replay(cursor) and the fleet_replay_done marker; a
// roster-only pass (content false) skips the Room messages and ring items.
// The replayed frames are not recorded: the live events were.
func (b *Broker) replayFleet(src FleetSource, cursor peers.FleetCursor, content bool) {
	// Read before the page is built: everything up to this cursor is then
	// either in the page or was seen live, so a client resuming from it never
	// loses an event (it may see a duplicate, which it dedupes).
	done := src.Cursor().String()
	maxRoom, maxText := 1, 1
	if content {
		maxRoom, maxText = 0, 0
	}
	for _, ev := range src.Replay(cursor, maxRoom, maxText) {
		if !content && (ev.Kind == peers.EventRoomPost || ev.Kind == peers.EventAgentText) {
			continue
		}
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
// transcript); the result frame follows when it is done.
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
	safego.Go("tunnel.broker.sessionSearch", func() {
		res, err := searchFleetSessions(lister, act.Query, act.Workspace, act.Limit)
		if err != nil {
			b.fleetInvalid(CmdSessionSearch, err.Error(), "")
			return
		}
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
