package webui

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// Console actions of the fleet (peer-agents tasks.md #20, US10): what the
// WebUI's Room / Board / agent views send on the chat socket next to
// room_post and fleet_focus. Every action names the agent it addresses; the
// answer is {"type":"fleet_ack","action":...} or {"type":"error","action":...,
// "agent":...,"error":...} carrying the fleet's / Board's error verbatim.
//
//	{"type":"agent_spawn","role":"reviewer","charter"?,"workspace"?,"model"?,"session_id"?}
//	    -> fleet_ack{action,agent,workspace,session_id}  (built off the read
//	       loop: a runtime takes seconds; the agent_spawn frame follows)
//	{"type":"agent_close","agent":"reviewer","force"?}   -> fleet_ack{action,agent,pending}
//	{"type":"agent_focus","agent":"name"|"room"}         -> fleet_ack{action:"fleet_focus",agent}
//	{"type":"session_search","query"?,"workspace"?,"limit"?,"request_id"?}
//	    -> {"type":"session_search_result","sessions":[{session_id,title,workspace,
//	        updated,snippet}],"count":n,"request_id"?}
//	{"type":"board_action","op":"accept"|"reopen"|"reassign"|"drop_plan"|"delegate",
//	 "plan_id","task_id"?,"note"?,"owner"?,"rev"?}     -> fleet_ack{action,op,plan_id,task_id,rev}
//	{"type":"catch_up","agent"?}                       -> fleet_ack{action,agent?,asked:[...]}
//
// A user_message with an "agent" field (the agent view's composer) goes to
// that agent through the fleet's Direct path, and an interaction_response
// echoes the "agent" of the card it answers.
//
// Every capability is optional: it is discovered by type assertion on the
// FleetSource (*peers.Fleet has all of them), so a host without a fleet, or a
// double with only the base face, answers "not available" instead of failing.

// Console action names (client -> host) and the one host -> client answer
// that is not an ack.
const (
	wsActAgentSpawn       = "agent_spawn"
	wsActAgentClose       = "agent_close"
	wsActAgentFocus       = "agent_focus"
	wsActSessionSearch    = "session_search"
	wsActBoardAction      = "board_action"
	wsActCatchUp          = "catch_up"
	wsActRoomMode         = "room_mode"
	wsSessionSearchResult = "session_search_result"
)

// fleetActionTypes is the set of message types handleFleetAction answers.
var fleetActionTypes = map[string]bool{
	tunnel.CmdRoomPost:   true,
	tunnel.CmdFleetFocus: true,
	wsActAgentSpawn:      true,
	wsActAgentClose:      true,
	wsActAgentFocus:      true,
	wsActSessionSearch:   true,
	wsActBoardAction:     true,
	wsActCatchUp:         true,
	wsActRoomMode:        true,
}

// FleetRoster is the read face of the roster: the agents in roster order and
// a consistent copy of one agent's announced fields (Status / Unread /
// Approvals are written under the fleet lock - never read them off the live
// *peers.Agent). *peers.Fleet implements it.
type FleetRoster interface {
	Agents() []*peers.Agent
	AgentInfo(name string) (peers.AgentInfo, bool)
}

// FleetSpawner is the spawn face of a fleet: SpawnBuilt (spec settled by the
// host: default worktree, session-bound workspace), the Room host that exists
// once two or more agents do, and the host workspace the picker offers as the
// default. *peers.Fleet implements it.
type FleetSpawner interface {
	FleetRoster
	HostWorkspace() string
	SpawnBuilt(spec peers.AgentSpec, model string) (*peers.Agent, error)
	EnsureHost() (*peers.Agent, error)
}

// FleetCloser closes agents: a working agent is only closed by its spawner,
// the human or with force; otherwise the fleet asks it in the Room and
// returns pending. *peers.Fleet implements it.
type FleetCloser interface {
	Close(name, by string, force bool) (bool, error)
}

// FleetBoard is the shared Board face: the Board and the announcement the
// plan_* / task_* tools call after every mutation (board_update, "change").
// *peers.Fleet implements it.
type FleetBoard interface {
	Board() *peers.Board
	BoardChanged()
}

// FleetDirector delivers a prompt straight to one agent without the Room (the
// /agent <name> command): the agent view's composer and catch-up use it.
// *peers.Fleet implements it.
type FleetDirector interface {
	FleetRoster
	Direct(name, text string) error
}

