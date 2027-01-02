package peers

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/topcheer/ggcode/internal/provider"
)

// Fleet client events (peer-agents tasks.md #11): the typed events a Fleet
// publishes for its clients - the WebUI websocket and the mobile share
// (tunnel broker). The wire names and payload structs are defined here and
// aliased by internal/tunnel (EventRoomPost ... EventFleetFocus); peers cannot
// import tunnel (tunnel -> tool -> peers), so the direction is the other way.
//
// One sink per fleet: SetEventSink. It is fanned out by the host when several
// clients exist (cmd/ggcode feeds the WebUI server and the share broker).
// Every event is delivered outside the Fleet lock, from the goroutine that
// made the change. Delivery is at-least-once across a (re)connect: a client
// dedupes by (kind, agent, cursor).

const (
	EventRoomPost    = "room_post"    // a message was appended to the Room log
	EventAgentSpawn  = "agent_spawn"  // an agent joined the roster (spawn or restore)
	EventAgentStatus = "agent_status" // status / unread / approvals / model of an agent changed, or it left (StatusClosed)
	EventAgentText   = "agent_text"   // one transcript item of an agent (its ring)
	EventBoardUpdate = "board_update" // the plan / task board digest
	EventFleetFocus  = "fleet_focus"  // which agent panel the human looks at ("" = the Room)
	EventRoomMeta    = "room_meta"    // the Room's name and mode (Room mode on/off, a reset)
)

// Kinds of an agent_text item.
const (
	TextKindText = "text"
	// TextKindPrompt is the text a turn was started with (a Room wake).
	TextKindPrompt     = "prompt"
	TextKindReasoning  = "reasoning"
	TextKindToolCall   = "tool_call"
	TextKindToolResult = "tool_result"
)

// StatusClosed is the status word of the agent_status event that announces an
// agent left the roster: the roster shrank, there is no separate event kind.
const StatusClosed = "closed"

// Replay page bounds: a (re)connecting client gets the newest maxRoom Room
// messages and the newest maxText ring items per agent (the stores hold more:
// the whole log, 400 ring entries).
const (
	DefaultReplayRoom = 200
	DefaultReplayText = 100
)

// Text bounds of an agent_text item: a tool result never carries a whole file
// to a phone, a tool call never its full argument blob.
const (
	fleetResultMaxRunes = 2000
	fleetArgsMaxRunes   = 500
)

// FleetEvent is one typed fleet event handed to the sink.
type FleetEvent struct {
	Kind   string
	Agent  string // the agent (or Room speaker) the event is about; "" for board_update
	Cursor int64  // Room message id (room_post) or ring sequence (agent_text); 0 otherwise
	At     time.Time
	Data   any // RoomPostData / AgentSpawnData / AgentStatusData / AgentTextData / BoardUpdateData / FleetFocusData
}

// RoomPostData is the payload of a room_post event (every appended message:
// posts, assignments, join / leave / notice rows).
type RoomPostData struct {
	From      string      `json:"from"`
	Kind      MessageKind `json:"kind"`
	Text      string      `json:"text"`
	Mentions  []string    `json:"mentions,omitempty"`
	InReplyTo int64       `json:"in_reply_to,omitempty"`
	Task      string      `json:"task,omitempty"`
	Urgent    bool        `json:"urgent,omitempty"`
	// Card rides along when the post is a card to the human (card.go); a
	// client that does not know it ignores the field.
	Card *RoomCard `json:"card,omitempty"`
	// Images counts the post's image attachments (one [image] marker each:
	// Message.Images): the files are local to the host, so clients get the
	// count to show, never the bytes.
	Images int `json:"images,omitempty"`
}

