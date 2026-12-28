package main

// agent_bridge.go - the desktop's bridge to the fleet (peer-agents tasks.md
// #18, US7 / US2b). The desktop process embeds one ggcode runtime (the home
// agent's ChatBridge); the fleet it belongs to is a *peers.Fleet whose Room,
// roster and Board are keyed by the host workspace. This file is the only
// place the frontend's fleet API meets that fleet:
//
//   - the bound methods (FleetAgents, FleetOpenAgent / FleetBack, FleetPost,
//     FleetSpawn, FleetClose, FleetCatchUp, SessionSearch, FleetAgentTranscript,
//     FleetBoard / FleetBoardAction, FleetAction) proxy the WebUI fleet actions
//     to the process (action names: room_post, fleet_focus, agent_spawn,
//     agent_close, session_search, board_action, catch_up);
//   - every peers.FleetEvent is forwarded to the frontend as ONE typed Wails
//     event, "fleet:frame", carrying the flattened frame of
//     internal/webui/server_websocket_fleet.go (type + agent + cursor + at +
//     the payload's fields) - the Room view, the agents list, the Board and
//     the agent panels switch on frame.type exactly like the WebUI socket;
//   - the frames the human should hear about (a mention, an urgent post, a
//     waiting approval) become native notifications that name the agent.

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/provider"
)

// Fleet frame events (Wails). Every fleet frame rides fleetFrameEvent; a replay
// (Attach, FleetReplay) opens with a frame of type fleetReset - the frontend
// drops the previous Room before the frames of the new one - and ends with a
// frame of type fleetReplayDone. Detach emits the reset alone: no replay
// follows, the Room of the workspace that closed is simply gone.
const (
	fleetFrameEvent = "fleet:frame"
	fleetReset      = "fleet_reset"
	fleetReplayDone = "fleet_replay_done"
	fleetAck        = "fleet_ack"
)

// Fleet action names (the WebUI contract the desktop codes against).
const (
	actionRoomPost      = "room_post"
	actionFleetFocus    = "fleet_focus"
	actionAgentSpawn    = "agent_spawn"
	actionAgentClose    = "agent_close"
	actionSessionSearch = "session_search"
	actionBoardAction   = "board_action"
	actionCatchUp       = "catch_up"
	actionRoomMode      = "room_mode"
	actionCommand       = "command"
)

// homeAgentName is the roster name of the agent the desktop process runs
// (its ChatBridge) - the name the TUI gives the agent it started with, so a
// Room shared with a TUI session on the same workspace sees one "home".
const homeAgentName = "home"

// What the catch-up action asks for: the Room agent summarizes the Room, a
// single agent reports its own progress. English so an English UI gets an
// English digest; the frontend passes its translated prompts (FleetCatchUp)
// and these are the fallbacks.
const (
	catchUpPrompt     = "Report your current progress and blockers in 3 lines or fewer."
	catchUpRoomPrompt = "Summarize the current progress from the recent Room content (who is doing what, what is blocked) and @ the right agent to continue."
)

// notifyBodyMaxRunes bounds a notification body.
const notifyBodyMaxRunes = 200

// errNoFleet is the answer of every action while the desktop runs without a
// fleet (onboarding, a workspace that failed to open).
var errNoFleet = errors.New("fleet: no agents in this workspace yet")

// FleetSource is the fleet face the desktop bridge needs. *peers.Fleet
// implements it.
type FleetSource interface {
	Agents() []*peers.Agent
	Agent(name string) (*peers.Agent, bool)
	HostWorkspace() string
	Replay(cursor peers.FleetCursor, maxRoom, maxText int) []peers.FleetEvent
	Cursor() peers.FleetCursor
	SetEventSink(fn func(peers.FleetEvent))
	SetFocus(name string) error
	Focus() string
	HumanSay(text string) (peers.Message, error)
	Direct(name, text string) error
	EnsureHost() (*peers.Agent, error)
	SpawnBuilt(spec peers.AgentSpec, model string) (*peers.Agent, error)
	Close(name, by string, force bool) (bool, error)
	Transcript(agent string, limit int) ([]peers.TranscriptItem, error)
	Board() *peers.Board
	BoardChanged()
	Room() *peers.Room
}