// FleetFocusReader is the focus face (*peers.Fleet.Focus).
type FleetFocusReader interface {
	Focus() string
}

// SessionLister is the read-only view of the session store session_search
// needs (the same face internal/tool's SessionSearchTool uses). *session.JSONLStore
// satisfies it.
type SessionLister interface {
	// List is the global index: every persisted session of every workspace.
	List() ([]*session.Session, error)
	// SearchSessions returns the transcript hits of a query, newest first.
	SearchSessions(query string, maxResults int) ([]session.SearchResult, error)
	// RecentMessages is the tail of a session's messages (for the snippet).
	RecentMessages(id string, n int) []session.RecentMessage
}

var _ SessionLister = (*session.JSONLStore)(nil)

// SetSessionLister installs the session source of the spawn picker's
// session_search (the host's *session.JSONLStore). nil falls back to the
// server's session store (SetSessionStore) when it is a JSONLStore; without
// either the action answers that the search is unavailable.
func (s *Server) SetSessionLister(lister SessionLister) {
	h := s.fleet()
	h.mu.Lock()
	h.lister = lister
	h.mu.Unlock()
}

// fleetSessionLister resolves the session_search source: the injected lister,
// else the server's session store when it can search.
func (s *Server) fleetSessionLister() SessionLister {
	h := s.fleet()
	h.mu.Lock()
	lister := h.lister
	h.mu.Unlock()
	if lister != nil {
		return lister
	}
	if js, ok := s.sessionStore.(SessionLister); ok {
		return js
	}
	return nil
}

// handleFleetConsoleAction dispatches the console actions (#20); the answer
// is always sent. The return value is false for a type that is not one of
// them (the caller then treats the message as something else).
func (s *Server) handleFleetConsoleAction(src FleetSource, typ string, msgBytes []byte, send func(interface{})) bool {
	switch typ {
	case wsActAgentSpawn:
		s.fleetSpawn(src, msgBytes, send)
	case wsActAgentClose:
		s.fleetClose(src, msgBytes, send)
	case wsActSessionSearch:
		s.fleetSessionSearch(msgBytes, send)
	case wsActBoardAction:
		s.fleetBoardAction(src, msgBytes, send)
	case wsActCatchUp:
		s.fleetCatchUp(src, msgBytes, send)
	case wsActRoomMode:
		s.fleetRoomMode(src, msgBytes, send)
	default:
		return false
	}
	return true
}

// ---------------------------------------------------------------------------

// FleetRoomController switches Room mode and names the Room - the WebUI's
// Room mode switch, close and rename. *peers.Fleet.
type FleetRoomController interface {
	StartRoom() (*peers.Agent, error)
	CloseRoom() error
	SetRoomName(name string) error
	RoomOn() bool
}

// fleetRoomMode applies the room_mode action (the TUI's /room, /room close
// and /room setname): on turns Room mode on (a no-op when on) or off (the
// Room closes and its persisted state goes - only when it is on), name
// renames the Room. The room_meta event that follows reaches every client;
// the ack carries what was done in its note.
func (s *Server) fleetRoomMode(src FleetSource, msgBytes []byte, send func(interface{})) {
	var act tunnel.RoomModeActionData
	if err := json.Unmarshal(msgBytes, &act); err != nil {
		send(fleetErrorFrame(wsActRoomMode, "", "invalid room_mode action"))
		return
	}
	if act.On == nil && strings.TrimSpace(act.Name) == "" {
		send(fleetErrorFrame(wsActRoomMode, "", "room_mode needs on or name"))
		return
	}
	ctrl, ok := src.(FleetRoomController)
	if !ok {
		send(fleetErrorFrame(wsActRoomMode, "", "room mode not available"))
		return
	}
	note := ""
	if act.On != nil {
		switch {
		case *act.On && !ctrl.RoomOn():
			if _, err := ctrl.StartRoom(); err != nil {
				send(fleetErrorFrame(wsActRoomMode, "", err.Error()))
				return
			}
			note = "room mode on"
		case *act.On:
			note = "room mode on"
		case ctrl.RoomOn():
			if err := ctrl.CloseRoom(); err != nil {
				send(fleetErrorFrame(wsActRoomMode, "", err.Error()))
				return
			}
			note = "room closed"
		default:
			note = "room mode is off"
		}
	}
	if name := strings.TrimSpace(act.Name); name != "" {
		if err := ctrl.SetRoomName(name); err != nil {
			send(fleetErrorFrame(wsActRoomMode, "", err.Error()))
			return
		}
		note = strings.TrimSpace(note + " named " + name)
	}
	send(map[string]interface{}{"type": wsFleetAck, "action": wsActRoomMode, "note": note})
}