// AgentSpawnData is the payload of an agent_spawn event (identity and where
// the agent runs; the live state follows in an agent_status event). Name is
// the roster name (the key clients address the agent by); SeatID is the id
// humans and models read for it (peers.Fleet.SeatID, its LAN identity).
type AgentSpawnData struct {
	Name      string `json:"name"`
	SeatID    string `json:"seat_id,omitempty"`
	Role      string `json:"role"`
	Model     string `json:"model,omitempty"`
	Workspace string `json:"workspace"`
	SessionID string `json:"session_id,omitempty"`
	Charter   string `json:"charter,omitempty"`
	SpawnedBy string `json:"spawned_by,omitempty"`
	Home      bool   `json:"home,omitempty"`
	Status    string `json:"status"`
}

// AgentStatusData is the payload of an agent_status event. Inflight is the
// agent's current tool: the latest open tool call of its ring ("" when idle
// or when the last call already returned). SeatID is the id humans and models
// read for the agent (peers.Fleet.SeatID).
type AgentStatusData struct {
	Status    string `json:"status"`
	SeatID    string `json:"seat_id,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Inflight  string `json:"inflight,omitempty"`
	Unread    int    `json:"unread"`
	Approvals int    `json:"approvals"`
	Role      string `json:"role,omitempty"`
	Model     string `json:"model,omitempty"`
	Workspace string `json:"workspace,omitempty"`
}

// AgentTextData is the payload of an agent_text event: one transcript item.
type AgentTextData struct {
	Kind    string `json:"kind"` // text | reasoning | tool_call | tool_result
	Text    string `json:"text"`
	Tool    string `json:"tool,omitempty"`
	ToolID  string `json:"tool_id,omitempty"`
	IsError bool   `json:"is_error,omitempty"`
}

// BoardPlanDigest is one plan of a board_update: identity plus task counts by
// state (clients render the board from it without reading board/*.json).
type BoardPlanDigest struct {
	ID          string         `json:"id"`
	Subject     string         `json:"subject"`
	State       string         `json:"state"`
	Rev         int            `json:"rev"`
	Coordinator string         `json:"coordinator"`
	Acceptance  string         `json:"acceptance"`
	Tasks       map[string]int `json:"tasks"`
}

// BoardUpdateData is the payload of a board_update event.
type BoardUpdateData struct {
	Reason string            `json:"reason,omitempty"` // leave | change | replay
	Plans  []BoardPlanDigest `json:"plans"`
}

// FleetFocusData is the payload of a fleet_focus event.
type FleetFocusData struct {
	Agent string `json:"agent"` // "" = the Room view
}

// RoomMetaData is the payload of a room_meta event: what the Room is called
// ("" = the default, the LAN nick), whether Room mode is on (/room; the
// host runs beside home until /room close), the Room's generation (one more
// per reset - a client clears its Room when it differs from the one it saw)
// and Reset, set on the live event of the reset itself (/room close) with
// Floor, the id the old log stopped at: a client drops every message with an
// id up to Floor (and keeps a newer one that reached it first - the frames
// travel separate paths). Sent at the head of every replay, so a
// (re)connecting client learns the name.
type RoomMetaData struct {
	Name  string `json:"name,omitempty"`
	On    bool   `json:"on,omitempty"`
	Gen   int64  `json:"gen"`
	Reset bool   `json:"reset,omitempty"`
	Floor int64  `json:"floor,omitempty"`
}

// roomMetaEvent is the room_meta event of the Room's current name, mode and
// generation.
func (f *Fleet) roomMetaEvent(reset bool) FleetEvent {
	f.mu.Lock()
	name, on := f.roomName, f.roomOn
	f.mu.Unlock()
	data := RoomMetaData{Name: name, On: on, Gen: f.room.Generation()}
	if reset {
		data.Reset, data.Floor = true, f.room.IDFloor()
	}
	return FleetEvent{Kind: EventRoomMeta, Data: data}
}

// RoomMetaEvent is the room_meta event for the Room right now (reset=false):
// what the host sinks hand a client that asks for the Room's state.
func (f *Fleet) RoomMetaEvent() FleetEvent { return f.roomMetaEvent(false) }

// emitRoomMeta publishes the Room's name / mode (after a change on this
// host); reset marks the event of the reset itself.
func (f *Fleet) emitRoomMeta(reset bool) { f.emit(f.roomMetaEvent(reset)) }

// FleetCursor is what a (re)connecting client saw last: the newest Room
// message id and, per agent, the newest ring sequence. Zero values mean
// "nothing seen" (the whole page is replayed).
type FleetCursor struct {
	Room int64
	Text map[string]uint64
}

// ParseFleetCursor parses the compact wire form of a cursor,
// "room=12;alice=40;bob=3" (the value of the `cursor` query parameter of the
// WebUI socket). An empty string is the zero cursor.
func ParseFleetCursor(s string) (FleetCursor, error) {
	c := FleetCursor{Text: map[string]uint64{}}
	for _, item := range strings.Split(s, ";") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		key, raw, ok := strings.Cut(item, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			return c, fmt.Errorf("peers: bad fleet cursor item %q", item)
		}
		n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || n < 0 {
			return c, fmt.Errorf("peers: bad fleet cursor item %q", item)
		}
		if key == "room" {
			c.Room = n
			continue
		}
		c.Text[key] = uint64(n)
	}
	return c, nil
}

// String renders the compact wire form (agents in name order, deterministic).
func (c FleetCursor) String() string {
	var b strings.Builder
	if c.Room > 0 {
		fmt.Fprintf(&b, "room=%d", c.Room)
	}
	names := make([]string, 0, len(c.Text))
	for name, seq := range c.Text {
		if seq > 0 {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		if b.Len() > 0 {
			b.WriteByte(';')
		}
		fmt.Fprintf(&b, "%s=%d", name, c.Text[name])
	}
	return b.String()
}

// fleetSink is the per-fleet state behind SetEventSink. It lives outside the
// Fleet struct: events.go is the only file #11 adds to this package. The table
// is keyed by the fleet (one per process in practice) and never shrinks - a
// handful of small entries over a process lifetime.
type fleetSink struct {
	mu    sync.Mutex
	fn    func(FleetEvent)
	known map[string]agentWatch // the roster as last announced
}

// agentWatch is what the roster diff compares between two OnChange calls.
type agentWatch struct {
	status, reason, model, workspace, role string
	unread, approvals                      int
}

var fleetSinks sync.Map // *Fleet -> *fleetSink

// SetEventSink installs the sink that receives every fleet event (nil
// disables emission; a second call only replaces the function).
//
// The sink is driven by the fleet's own hooks - Room.OnPost (swapped under
// the room lock) and OnChange, which every roster / status / unread /
// approval change calls: the roster is diffed against the last announced one,
// so a new agent is an agent_spawn, a changed one an agent_status, a vanished
// one an agent_status with StatusClosed. Install it once, before the fleet
// starts changing: OnChange is a plain field (changed() reads it without a
// lock), so a host must not reassign OnChange afterwards, and a sink
// installed while a change runs would race with it.
func (f *Fleet) SetEventSink(fn func(FleetEvent)) {
	if st, ok := fleetSinks.Load(f); ok {
		st := st.(*fleetSink)
		st.mu.Lock()
		st.fn = fn
		st.mu.Unlock()
		return
	}
	st := &fleetSink{fn: fn, known: map[string]agentWatch{}}
	// Agents that exist already are "known": no spawn burst for the roster
	// the host registered before the sink; Replay covers them for clients.
	for _, s := range f.snapshot() {
		st.known[s.name] = watchOf(s)
	}
	prevChange := f.OnChange
	f.OnChange = func() {
		if prevChange != nil {
			prevChange()
		}
		fleetSinkOf(f).rosterChanged(f)
	}
	f.room.mu.Lock()
	prevPost := f.room.OnPost
	f.room.OnPost = func(m Message) {
		if prevPost != nil {
			prevPost(m)
		}
		fleetSinkOf(f).posted(f, m)
	}
	f.room.mu.Unlock()
	fleetSinks.Store(f, st)
}

func fleetSinkOf(f *Fleet) *fleetSink {
	if st, ok := fleetSinks.Load(f); ok {
		return st.(*fleetSink)
	}
	return nil
}

// emit hands ev to the sink (no-op without one), outside every lock.
func (f *Fleet) emit(ev FleetEvent) {
	st := fleetSinkOf(f)
	if st == nil {
		return
	}
	if ev.At.IsZero() {
		ev.At = time.Now()
	}
	st.mu.Lock()
	fn := st.fn
	st.mu.Unlock()
	if fn != nil {
		fn(ev)
	}
}

// posted emits room_post for every appended Room message (the cursor is the
// message id: Room.Since(id) is what a client asks for after seeing it).
func (st *fleetSink) posted(f *Fleet, m Message) {
	if st == nil {
		return
	}
	f.emit(FleetEvent{Kind: EventRoomPost, Agent: m.From, Cursor: m.ID, At: m.At, Data: roomPostData(m)})
}

// rosterChanged diffs the roster against the last announced one and emits the
// difference: closed agents first (an agent that left may have handed its
// tasks back - that is also the moment of the board_update, see
// BoardChanged), then the newcomers (agent_spawn + agent_status), then the
// changed ones (agent_status). The diff and the bookkeeping run under st.mu so
// concurrent changes (UI thread, restore goroutine, stream callbacks) never
// announce each other's agents twice.
func (st *fleetSink) rosterChanged(f *Fleet) {
	if st == nil {
		return
	}
	snaps := f.snapshot()
	var out []FleetEvent
	st.mu.Lock()
	seen := make(map[string]bool, len(snaps))
	for _, s := range snaps {
		seen[s.name] = true
		w := watchOf(s)
		prev, known := st.known[s.name]
		if !known {
			out = append(out, spawnEvent(f, s), statusEvent(f, s))
			st.known[s.name] = w
			continue
		}
		if prev != w {
			out = append(out, statusEvent(f, s))
			st.known[s.name] = w
		}
	}
	left := false
	for name, w := range st.known {
		if !seen[name] {
			out = append(out, closedEvent(name, w))
			delete(st.known, name)
			left = true
		}
	}
	// A vanished agent: Close() ran reassignOnLeave right before OnChange, so
	// its tasks may be unassigned again - the board digest follows.
	if left {
		out = append(out, boardEvent(f, "leave"))
	}
	st.mu.Unlock()
	for _, ev := range out {
		f.emit(ev)
	}
}

// agentSnap is a copy of one agent's announced fields, taken under the Fleet
// lock (the live struct is written under it; a client frame must not read it
// racing). ring points at the agent's ring, whose own lock guards the entries.
type agentSnap struct {
	name, role, workspace, model, sessionID, charter, spawnedBy, status, reason string
	home                                                                        bool
	unread, approvals                                                           int
	createdAt                                                                   time.Time
	child                                                                       ChildActivity
	ring                                                                        *Ring
}

func (f *Fleet) snapshot() []agentSnap {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]agentSnap, 0, len(f.agents))
	for _, a := range f.agents {
		out = append(out, agentSnap{name: a.Name, role: a.Role, workspace: a.Workspace, model: a.Model, sessionID: a.SessionID,
			charter: a.Charter, spawnedBy: a.SpawnedBy, home: a.Home, status: a.Status, reason: a.Reason,
			unread: a.Unread, approvals: a.Approvals, createdAt: a.CreatedAt, child: a.Child, ring: a.Ring})
	}
	return out
}

func watchOf(s agentSnap) agentWatch {
	return agentWatch{status: s.status, reason: s.reason, model: s.model, workspace: s.workspace, role: s.role,
		unread: s.unread, approvals: s.approvals}
}

func spawnEvent(f *Fleet, s agentSnap) FleetEvent {
	return FleetEvent{Kind: EventAgentSpawn, Agent: s.name, At: s.createdAt, Data: AgentSpawnData{
		Name: s.name, SeatID: seatIDOrEmpty(f, s.name), Role: s.role, Model: s.model, Workspace: s.workspace, SessionID: s.sessionID,
		Charter: s.charter, SpawnedBy: s.spawnedBy, Home: s.home, Status: s.status}}
}

func statusEvent(f *Fleet, s agentSnap) FleetEvent {
	return FleetEvent{Kind: EventAgentStatus, Agent: s.name, Data: AgentStatusData{
		Status: s.status, SeatID: seatIDOrEmpty(f, s.name), Reason: s.reason, Inflight: currentTool(&Agent{Ring: s.ring}, s.status),
		Unread: s.unread, Approvals: s.approvals, Role: s.role, Model: s.model, Workspace: s.workspace}}
}

// seatIDOrEmpty is the seat id of a roster name when it differs from the
// name (the frames' seat_id is omitempty: a seat without an identity shows as
// its name).
func seatIDOrEmpty(f *Fleet, name string) string {
	if id := f.SeatID(name); id != name {
		return id
	}
	return ""
}

func closedEvent(name string, w agentWatch) FleetEvent {
	return FleetEvent{Kind: EventAgentStatus, Agent: name, Data: AgentStatusData{
		Status: StatusClosed, Role: w.role, Model: w.model, Workspace: w.workspace}}
}

func focusEvent(name string) FleetEvent {
	return FleetEvent{Kind: EventFleetFocus, Agent: name, Data: FleetFocusData{Agent: name}}
}

func boardEvent(f *Fleet, reason string) FleetEvent {
	d := BoardUpdateData{Reason: reason, Plans: []BoardPlanDigest{}}
	if f.board != nil {
		for _, p := range f.board.Plans() {
			counts := map[string]int{}
			for _, t := range p.Tasks {
				counts[t.State]++
			}
			d.Plans = append(d.Plans, BoardPlanDigest{ID: p.ID, Subject: p.Subject, State: p.State, Rev: p.Rev,
				Coordinator: p.Coordinator, Acceptance: p.Acceptance, Tasks: counts})
		}
	}
	return FleetEvent{Kind: EventBoardUpdate, Data: d}
}

func roomPostData(m Message) RoomPostData {
	return RoomPostData{From: m.From, Kind: m.Kind, Text: m.Text, Mentions: m.Mentions, InReplyTo: m.InReplyTo, Task: m.Task, Urgent: m.Urgent, Card: m.Card, Images: len(m.Images)}
}

// SetFocus records which agent panel the human looks at ("" = the Room view)
// and emits fleet_focus when it changed. An unknown name is refused.
func (f *Fleet) SetFocus(name string) error {
	name = strings.TrimSpace(name)
	if name != "" {
		// A client may name the agent by its seat id (the id it shows).
		name = f.resolveName(name)
		if _, ok := f.Agent(name); !ok {
			return fmt.Errorf("peers: agent %q not found", name)
		}
	}
	// The focus lives on the fleet, not only in the clients' sink: without a
	// WebUI/phone client there is no sink, and a shown panel's own stream
	// would still count as unread (UX journey 2026-12-29: the home panel
	// open, its badge growing). The sink's replay reads it from here too.
	f.mu.Lock()
	changed := f.focus != name
	f.focus = name
	f.mu.Unlock()
	if changed {
		f.emit(focusEvent(name))
		if f.OnFocusChange != nil {
			f.OnFocusChange(name)
		}
	}
	// Looking at an agent is reading it.
	if name != "" {
		f.SetUnread(name, 0)
	}
	return nil
}

// Focus returns the agent the human looks at ("" = the Room view).
func (f *Fleet) Focus() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.focus
}

// BoardChanged announces a plan / task mutation to the clients (board_update,
// reason "change"). The Board has no change hook yet - the planning tools of
// P2 mutate it through FleetAPI - so until they call this, the only automatic
// board_update is the one that follows an agent leaving (its tasks go back to
// unassigned in Close, right before OnChange) and the connect-time replay.
func (f *Fleet) BoardChanged() {
	f.emit(boardEvent(f, "change"))
}

// RecordStream appends a stream event to the agent's ring (the agents list,
// peer_context and the client transcripts read it) and emits agent_text for
// the kinds a transcript shows: text, reasoning, tool_call (the call's done
// event carries the full arguments), tool_result. Partial tool-call chunks
// and turn bookkeeping events are stored but not announced. An unknown agent
// is ignored (a seat may outlive its roster entry by a moment).
func (f *Fleet) RecordStream(name string, ev provider.StreamEvent) {
	f.mu.Lock()
	a, ok := f.byName[name]
	f.mu.Unlock()
	if !ok || a.Ring == nil {
		return
	}
	e := a.Ring.Add(ev)
	data, ok := agentTextData(ev)
	if !ok {
		return
	}
	// Badge: output the human does not see lands as unread on the agent
	// (its panel is not the focused one). The first one and then at most
	// one per half second ask for a re-render, so a streaming agent does
	// not flood the clients while the badge still follows the stream.
	focused := f.Focus() == name
	f.mu.Lock()
	announce := false
	if !focused && a.Role != RoleRoom {
		// A streamed reply arrives as many chunks, and so does a thinking
		// block: each run of one kind (text, reasoning) is one item - the
		// badge counts things to look at, not LLM deltas (owner report
		// 2026-12-29: "(unread 14)" after one reply of a thinking model,
		// every reasoning chunk counted). Any other event - a tool call, a
		// result - closes the run.
		counts := true
		switch data.Kind {
		case TextKindText, TextKindReasoning:
			counts = data.Kind != a.unreadRun
			a.unreadRun = data.Kind
		default:
			a.unreadRun = ""
		}
		if counts {
			announce = a.Unread == 0 || time.Since(a.unreadAt) > 500*time.Millisecond
			a.unreadAt = time.Now()
			a.Unread++
		}
	}
	f.mu.Unlock()
	if announce {
		f.changed()
	}
	f.emit(FleetEvent{Kind: EventAgentText, Agent: name, Cursor: int64(e.Seq), At: e.At, Data: data})
}

// wakePrefix marks the ring entry that carries a wake (the Room digest a
// turn was started with): clients render it as the human's prompt, not as
// the agent's words.
const wakePrefix = "[wake] "

// RecordPrompt stores the text a turn was started with (a Room wake) in the
// agent's ring and announces it as a prompt item. It is the human's words:
// it never counts as unread.
func (f *Fleet) RecordPrompt(name, text string) {
	f.mu.Lock()
	a, ok := f.byName[name]
	f.mu.Unlock()
	if !ok || a.Ring == nil || text == "" {
		return
	}
	e := a.Ring.Add(provider.StreamEvent{Type: provider.StreamEventSystem, Text: wakePrefix + text})
	f.emit(FleetEvent{Kind: EventAgentText, Agent: name, Cursor: int64(e.Seq), At: e.At,
		Data: AgentTextData{Kind: TextKindPrompt, Text: text}})
}

// agentTextData maps a ring event to its client form; false for the events a
// transcript does not show.
func agentTextData(ev provider.StreamEvent) (AgentTextData, bool) {
	switch ev.Type {
	case provider.StreamEventText, provider.StreamEventSystem:
		if ev.Text == "" {
			return AgentTextData{}, false
		}
		if strings.HasPrefix(ev.Text, wakePrefix) {
			// A replay of the ring sees the wake entries as prompts too.
			return AgentTextData{Kind: TextKindPrompt, Text: strings.TrimPrefix(ev.Text, wakePrefix)}, true
		}
		return AgentTextData{Kind: TextKindText, Text: ev.Text}, true
	case provider.StreamEventReasoning:
		if ev.Text == "" {
			return AgentTextData{}, false
		}
		return AgentTextData{Kind: TextKindReasoning, Text: ev.Text}, true
	case provider.StreamEventToolCallDone:
		name := strings.TrimSpace(ev.Tool.Name)
		if name == "" {
			name = "tool"
		}
		return AgentTextData{Kind: TextKindToolCall, Tool: name, ToolID: ev.Tool.ID,
			Text: truncateRunes(strings.TrimSpace(string(ev.Tool.Arguments)), fleetArgsMaxRunes)}, true
	case provider.StreamEventToolResult:
		return AgentTextData{Kind: TextKindToolResult, Tool: ev.Tool.Name, ToolID: ev.Tool.ID,
			Text: truncateRunes(ev.Result, fleetResultMaxRunes), IsError: ev.IsError}, true
	}
	return AgentTextData{}, false
}

func truncateRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max]) + "…"
}

// Cursor returns the client's resume point right now: the newest Room
// message id and, per agent, the newest ring sequence (the value a client
// passes back as `room=` / `<name>=` after seeing everything).
func (f *Fleet) Cursor() FleetCursor {
	c := FleetCursor{Room: f.room.Last(), Text: map[string]uint64{}}
	for _, s := range f.snapshot() {
		if s.ring == nil {
			continue
		}
		_, next := s.ring.Since(0)
		if next > 0 {
			c.Text[s.name] = next - 1
		}
	}
	return c
}

// Replay returns the events a client that saw cursor gets on (re)connect,
// in order: the roster (agent_spawn + agent_status for every agent - a client
// replaces its roster with them), the Room messages after the cursor, each
// agent's ring items after its cursor, the board digest (reason "replay") and
// the current focus. Pages are the newest maxRoom messages / maxText items
// (<= 0 means the defaults). An agent's cursor is the newest sequence it saw:
// 0 means nothing, so the whole page is replayed; a nonzero cursor resumes
// after it. Live events that arrive meanwhile may duplicate replayed ones.
func (f *Fleet) Replay(cursor FleetCursor, maxRoom, maxText int) []FleetEvent {
	if maxRoom <= 0 {
		maxRoom = DefaultReplayRoom
	}
	if maxText <= 0 {
		maxText = DefaultReplayText
	}
	snaps := f.snapshot()
	out := make([]FleetEvent, 0, len(snaps)*2+9)
	// The Room's name and mode lead: a client titles its Room with them and
	// clears its stream when the generation is not the one it saw (the Room
	// was closed while it was offline).
	out = append(out, f.roomMetaEvent(false))
	for _, s := range snaps {
		out = append(out, spawnEvent(f, s), statusEvent(f, s))
	}
	msgs := f.room.Since(cursor.Room)
	if len(msgs) > maxRoom {
		msgs = msgs[len(msgs)-maxRoom:]
	}
	for _, m := range msgs {
		out = append(out, FleetEvent{Kind: EventRoomPost, Agent: m.From, Cursor: m.ID, At: m.At, Data: roomPostData(m)})
	}
	for _, s := range snaps {
		if s.ring == nil {
			continue
		}
		from := uint64(0)
		if seen, ok := cursor.Text[s.name]; ok && seen > 0 {
			from = seen + 1
		}
		entries, _ := s.ring.Since(from)
		if len(entries) > maxText {
			entries = entries[len(entries)-maxText:]
		}
		for _, e := range entries {
			if data, ok := agentTextData(e.Ev); ok {
				out = append(out, FleetEvent{Kind: EventAgentText, Agent: s.name, Cursor: int64(e.Seq), At: e.At, Data: data})
			}
		}
	}
	out = append(out, boardEvent(f, "replay"))
	if focus := f.Focus(); focus != "" {
		out = append(out, focusEvent(focus))
	}
	return out
}