var _ FleetSource = (*peers.Fleet)(nil)

// fleetNotifier is the slice of NotificationManager the bridge uses; the
// approval lane is the one the OS treats as urgent.
type fleetNotifier interface {
	Notify(title, body string)
	NotifyApprovalNeeded(title, body string)
}

var _ fleetNotifier = (*NotificationManager)(nil)

// AgentBridge forwards one fleet to the frontend and dispatches the fleet
// actions back to it. It is safe for concurrent use.
type AgentBridge struct {
	emit   func(name string, payload interface{})
	notify func() fleetNotifier

	mu        sync.Mutex
	src       FleetSource
	approvals map[string]int // agent -> approvals announced last (a rising edge notifies)
	// command runs a slash command on the desktop's home runtime (its
	// ChatBridge); openHome tells the UI to show that runtime's chat, where
	// the command's answer or dialog appears. nil: no runtime to run on.
	command func(text string) (openHome bool, err error)
}

// SetCommandFn installs the runner for slash commands typed in the Room
// composer (fleet_host.go: the home runtime's chat).
func (b *AgentBridge) SetCommandFn(fn func(text string) (bool, error)) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.command = fn
	b.mu.Unlock()
}

// FleetRoomController is the Room mode face *peers.Fleet has; a source
// without it keeps every other action (Room mode is then refused).
type FleetRoomController interface {
	RoomActive() bool
	StartRoom() (*peers.Agent, error)
	CloseRoom() error
	SetRoomName(name string) error
}

// NewAgentBridge returns a bridge that emits Wails events through emit and
// notifies through notify (resolved lazily: the manager exists after startup).
func NewAgentBridge(emit func(name string, payload interface{}), notify func() fleetNotifier) *AgentBridge {
	return &AgentBridge{emit: emit, notify: notify, approvals: map[string]int{}}
}

// Attach connects the bridge to src: the bridge becomes the fleet's event
// sink (one sink per fleet - the host fans out; here the desktop is the only
// client) and replays the roster, the Room, the rings and the Board to the
// frontend, opened by a fleet_reset frame (the frontend drops the previous
// workspace's Room: its cursors restart at 1 and would merge into this one)
// and closed by a fleet_replay_done frame. A previous source is detached
// first (a workspace switch).
func (b *AgentBridge) Attach(src FleetSource) {
	if b == nil || src == nil {
		return
	}
	b.detach(false)
	b.mu.Lock()
	b.src = src
	b.approvals = map[string]int{}
	b.mu.Unlock()
	src.SetEventSink(b.onFleetEvent)
	b.Replay()
}

// Detach disconnects the bridge from its fleet (the sink is removed and the
// Room log closed); the frontend is told with a lone fleet_reset frame, so the
// Room it showed does not outlive the workspace.
func (b *AgentBridge) Detach() {
	if b == nil {
		return
	}
	b.detach(true)
}

// detach removes the source; with announce the frontend gets a fleet_reset.
func (b *AgentBridge) detach(announce bool) {
	if b == nil {
		return
	}
	b.mu.Lock()
	src := b.src
	b.src = nil
	b.approvals = map[string]int{}
	b.mu.Unlock()
	if src != nil {
		src.SetEventSink(nil)
		if r := src.Room(); r != nil {
			_ = r.Close()
		}
	}
	if announce {
		b.emit(fleetFrameEvent, map[string]interface{}{"type": fleetReset})
	}
}

// Replay resends the fleet to the frontend: a fleet_reset frame (a replay
// follows), every replay frame of the fleet from the beginning, and the
// fleet_replay_done frame. The frontend asks for it on mount (startup ran the
// Attach replay before it subscribed) and on a workspace change. Without a
// fleet only the reset is sent: nothing is present, nothing follows.
func (b *AgentBridge) Replay() {
	if b == nil {
		return
	}
	src := b.Source()
	if src == nil {
		b.emit(fleetFrameEvent, map[string]interface{}{"type": fleetReset})
		return
	}
	b.emit(fleetFrameEvent, map[string]interface{}{"type": fleetReset, "replay": true})
	for _, ev := range src.Replay(peers.FleetCursor{Text: map[string]uint64{}}, 0, 0) {
		b.emitFrame(ev)
	}
	cursor := src.Cursor().String()
	b.emit(fleetFrameEvent, map[string]interface{}{"type": fleetReplayDone, "cursor": cursor})
	debug.Log("desktop", "fleet replay: %d agent(s), room cursor %q", len(src.Agents()), cursor)
}