// ---------------------------------------------------------------------------
// agent_spawn

// fleetSpawnAction is the agent_spawn action: the role names the agent (the
// TUI's /agent spawn <role>); the rest settles the spec the host resolves.
type fleetSpawnAction struct {
	Role      string `json:"role"`
	Charter   string `json:"charter"`
	Workspace string `json:"workspace"`
	Model     string `json:"model"`
	SessionID string `json:"session_id"`
}

// fleetSpawn spawns an agent as the human would from the TUI: the role is the
// name, the roster rules apply (an invalid name, an existing agent) and the
// fleet's / host's errors travel verbatim. Building the runtime takes seconds
// (config, provider, MCP servers, session), so it runs off the read loop and
// the ack follows when the agent is in the roster.
func (s *Server) fleetSpawn(src FleetSource, msgBytes []byte, send func(interface{})) {
	spawner, ok := src.(FleetSpawner)
	if !ok {
		send(fleetErrorFrame(wsActAgentSpawn, "", "agent spawn not available"))
		return
	}
	var act fleetSpawnAction
	if err := json.Unmarshal(msgBytes, &act); err != nil {
		send(fleetErrorFrame(wsActAgentSpawn, "", "invalid agent_spawn action"))
		return
	}
	role := strings.TrimSpace(act.Role)
	if role == "" {
		send(fleetErrorFrame(wsActAgentSpawn, "", "role is required"))
		return
	}
	spec := peers.AgentSpec{Name: role, Role: "main", Workspace: strings.TrimSpace(act.Workspace),
		Model: strings.TrimSpace(act.Model), SessionID: strings.TrimSpace(act.SessionID),
		Charter: strings.TrimSpace(act.Charter), SpawnedBy: peers.Human}
	if err := spec.Validate(); err != nil {
		send(fleetErrorFrame(wsActAgentSpawn, role, err.Error()))
		return
	}
	if _, exists := src.Agent(spec.Name); exists {
		send(fleetErrorFrame(wsActAgentSpawn, spec.Name, fmt.Sprintf("agent %q already exists", spec.Name)))
		return
	}
	safego.Go("webui.fleetSpawn", func() {
		a, err := spawner.SpawnBuilt(spec, spec.Model)
		if err != nil {
			send(fleetErrorFrame(wsActAgentSpawn, spec.Name, err.Error()))
			return
		}
		// The Room host exists once two or more agents do (the TUI's afterSpawn).
		if _, err := spawner.EnsureHost(); err != nil {
			debug.Log("webui", "room host after spawning %q: %v", a.Name, err)
		}
		ack := map[string]interface{}{"type": wsFleetAck, "action": wsActAgentSpawn, "agent": a.Name,
			"workspace": spec.Workspace, "session_id": spec.SessionID}
		if info, ok := spawner.AgentInfo(a.Name); ok {
			// The settled workspace and status off the roster copy (the live
			// Agent is written under the fleet lock); a fresh session the
			// runtime started with travels in the agent_spawn frame.
			ack["workspace"], ack["status"] = info.Workspace, info.Status
		}
		send(ack)
	})
}

// ---------------------------------------------------------------------------
// agent_close

// fleetClose closes an agent as the human (the TUI's /agent close): the home
// agent cannot be closed (the fleet refuses). A working agent is only asked in
// the Room when someone other than the human / its spawner closes it - by the
// human the fleet closes it at once, whatever `force` says - so the WebUI's
// two-step confirm (closeConfirm.ts, P1-2) is the only confirm a working agent
// gets from here; the ack's pending is then always false.
func (s *Server) fleetClose(src FleetSource, msgBytes []byte, send func(interface{})) {
	closer, ok := src.(FleetCloser)
	if !ok {
		send(fleetErrorFrame(wsActAgentClose, "", "agent close not available"))
		return
	}
	var act struct {
		Agent string `json:"agent"`
		Force bool   `json:"force"`
	}
	if err := json.Unmarshal(msgBytes, &act); err != nil {
		send(fleetErrorFrame(wsActAgentClose, "", "invalid agent_close action"))
		return
	}
	agent := strings.TrimSpace(act.Agent)
	if agent == "" {
		send(fleetErrorFrame(wsActAgentClose, "", "agent is required"))
		return
	}
	if _, ok := src.Agent(agent); !ok {
		send(unknownAgentFrame(wsActAgentClose, agent))
		return
	}
	pending, err := closer.Close(agent, peers.Human, act.Force)
	if err != nil {
		send(fleetErrorFrame(wsActAgentClose, agent, err.Error()))
		return
	}
	send(map[string]interface{}{"type": wsFleetAck, "action": wsActAgentClose, "agent": agent, "pending": pending})
}

// ---------------------------------------------------------------------------
// session_search (the spawn picker)

// Bounds of a session_search page (the SessionSearchTool applies the same).
const (
	defaultFleetSessionLimit = 20
	maxFleetSessionLimit     = 100
	fleetSnippetRunes        = 160
	fleetSnippetMessages     = 50
)

// fleetSessionRow is one session of a session_search_result.
type fleetSessionRow struct {
	SessionID string    `json:"session_id"`
	Title     string    `json:"title"`
	Workspace string    `json:"workspace"`
	Updated   time.Time `json:"updated"`
	Snippet   string    `json:"snippet"`
}

// fleetSessionSearch answers the spawn picker: keyword search over the
// persisted sessions of every workspace (title hits first, then transcript
// hits, then recency; `workspace` filters by a path substring). It mirrors
// the SessionSearchTool the agents use, so a human and an agent pick from the
// same list. The search walks every session (and every transcript for a
// keyword) - like fleetSpawn it runs off the socket's read loop, so a slow
// disk never stalls the frames the client is receiving meanwhile (P2).
func (s *Server) fleetSessionSearch(msgBytes []byte, send func(interface{})) {
	var act struct {
		Query     string `json:"query"`
		Workspace string `json:"workspace"`
		Limit     int    `json:"limit"`
		RequestID string `json:"request_id"`
	}
	if err := json.Unmarshal(msgBytes, &act); err != nil {
		send(fleetErrorFrame(wsActSessionSearch, "", "invalid session_search action"))
		return
	}
	safego.Go("webui.fleetSessionSearch", func() {
		lister := s.fleetSessionLister()
		if lister == nil {
			send(fleetErrorFrame(wsActSessionSearch, "", "session search not available"))
			return
		}
		rows, err := searchFleetSessions(lister, act.Query, act.Workspace, act.Limit)
		if err != nil {
			send(fleetErrorFrame(wsActSessionSearch, "", err.Error()))
			return
		}
		res := map[string]interface{}{"type": wsSessionSearchResult, "sessions": rows, "count": len(rows)}
		if act.RequestID != "" {
			res["request_id"] = act.RequestID
		}
		send(res)
	})
}