// FleetReplay replays the fleet to the frontend (the mount of the fleet
// subscription, a workspace change).
func (a *App) FleetReplay() { a.fleet.Replay() }

// Source returns the connected fleet (nil when the desktop runs without one
// or the App was built without a bridge - tests construct App values).
func (b *AgentBridge) Source() FleetSource {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.src
}

// Attached reports whether a fleet is connected.
func (b *AgentBridge) Attached() bool { return b.Source() != nil }

func (b *AgentBridge) emitFrame(ev peers.FleetEvent) {
	if b.emit != nil {
		b.emit(fleetFrameEvent, fleetFrame(ev))
	}
}

// onFleetEvent is the fleet's sink: every live event reaches the frontend,
// and the ones the human should hear about become notifications.
func (b *AgentBridge) onFleetEvent(ev peers.FleetEvent) {
	b.emitFrame(ev)
	b.notifyFrame(ev)
}

// notifyFrame routes one live fleet frame to the native notifications.
func (b *AgentBridge) notifyFrame(ev peers.FleetEvent) {
	if b.notify == nil {
		return
	}
	nm := b.notify()
	if nm == nil {
		return
	}
	switch ev.Kind {
	case peers.EventRoomPost:
		d, ok := ev.Data.(peers.RoomPostData)
		if !ok || !notifyRoomPost(ev.Agent, d) {
			return
		}
		nm.Notify(agentTitle(ev.Agent), oneLine(d.Text, notifyBodyMaxRunes))
	case peers.EventAgentStatus:
		d, ok := ev.Data.(peers.AgentStatusData)
		if !ok || d.Status == peers.StatusClosed {
			return
		}
		b.mu.Lock()
		prev := b.approvals[ev.Agent]
		b.approvals[ev.Agent] = d.Approvals
		b.mu.Unlock()
		// A rising edge notifies once; the home agent's approval banner comes
		// from its own stream event (approval:request, with the tool and the
		// request id), so the roster frame does not repeat it.
		if d.Approvals <= prev || ev.Agent == homeAgentName {
			return
		}
		body := "Approval needed"
		if d.Inflight != "" {
			body += ": " + d.Inflight
		}
		if d.Approvals > 1 {
			body += fmt.Sprintf(" (%d waiting)", d.Approvals)
		}
		nm.NotifyApprovalNeeded(agentTitle(ev.Agent), body)
	}
}

// notifyRoomPost reports whether a Room message is for the human's ears: an
// urgent post, or one that @mentions the human (the speaker is an agent -
// the human's own words and the system rows never notify).
func notifyRoomPost(from string, d peers.RoomPostData) bool {
	if from == "" || from == peers.Human || from == peers.SystemFrom {
		return false
	}
	switch d.Kind {
	case peers.KindNotice, peers.KindJoin, peers.KindLeave:
		return false
	}
	if d.Urgent {
		return true
	}
	return MentionsHuman(d.Text)
}

// MentionsHuman reports whether a Room text @mentions the human.
func MentionsHuman(text string) bool {
	for _, m := range peers.ParseMentions(text) {
		switch strings.ToLower(m) {
		case "human", "you", "user", "人类", "我":
			return true
		}
	}
	return false
}