// searchFleetSessions is the picker's search: every top-level session (child
// runs - branches, sub-agent and teammate runs - are hidden), optionally
// filtered by workspace; with a query only the title hits (all keywords) and
// the transcript hits remain, title hits ranked first, newest first inside a
// tier; without one the most recently updated sessions.
func searchFleetSessions(lister SessionLister, query, workspace string, limit int) ([]fleetSessionRow, error) {
	all, err := lister.List()
	if err != nil {
		return nil, fmt.Errorf("session_search: %w", err)
	}
	if limit <= 0 {
		limit = defaultFleetSessionLimit
	}
	if limit > maxFleetSessionLimit {
		limit = maxFleetSessionLimit
	}
	type candidate struct {
		ses  *session.Session
		tier int
	}
	cands := []candidate{}
	ws := strings.ToLower(strings.TrimSpace(workspace))
	for _, ses := range all {
		if isChildRunSession(ses) {
			continue
		}
		if ws != "" && !strings.Contains(strings.ToLower(ses.Workspace), ws) {
			continue
		}
		cands = append(cands, candidate{ses: ses})
	}
	if q := strings.TrimSpace(query); q != "" {
		keywords := strings.Fields(strings.ToLower(q))
		transcript := map[string]bool{}
		hits, err := lister.SearchSessions(q, 0)
		if err != nil {
			return nil, fmt.Errorf("session_search: %w", err)
		}
		for _, h := range hits {
			transcript[h.SessionID] = true
		}
		kept := cands[:0]
		for _, c := range cands {
			title := strings.ToLower(c.ses.Title)
			titleHit := true
			for _, k := range keywords {
				if !strings.Contains(title, k) {
					titleHit = false
					break
				}
			}
			switch {
			case titleHit:
				c.tier = 0
			case transcript[c.ses.ID]:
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
		return cands[i].ses.UpdatedAt.After(cands[j].ses.UpdatedAt)
	})
	rows := make([]fleetSessionRow, 0, len(cands))
	for _, c := range cands {
		if len(rows) >= limit {
			break
		}
		rows = append(rows, fleetSessionRow{SessionID: c.ses.ID, Title: c.ses.Title, Workspace: c.ses.Workspace,
			Updated: c.ses.UpdatedAt, Snippet: firstUserSnippet(lister, c.ses.ID)})
	}
	return rows, nil
}

// isChildRunSession reports whether ses is a branch child or a sub-agent /
// teammate run rather than a top-level session: never offered as a main
// agent's session (the store's List already hides teammate journals; repeated
// here so the picker holds with any SessionLister).
func isChildRunSession(ses *session.Session) bool {
	if ses == nil {
		return true
	}
	if strings.TrimSpace(ses.ParentSessionID) != "" {
		return true
	}
	return strings.Contains(ses.ID, "-tm-") || strings.HasPrefix(ses.ID, "sa-")
}

// firstUserSnippet is the first user prompt among the session's recent
// messages as one line of at most 160 runes, or "".
func firstUserSnippet(lister SessionLister, id string) string {
	for _, m := range lister.RecentMessages(id, fleetSnippetMessages) {
		if m.Role != "user" {
			continue
		}
		return truncateOneLine(m.Content, fleetSnippetRunes)
	}
	return ""
}

func truncateOneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:max])) + "..."
}

// ---------------------------------------------------------------------------
// board_action (the human's Board actions)

// fleetBoardActionData is the board_action action: the op, the plan, the task
// (accept / reopen / reassign), the human's note (reopen), the new owner
// (reassign) and the optional revision for compare-and-swap (the digest's
// rev; 0 = the plan's current revision).
type fleetBoardActionData struct {
	Op     string `json:"op"`
	PlanID string `json:"plan_id"`
	TaskID string `json:"task_id"`
	Note   string `json:"note"`
	Owner  string `json:"owner"`
	Rev    int    `json:"rev"`
}

// boardOps are the human's Board actions of the TUI's Board panel.
var boardOps = map[string]bool{"accept": true, "reopen": true, "reassign": true, "drop_plan": true, "delegate": true}