// agentTitle is the notification title of an agent's frame: its name, so the
// banner says who is talking.
func agentTitle(agent string) string {
	if strings.TrimSpace(agent) == "" {
		return "GGCode"
	}
	return agent
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if max <= 0 || len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// fleetFrame flattens one fleet event into the frontend's frame (the WebUI
// wire form): type, agent, the cursor of the cursor-bearing kinds, the time,
// then the payload's fields next to the envelope.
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
			debug.Log("desktop", "fleet event %s %s: payload not serializable: %v", ev.Kind, ev.Agent, err)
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

// FleetAgentInfo is one row of the agents list: identity (name, role,
// workspace, model, session) plus the live state (status word, current tool,
// unread and approval badges). `room` first, then `home`, then the others.
type FleetAgentInfo struct {
	Name      string `json:"name"`
	Role      string `json:"role"`
	Status    string `json:"status"`
	Reason    string `json:"reason,omitempty"`
	Inflight  string `json:"inflight,omitempty"`
	Model     string `json:"model,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Charter   string `json:"charter,omitempty"`
	Home      bool   `json:"home,omitempty"`
	IsRoom    bool   `json:"isRoom"`
	Unread    int    `json:"unread"`
	Approvals int    `json:"approvals"`
	CanClose  bool   `json:"canClose"`
}

// FleetAgents returns the roster for the agents list, `room · host` first
// (empty without a fleet: the single-agent view stays).
func (a *App) FleetAgents() []FleetAgentInfo { return a.fleet.Agents() }

// Agents returns the roster rows of the connected fleet, the Room agent
// first, then the home agent, then the others in spawn order.
func (b *AgentBridge) Agents() []FleetAgentInfo {
	src := b.Source()
	if src == nil {
		return []FleetAgentInfo{}
	}
	agents := src.Agents()
	sort.SliceStable(agents, func(i, j int) bool { return agentRank(agents[i]) < agentRank(agents[j]) })
	out := make([]FleetAgentInfo, 0, len(agents))
	for _, ag := range agents {
		out = append(out, agentInfo(src, ag))
	}
	return out
}

func agentRank(a *peers.Agent) int {
	switch {
	case a.IsRoom():
		return 0
	case a.Home:
		return 1
	}
	return 2
}

// agentInfo copies one roster row: the identity from the Agent (written once
// at spawn), the volatile fields through AgentInfo (taken under the fleet
// lock), the current tool from the ring.
func agentInfo(src FleetSource, a *peers.Agent) FleetAgentInfo {
	info := FleetAgentInfo{Name: a.Name, Role: a.Role, Workspace: a.Workspace, SessionID: a.SessionID,
		Charter: a.Charter, Home: a.Home, IsRoom: a.IsRoom(), CanClose: !a.Home && !a.IsRoom()}
	if live, ok := src.(interface {
		AgentInfo(name string) (peers.AgentInfo, bool)
	}); ok {
		if li, ok := live.AgentInfo(a.Name); ok {
			info.Status, info.Reason, info.Model, info.Workspace = li.Status, li.Reason, li.Model, li.Workspace
			info.Unread, info.Approvals = li.Unread, li.Approvals
		}
	}
	if info.Model == "" {
		info.Model = a.Model
	}
	if info.Status == "" {
		info.Status = a.Status
	}
	info.Inflight = inflightTool(a)
	return info
}

// inflightTool names the tool an agent is running now: the newest tool call
// of its ring that has not returned ("" when idle).
func inflightTool(a *peers.Agent) string {
	if a == nil || a.Ring == nil {
		return ""
	}
	entries, _ := a.Ring.Since(0)
	returned := map[string]bool{}
	for i := len(entries) - 1; i >= 0; i-- {
		ev := entries[i].Ev
		switch ev.Type {
		case provider.StreamEventToolResult:
			returned[ev.Tool.ID] = true
		case provider.StreamEventToolCallDone, provider.StreamEventToolCallChunk:
			if returned[ev.Tool.ID] {
				continue
			}
			name := strings.TrimSpace(ev.Tool.Name)
			if name == "" {
				return "tool"
			}
			return name
		}
	}
	return ""
}

// FleetOpenAgent focuses an agent panel (the fleet_focus action): the fleet
// records the focus and every client receives the frame. It returns the row
// so the panel header renders without a second round trip.
func (a *App) FleetOpenAgent(name string) (*FleetAgentInfo, error) { return a.fleet.OpenAgent(name) }

// OpenAgent focuses name (an unknown agent is an error).
func (b *AgentBridge) OpenAgent(name string) (*FleetAgentInfo, error) {
	src := b.Source()
	if src == nil {
		return nil, errNoFleet
	}
	name = strings.TrimSpace(name)
	ag, ok := src.Agent(name)
	if !ok {
		return nil, fmt.Errorf("fleet: agent %q not found", name)
	}
	if err := src.SetFocus(name); err != nil {
		return nil, err
	}
	info := agentInfo(src, ag)
	return &info, nil
}

// FleetBack returns from an agent panel to the Room (fleet_focus with "").
func (a *App) FleetBack() error { return a.fleet.Back() }

// Back focuses the Room view.
func (b *AgentBridge) Back() error {
	src := b.Source()
	if src == nil {
		return errNoFleet
	}
	return src.SetFocus("")
}

// FleetPost posts to the Room as the human (room_post). With an agent the
// text is addressed to it: a leading @name is added unless the text already
// mentions it, so the agent wakes.
func (a *App) FleetPost(text, agent string) error { return a.fleet.Post(text, agent) }

// Post posts text to the Room as the human, addressed to agent when given. A
// slash command without an addressee is not posted: the Room host LLM would
// read a command the human meant for the process - it runs through Command.
func (b *AgentBridge) Post(text, agent string) error {
	src := b.Source()
	if src == nil {
		return errNoFleet
	}
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "/") && strings.TrimSpace(agent) == "" {
		_, err := b.Command(text)
		return err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return fmt.Errorf("fleet: empty post")
	}
	agent = strings.TrimSpace(agent)
	if agent != "" && agent != peers.NameRoom && !mentionsAgent(text, agent) {
		text = "@" + agent + " " + text
	}
	_, err := src.HumanSay(text)
	return err
}

// Command runs a slash command typed in the Room composer: /room (and its
// close / setname forms) on the fleet, every other one on the home runtime.
// openHome asks the UI to show the home chat, where the answer (a dialog, a
// panel, a URL) appears. The fleet's agent commands are terminal-only here:
// the desktop has the spawn dialog and the agent menu for them.
func (b *AgentBridge) Command(text string) (openHome bool, err error) {
	text = strings.TrimSpace(text)
	if text == "" || !strings.HasPrefix(text, "/") {
		return false, fmt.Errorf("fleet: not a command")
	}
	fields := strings.Fields(text)
	switch strings.ToLower(fields[0]) {
	case "/room":
		arg := strings.TrimSpace(text[len(fields[0]):])
		lower := strings.ToLower(arg)
		switch {
		case strings.HasPrefix(lower, "close"):
			err = b.RoomMode(false, "")
		case strings.HasPrefix(lower, "setname"):
			err = b.RoomMode(true, strings.TrimSpace(arg[len("setname"):]))
		default:
			err = b.RoomMode(true, "")
		}
		return false, err
	case "/agent", "/all", "/continue":
		return false, fmt.Errorf("fleet: %s runs in the terminal; here use the spawn button, @mentions and the agent menu", fields[0])
	}
	b.mu.Lock()
	command := b.command
	b.mu.Unlock()
	if command == nil {
		return false, fmt.Errorf("fleet: commands cannot run without the home runtime")
	}
	return command(text)
}

// RoomMode turns Room mode on or off, or renames the Room (name != "").
func (b *AgentBridge) RoomMode(on bool, name string) error {
	src := b.Source()
	if src == nil {
		return errNoFleet
	}
	rc, ok := src.(FleetRoomController)
	if !ok {
		return fmt.Errorf("fleet: this host has no Room mode")
	}
	if name != "" {
		return rc.SetRoomName(name)
	}
	if on && !rc.RoomActive() {
		_, err := rc.StartRoom()
		return err
	}
	if !on && rc.RoomActive() {
		return rc.CloseRoom()
	}
	return nil
}

func mentionsAgent(text, agent string) bool {
	for _, m := range peers.ParseMentions(text) {
		if strings.EqualFold(m, agent) {
			return true
		}
	}
	return false
}

// FleetSpawnRequest is the spawn dialog: role and charter describe the
// newcomer, workspace / session_id where it runs (a session decides the
// workspace when the picker chose one), model and name optionally.
type FleetSpawnRequest struct {
	Name      string `json:"name"`
	Role      string `json:"role"`
	Charter   string `json:"charter"`
	Workspace string `json:"workspace"`
	Model     string `json:"model"`
	SessionID string `json:"session_id"`
}

// FleetSpawn builds and announces an agent (the agent_spawn action). The
// build runs in the foreground of the call: the dialog waits for it.
func (a *App) FleetSpawn(req FleetSpawnRequest) (*FleetAgentInfo, error) { return a.fleet.Spawn(req) }

// Spawn builds the agent through the fleet's builder and announces it. With
// two or more agents the Room agent is ensured (US2b).
func (b *AgentBridge) Spawn(req FleetSpawnRequest) (*FleetAgentInfo, error) {
	src := b.Source()
	if src == nil {
		return nil, errNoFleet
	}
	spec := peers.AgentSpec{Name: strings.TrimSpace(req.Name), Role: strings.TrimSpace(req.Role),
		Charter: strings.TrimSpace(req.Charter), Workspace: strings.TrimSpace(req.Workspace),
		Model: strings.TrimSpace(req.Model), SessionID: strings.TrimSpace(req.SessionID), SpawnedBy: peers.Human}
	if spec.Role == "" {
		spec.Role = "dev"
	}
	if spec.Name == "" {
		spec.Name = spec.Role
	}
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	ag, err := src.SpawnBuilt(spec, spec.Model)
	if err != nil {
		return nil, err
	}
	if !ag.IsRoom() {
		if _, err := src.EnsureHost(); err != nil {
			debug.Log("desktop", "room host: %v", err)
		}
	}
	info := agentInfo(src, ag)
	return &info, nil
}

// FleetClose closes an agent (agent_close); the home agent cannot be closed.
// A working agent is cancelled only with force (the UI asks first), so a
// mis-click never ends a run.
func (a *App) FleetClose(name string, force bool) error { return a.fleet.Close(name, force) }

// Close removes name from the roster (by the human); without force a working
// agent stays (the fleet asks the Room instead of cancelling its run).
func (b *AgentBridge) Close(name string, force bool) error {
	src := b.Source()
	if src == nil {
		return errNoFleet
	}
	_, err := src.Close(strings.TrimSpace(name), peers.Human, force)
	return err
}

// FleetCatchUp asks for a progress digest (catch_up): the Room agent when it
// exists, else every agent; with an agent, that agent only. The prompts are
// the frontend's translations of the catch-up copy (blank: the English ones).
func (a *App) FleetCatchUp(agent, prompt, roomPrompt string) error {
	return a.fleet.CatchUp(agent, prompt, roomPrompt)
}

// CatchUp asks the Room agent (agent "") or one agent for a digest. The two
// prompts are the per-agent and the Room-digest texts; a blank one keeps the
// English default.
func (b *AgentBridge) CatchUp(agent, prompt, roomPrompt string) error {
	src := b.Source()
	if src == nil {
		return errNoFleet
	}
	agentPrompt := strings.TrimSpace(prompt)
	if agentPrompt == "" {
		agentPrompt = catchUpPrompt
	}
	digestPrompt := strings.TrimSpace(roomPrompt)
	if digestPrompt == "" {
		digestPrompt = catchUpRoomPrompt
	}
	asked := func(name, text string) error { return src.Direct(name, text) }
	agent = strings.TrimSpace(agent)
	if agent != "" {
		if _, ok := src.Agent(agent); !ok {
			return fmt.Errorf("fleet: agent %q not found", agent)
		}
		if agent == peers.NameRoom {
			return asked(agent, digestPrompt)
		}
		return asked(agent, agentPrompt)
	}
	if room, ok := src.Agent(peers.NameRoom); ok && room.Status != peers.StatusFailed {
		return asked(peers.NameRoom, digestPrompt)
	}
	for _, ag := range src.Agents() {
		if !ag.IsRoom() {
			_ = asked(ag.Name, agentPrompt)
		}
	}
	return nil
}

// FleetAgentTranscriptItem is one transcript item of an agent panel: the
// agent_text frame form with its sequence and time.
type FleetAgentTranscriptItem struct {
	Seq     uint64 `json:"seq"`
	At      string `json:"at"`
	Kind    string `json:"kind"`
	Text    string `json:"text"`
	Tool    string `json:"tool,omitempty"`
	ToolID  string `json:"tool_id,omitempty"`
	IsError bool   `json:"is_error,omitempty"`
}

// FleetAgentTranscript returns the newest limit transcript items of an agent
// (its ring: what the agent_text frames carry), oldest first.
func (a *App) FleetAgentTranscript(agent string, limit int) ([]FleetAgentTranscriptItem, error) {
	return a.fleet.Transcript(agent, limit)
}

// Transcript pages an agent's ring for its panel.
func (b *AgentBridge) Transcript(agent string, limit int) ([]FleetAgentTranscriptItem, error) {
	src := b.Source()
	if src == nil {
		return nil, errNoFleet
	}
	items, err := src.Transcript(strings.TrimSpace(agent), limit)
	if err != nil {
		return nil, err
	}
	out := make([]FleetAgentTranscriptItem, 0, len(items))
	for _, it := range items {
		out = append(out, FleetAgentTranscriptItem{Seq: it.Seq, At: it.At.UTC().Format(time.RFC3339Nano),
			Kind: it.Kind, Text: it.Text, Tool: it.Tool, ToolID: it.ToolID, IsError: it.IsError})
	}
	return out, nil
}

// FleetAction dispatches a fleet action by its wire name with a JSON payload
// (the fields of the action without "type") and answers fleet_ack as JSON.
// An unknown action is an error - the UI shows the text instead of failing
// silently when the process speaks a newer contract.
func (a *App) FleetAction(action, payloadJSON string) (string, error) {
	return a.fleet.Action(action, json.RawMessage(payloadJSON))
}

// Action is the by-name dispatcher behind the typed bound methods.
func (b *AgentBridge) Action(action string, payload json.RawMessage) (string, error) {
	if len(payload) == 0 {
		payload = json.RawMessage("{}")
	}
	decode := func(v interface{}) error {
		if err := json.Unmarshal(payload, v); err != nil {
			return fmt.Errorf("fleet: bad %s payload: %w", action, err)
		}
		return nil
	}
	ack := func(result interface{}) (string, error) {
		m := map[string]interface{}{"type": fleetAck, "action": action}
		if result != nil {
			if raw, ok := result.(error); !ok || raw == nil {
				m["result"] = result
			}
		}
		raw, err := json.Marshal(m)
		if err != nil {
			return "", err
		}
		return string(raw), nil
	}
	var err error
	var result interface{}
	switch action {
	case actionRoomPost:
		var p struct {
			Text  string `json:"text"`
			Agent string `json:"agent"`
		}
		if err = decode(&p); err == nil {
			err = b.Post(p.Text, p.Agent)
		}
	case actionFleetFocus:
		var p struct {
			Agent string `json:"agent"`
		}
		if err = decode(&p); err == nil {
			if strings.TrimSpace(p.Agent) == "" {
				err = b.Back()
			} else {
				result, err = b.OpenAgent(p.Agent)
			}
		}
	case actionAgentSpawn:
		var p FleetSpawnRequest
		if err = decode(&p); err == nil {
			result, err = b.Spawn(p)
		}
	case actionAgentClose:
		var p struct {
			Agent string `json:"agent"`
			Force bool   `json:"force"`
		}
		if err = decode(&p); err == nil {
			err = b.Close(p.Agent, p.Force)
		}
	case actionSessionSearch:
		var p struct {
			Query     string `json:"query"`
			Workspace string `json:"workspace"`
			Limit     int    `json:"limit"`
		}
		if err = decode(&p); err == nil {
			result = b.SearchSessions(p.Query, p.Workspace, p.Limit)
		}
	case actionBoardAction:
		var p FleetBoardAction
		if err = decode(&p); err == nil {
			result, err = b.BoardAction(p)
		}
	case actionCatchUp:
		var p struct {
			Agent      string `json:"agent"`
			Prompt     string `json:"prompt"`
			RoomPrompt string `json:"room_prompt"`
		}
		if err = decode(&p); err == nil {
			err = b.CatchUp(p.Agent, p.Prompt, p.RoomPrompt)
		}
	case actionRoomMode:
		var p struct {
			On   bool   `json:"on"`
			Name string `json:"name"`
		}
		if err = decode(&p); err == nil {
			err = b.RoomMode(p.On, p.Name)
		}
	case actionCommand:
		var p struct {
			Text string `json:"text"`
		}
		if err = decode(&p); err == nil {
			var openHome bool
			openHome, err = b.Command(p.Text)
			if err == nil {
				result = map[string]interface{}{"open_home": openHome}
			}
		}
	default:
		return "", fmt.Errorf("fleet: unknown action %q", action)
	}
	if err != nil {
		return "", err
	}
	return ack(result)
}

// desktopStreamToProvider maps a desktop stream event (the ChatBridge's
// OnStreamEvent form) to the provider event the fleet ring keeps, so the
// home agent's transcript reaches the clients as agent_text frames. The
// kinds a transcript does not show are not mapped.
func desktopStreamToProvider(eventType string, data json.RawMessage) (provider.StreamEvent, bool) {
	var m map[string]interface{}
	if len(data) > 0 && json.Unmarshal(data, &m) != nil {
		m = nil
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := m[k].(string); ok && v != "" {
				return v
			}
		}
		return ""
	}
	switch eventType {
	case "text":
		return provider.StreamEvent{Type: provider.StreamEventText, Text: str("content")}, true
	case "reasoning":
		return provider.StreamEvent{Type: provider.StreamEventReasoning, Text: str("content")}, true
	case "tool_call_chunk":
		return provider.StreamEvent{Type: provider.StreamEventToolCallChunk,
			Tool: provider.ToolCallDelta{ID: str("id", "tool_id"), Name: str("name")}}, true
	case "tool_call_done":
		args, _ := json.Marshal(str("arguments"))
		return provider.StreamEvent{Type: provider.StreamEventToolCallDone,
			Tool: provider.ToolCallDelta{ID: str("id", "tool_id"), Name: str("name"), Arguments: args}}, true
	case "tool_result":
		return provider.StreamEvent{Type: provider.StreamEventToolResult,
			Tool:    provider.ToolCallDelta{ID: str("id", "tool_id"), Name: str("name")},
			Result:  str("result"),
			IsError: m["isError"] == true}, true
	}
	return provider.StreamEvent{}, false
}

// RecordStream feeds one desktop stream event of the home agent into its
// ring (the agent_text frames follow).
func (b *AgentBridge) RecordStream(eventType string, data json.RawMessage) {
	f, ok := b.Source().(*peers.Fleet)
	if !ok {
		return
	}
	ev, mapped := desktopStreamToProvider(eventType, data)
	if !mapped {
		return
	}
	f.RecordStream(homeAgentName, ev)
}

// SetHomeWorking marks the home agent working / idle between its turns.
func (b *AgentBridge) SetHomeWorking(working bool) {
	if f, ok := b.Source().(*peers.Fleet); ok {
		f.SetStatus(homeAgentName, working)
	}
}

// SetHomeApprovals records how many approvals wait on the home agent.
func (b *AgentBridge) SetHomeApprovals(n int) {
	if f, ok := b.Source().(*peers.Fleet); ok {
		f.SetApprovals(homeAgentName, n)
	}
}

// notifyTitle is the title of the home agent's notifications: its name once
// the fleet has other members ("GGCode · home"), plain "GGCode" while it is
// the only agent - the single-agent experience is unchanged.
func (a *App) notifyTitle() string { return a.fleet.notifyTitle() }

func (b *AgentBridge) notifyTitle() string {
	src := b.Source()
	if src == nil || len(src.Agents()) < 2 {
		return "GGCode"
	}
	return "GGCode · " + homeAgentName
}