// fleetBoardAction applies a human Board action as the TUI's Board panel does
// (human = peers.Human; the Board refuses an agent that is not the delegated
// coordinator, so only the human's actions are offered here): accept and
// reopen (with the note) a delivered task, reassign a task to another agent
// (woken with a Room mention), drop a plan, delegate a plan's acceptance to
// its coordinator. Every mutation is announced (board_update, "change") and
// the ack carries the plan's new revision.
func (s *Server) fleetBoardAction(src FleetSource, msgBytes []byte, send func(interface{})) {
	fb, ok := src.(FleetBoard)
	if !ok || fb.Board() == nil {
		send(fleetErrorFrame(wsActBoardAction, "", "board not available"))
		return
	}
	var act fleetBoardActionData
	if err := json.Unmarshal(msgBytes, &act); err != nil {
		send(fleetErrorFrame(wsActBoardAction, "", "invalid board_action action"))
		return
	}
	if !boardOps[act.Op] {
		send(fleetErrorFrame(wsActBoardAction, "", fmt.Sprintf("unknown board op %q (accept, reopen, reassign, drop_plan, delegate)", act.Op)))
		return
	}
	planID := strings.TrimSpace(act.PlanID)
	if planID == "" {
		send(fleetErrorFrame(wsActBoardAction, "", "plan_id is required"))
		return
	}
	board := fb.Board()
	plan, err := board.Plan(planID)
	if err != nil {
		send(fleetErrorFrame(wsActBoardAction, "", err.Error()))
		return
	}
	rev := plan.Rev
	if act.Rev > 0 {
		rev = act.Rev
	}
	taskID := strings.TrimSpace(act.TaskID)
	switch act.Op {
	case "accept", "reopen":
		if taskID == "" {
			send(fleetErrorFrame(wsActBoardAction, "", "task_id is required"))
			return
		}
		if act.Op == "accept" {
			_, err = board.AcceptTask(planID, rev, taskID, peers.Human, strings.TrimSpace(act.Note))
		} else {
			_, err = board.ReopenTask(planID, rev, taskID, peers.Human, strings.TrimSpace(act.Note))
		}
	case "reassign":
		// The browser may name the new owner by its seat id (the id it shows):
		// the Board keeps the roster name, the wake row shows the id.
		owner := peers.ResolveSeatFrom(src, strings.TrimSpace(act.Owner))
		if taskID == "" || owner == "" {
			send(fleetErrorFrame(wsActBoardAction, "", "task_id and owner are required"))
			return
		}
		if _, ok := src.Agent(owner); !ok {
			send(unknownAgentFrame(wsActBoardAction, owner))
			return
		}
		var title string
		var deps []string
		for _, t := range plan.Tasks {
			if t.ID == taskID {
				title, deps = t.Title, t.DependsOn
			}
		}
		if _, _, err = board.AssignTask(planID, rev, taskID, title, owner, deps); err == nil {
			// Wake the new owner with a Room mention, as the TUI does. Bilingual
			// (P2): the Room is read by agents of any language and by the human.
			seat := peers.SeatIDFrom(src, owner)
			if _, sayErr := src.HumanSay(fmt.Sprintf("@%s task %s reassigned to you / 任务 %s 改派给你（plan %s）", seat, title, title, plan.Subject)); sayErr != nil {
				debug.Log("webui", "board reassign mention for %s: %v", owner, sayErr)
			}
		}
	case "drop_plan":
		_, err = board.DropPlan(planID, rev)
	case "delegate":
		_, err = board.SetAcceptance(planID, rev, peers.AcceptByCoordinator)
	}
	if err != nil {
		send(fleetErrorFrame(wsActBoardAction, "", err.Error()))
		return
	}
	fb.BoardChanged()
	send(map[string]interface{}{"type": wsFleetAck, "action": wsActBoardAction, "op": act.Op, "plan_id": planID,
		"task_id": taskID, "rev": rev + 1})
}

// ---------------------------------------------------------------------------
// catch_up

// The catch-up prompts of the TUI (ui.catchUp): the Room host summarizes the
// fleet when it exists, otherwise every agent reports in three lines; an
// addressed catch-up asks that agent only.
const (
	fleetCatchUpRoomPrompt  = "请根据 Room 最近的内容给出当前进展摘要（谁在做什么、有什么阻塞），并 @ 合适的 agent 继续推进。"
	fleetCatchUpAgentPrompt = "请用 3 行以内汇报你当前的进展和阻塞。"
)

// fleetCatchUp asks for a progress digest (the TUI's "c" on an agent).
func (s *Server) fleetCatchUp(src FleetSource, msgBytes []byte, send func(interface{})) {
	director, ok := src.(FleetDirector)
	if !ok {
		send(fleetErrorFrame(wsActCatchUp, "", "catch up not available"))
		return
	}
	var act struct {
		Agent string `json:"agent"`
	}
	if err := json.Unmarshal(msgBytes, &act); err != nil {
		send(fleetErrorFrame(wsActCatchUp, "", "invalid catch_up action"))
		return
	}
	agent := strings.TrimSpace(act.Agent)
	if agent != "" {
		if _, ok := src.Agent(agent); !ok {
			send(unknownAgentFrame(wsActCatchUp, agent))
			return
		}
		if err := director.Direct(agent, fleetCatchUpAgentPrompt); err != nil {
			send(fleetErrorFrame(wsActCatchUp, agent, err.Error()))
			return
		}
		send(map[string]interface{}{"type": wsFleetAck, "action": wsActCatchUp, "agent": agent, "asked": []string{agent}})
		return
	}
	if info, ok := director.AgentInfo(peers.NameRoom); ok && info.Status != peers.StatusFailed {
		if err := director.Direct(peers.NameRoom, fleetCatchUpRoomPrompt); err != nil {
			send(fleetErrorFrame(wsActCatchUp, peers.NameRoom, err.Error()))
			return
		}
		send(map[string]interface{}{"type": wsFleetAck, "action": wsActCatchUp, "agent": peers.NameRoom, "asked": []string{peers.NameRoom}})
		return
	}
	asked := []string{}
	for _, a := range director.Agents() {
		if a.IsRoom() {
			continue
		}
		if err := director.Direct(a.Name, fleetCatchUpAgentPrompt); err != nil {
			debug.Log("webui", "catch up %s: %v", a.Name, err)
			continue
		}
		asked = append(asked, a.Name)
	}
	send(map[string]interface{}{"type": wsFleetAck, "action": wsActCatchUp, "asked": asked})
}

// ---------------------------------------------------------------------------
// per-agent prompts

// fleetPrompt delivers a prompt to one agent (a user_message with an agent,
// the agent view's composer) through the fleet's Direct path - the /agent
// <name> command: verbatim, not posted in the Room. An unknown agent, and a
// host whose fleet cannot take direct prompts, are refused.
func (s *Server) fleetPrompt(agent, text string) error {
	src := s.fleetSource()
	if src == nil {
		return errors.New("fleet not available")
	}
	director, ok := src.(FleetDirector)
	if !ok {
		return fmt.Errorf("prompts to agent %q are not available on this host", agent)
	}
	if _, ok := src.Agent(agent); !ok {
		return fmt.Errorf("unknown agent %q", agent)
	}
	return director.Direct(agent, text)
}

// ---------------------------------------------------------------------------
// on-demand loads: GET /api/fleet and /api/fleet/board

// handleFleetSnapshot answers GET /api/fleet with what the connect-time
// replay also carries: the roster (AgentInfo copies), the focus, the cursor
// and the host workspace - for a client that wants the state without parsing
// frames. No source -> {"available":false}.
func (s *Server) handleFleetSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	src := s.fleetSource()
	if src == nil {
		writeJSON(w, map[string]interface{}{"available": false, "agents": []peers.AgentInfo{}})
		return
	}
	out := map[string]interface{}{"available": true, "agents": []peers.AgentInfo{}, "focus": "",
		"cursor": src.Cursor().String()}
	if roster, ok := src.(FleetRoster); ok {
		agents := []peers.AgentInfo{}
		for _, a := range roster.Agents() {
			if info, ok := roster.AgentInfo(a.Name); ok {
				agents = append(agents, info)
			}
		}
		out["agents"] = agents
	}
	if spawner, ok := src.(FleetSpawner); ok {
		out["host_workspace"] = spawner.HostWorkspace()
	}
	if f, ok := src.(FleetFocusReader); ok {
		out["focus"] = f.Focus()
	}
	writeJSON(w, out)
}

// handleFleetBoard answers GET /api/fleet/board with the full plans (tasks
// included): the board_update frames carry task counts only, so the Board
// view loads the detail here on every board_update. No fleet / board -> 404.
func (s *Server) handleFleetBoard(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	src := s.fleetSource()
	if src == nil {
		writeError(w, http.StatusNotFound, "fleet not available")
		return
	}
	fb, ok := src.(FleetBoard)
	if !ok || fb.Board() == nil {
		writeError(w, http.StatusNotFound, "board not available")
		return
	}
	// Owners and coordinators show as their seat ids (what humans and models
	// read for them, seat ids); the Board keeps the roster names, and the
	// reassign action resolves whichever the browser sends back.
	plans := fb.Board().Plans()
	for i := range plans {
		plans[i].Coordinator = peers.SeatIDFrom(src, plans[i].Coordinator)
		tasks := append([]peers.Task(nil), plans[i].Tasks...)
		for j := range tasks {
			tasks[j].Owner = peers.SeatIDFrom(src, tasks[j].Owner)
			tasks[j].ReassignedFrom = peers.SeatIDFrom(src, tasks[j].ReassignedFrom)
		}
		plans[i].Tasks = tasks
	}
	writeJSON(w, map[string]interface{}{"plans": plans})
}
