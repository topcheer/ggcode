package tui2

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/widgets"
)

// agentIsActive reports whether an agent is still working: not finished and
// not parked at idle/shutdown (teammates sit idle between board tasks).
func agentIsActive(st *AgentState) bool {
	if st == nil || st.Done {
		return false
	}
	switch st.Status {
	case "idle", "shutdown":
		return false
	}
	return true
}

// activeAgentCount counts agents that are still working right now.
func (s *Shell) activeAgentCount() int {
	n := 0
	for _, id := range s.agentOrder {
		if agentIsActive(s.agents[id]) {
			n++
		}
	}
	return n
}

// AgentState tracks the live state of one subagent or swarm teammate for the
// transcript and the live Agents/teams panel.
type AgentState struct {
	ID          string
	Name        string
	Kind        string
	TeamID      string
	TeamName    string
	Status      string
	CurrentTool string
	Text        string
	Reasoning   string
	Result      string
	StreamKind  string
	IsError     bool
	Done        bool
	Expanded    bool
	Updated     time.Time
	// StartedAt is stamped when the agent is first seen; Duration freezes at
	// Done. Together they drive the elapsed column in the sidebar SubAgents
	// section and the full-screen view header (unknown timing renders empty).
	StartedAt time.Time
	Duration  time.Duration
}

// AgentUpdate is an incremental update pushed by the subagent or swarm
// runtime (text/reasoning deltas, tool changes, lifecycle, completion).
type AgentUpdate struct {
	ID          string
	Name        string
	Kind        string
	TeamID      string
	TeamName    string
	Status      string
	CurrentTool string
	StreamKind  string
	Text        string
	Result      string
	IsError     bool
	Done        bool
}

const maxAgentStreamRunes = 16000

// agentTeamLabel returns how an agent's team is named in item descriptions:
// the human-readable team name when known, else the opaque team id.
func agentTeamLabel(st *AgentState) string {
	if st == nil {
		return ""
	}
	if name := strings.TrimSpace(st.TeamName); name != "" {
		return name
	}
	return st.TeamID
}

// recordTeamName remembers teamID's human-readable name. Names learned from
// any source (swarm event, team_create/team_restore result) serve every label
// of that team, including teammates whose own update carried no name.
func (s *Shell) recordTeamName(teamID, name string) {
	teamID = strings.TrimSpace(teamID)
	name = strings.TrimSpace(name)
	if s == nil || teamID == "" || name == "" {
		return
	}
	if s.teamNames == nil {
		s.teamNames = map[string]string{}
	}
	s.teamNames[teamID] = name
}

// teamLabel is the display name of a team: its human-readable name when any
// teammate update or team tool result revealed it, else the team id (the
// pre-existing behaviour).
func (s *Shell) teamLabel(teamID string) string {
	if s == nil {
		return teamID
	}
	if name := strings.TrimSpace(s.teamNames[teamID]); name != "" {
		return name
	}
	for _, id := range s.agentOrder {
		st := s.agents[id]
		if st != nil && st.TeamID == teamID && strings.TrimSpace(st.TeamName) != "" {
			return st.TeamName
		}
	}
	return teamID
}

// captureTeamName learns a team's name from a team_create / team_restore tool
// result (both return the TeamSnapshot JSON: {"ID":"team-1a2b3c","Name":
// "docs-overhaul",...}). Those tools are hidden from the transcript, so this
// is the only TUI-side moment the name is visible before the first swarm event.
func (s *Shell) captureTeamName(toolName, result string) {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "team_create", "team_restore":
	default:
		return
	}
	var snap struct {
		ID   string
		Name string
	}
	if err := json.Unmarshal([]byte(result), &snap); err != nil {
		return
	}
	s.recordTeamName(snap.ID, snap.Name)
}

// maxTrackedTerminalAgents bounds how many finished agent records the UI map
// keeps (workstream 5a). The manager already bounds its own terminal records;
// without a UI-side cap every spawn of a long session would also keep an
// AgentState + Entry alive forever. Only Done agents are pruned - a running
// agent is never dropped, and manager records (wait_agent/list_agents) are
// untouched.
const maxTrackedTerminalAgents = 50

func trimAgentStream(s string) string {
	r := []rune(s)
	if len(r) <= maxAgentStreamRunes {
		return s
	}
	return string(r[len(r)-maxAgentStreamRunes:])
}

// subagentBodyText returns the transcript body for a subagent/teammate entry.
func subagentBodyText(st AgentState) string {
	var b strings.Builder
	if strings.TrimSpace(st.Text) != "" {
		b.WriteString(st.Text)
	}
	if st.Done && strings.TrimSpace(st.Result) != "" {
		res := strings.TrimSpace(st.Result)
		if !strings.Contains(b.String(), res) {
			if b.Len() > 0 {
				b.WriteString("\n\n---\n\n")
			}
			b.WriteString(res)
		}
	}
	if strings.TrimSpace(b.String()) == "" && strings.TrimSpace(st.Reasoning) != "" {
		b.WriteString(st.Reasoning)
	}
	return b.String()
}

func copyAgentState(st *AgentState) AgentState {
	if st == nil {
		return AgentState{}
	}
	return *st
}

// HandleAgentUpdate merges an incremental subagent/teammate update and
// refreshes the surfaces that show agents: the sidebar SubAgents section, an
// open full-screen view, the live Agents panels and the status strip. It no
// longer adds a main-transcript row (see agent_sidebar.go).
func (s *Shell) HandleAgentUpdate(up AgentUpdate) {
	if s == nil {
		return
	}
	s.ui(func() { s.applyAgentUpdate(up) })
}

func (s *Shell) applyAgentUpdate(up AgentUpdate) {
	id := strings.TrimSpace(up.ID)
	if id == "" {
		id = strings.TrimSpace(up.Name)
	}
	if id == "" {
		id = "agent"
	}
	if s.agents == nil {
		s.agents = map[string]*AgentState{}
	}
	if s.agentEntries == nil {
		s.agentEntries = map[string]*Entry{}
	}
	st := s.agents[id]
	if st == nil {
		st = &AgentState{ID: id, Kind: "subagent", StartedAt: time.Now()}
		s.agents[id] = st
		s.agentOrder = append(s.agentOrder, id)
	}
	if up.Name != "" {
		st.Name = up.Name
	}
	if up.Kind != "" {
		st.Kind = up.Kind
	}
	if st.Kind == "" {
		st.Kind = "subagent"
	}
	if up.TeamID != "" {
		st.TeamID = up.TeamID
	}
	if up.TeamName != "" {
		st.TeamName = up.TeamName
		s.recordTeamName(st.TeamID, up.TeamName)
	} else if st.TeamName == "" {
		// The update carried no name (e.g. a stream batcher re-emit) but a
		// sibling teammate or team_create already revealed it: reuse it so
		// every member of the team shows the same label.
		st.TeamName = s.teamNames[st.TeamID]
	}
	// Teammates are persistent: a live update for one the UI had parked as
	// finished (a task result marked it done under the old host mapping, a
	// shutdown, a restore) means it is back, and the new task starts its own
	// clock with a clean error flag.
	// A shutdown is terminal: the stream batcher's trailing text after
	// teammate_shutdown (<=500 ms old) must not revive the teammate (#6334);
	// a restore arrives as a fresh Done=false state and is unaffected.
	if st.Kind == "teammate" && st.Done && !up.Done && st.Status != "shutdown" {
		st.Done = false
		st.IsError = false
		st.Duration = 0
		st.StartedAt = time.Now()
		st.CurrentTool = ""
	}
	// The shutdown is sticky: once parked by teammate_shutdown, a live-looking
	// update (a late stream event the batcher still delivered) changes nothing
	// - not the status, not the stream, not the error flag - so a second late
	// event cannot revive the teammate either (#6334 hardening). A restore
	// arrives as a fresh Done=false state and never reaches this.
	if st.Kind == "teammate" && st.Done && !up.Done && st.Status == "shutdown" {
		return
	}
	if up.CurrentTool != "" {
		st.CurrentTool = up.CurrentTool
	}
	prevStatus := st.Status
	if up.Status != "" {
		st.Status = up.Status
	} else if !st.Done && st.Status == "" {
		st.Status = "working"
	}
	if st.Kind == "teammate" && !st.Done {
		switch {
		case st.Status == "idle" && prevStatus != "" && prevStatus != "idle" && !st.StartedAt.IsZero():
			// Parked after a task: remember the task's duration for the status
			// card and let the elapsed column count the idle time.
			st.Duration = toolDurationSince(st.StartedAt, time.Now())
			st.StartedAt = time.Now()
			st.CurrentTool = ""
		case st.Status != "idle" && prevStatus == "idle":
			// Back to work: the new task starts its own clock.
			st.Duration = 0
			st.StartedAt = time.Now()
		}
	}
	if up.StreamKind != "" {
		st.StreamKind = up.StreamKind
	}
	if up.Text != "" {
		if strings.EqualFold(up.StreamKind, "reasoning") {
			st.Reasoning = trimAgentStream(st.Reasoning + up.Text)
		} else {
			st.Text = trimAgentStream(st.Text + up.Text)
		}
	}
	if up.Done {
		st.Done = true
		st.CurrentTool = ""
		if st.Duration == 0 {
			st.Duration = toolDurationSince(st.StartedAt, time.Now())
		}
		if up.IsError {
			st.Status = "failed"
		} else if st.Status == "" || st.Status == "working" || st.Status == "streaming" || st.Status == "running" {
			st.Status = "done"
		}
		st.IsError = up.IsError
		if up.Result != "" {
			st.Result = up.Result
		}
	} else if st.Kind == "teammate" {
		// A live teammate update (the next task) replaces the previous task's
		// error flag instead of latching it for the teammate's lifetime; a
		// task result is kept while the teammate parks at idle.
		st.IsError = up.IsError
		if up.Result != "" {
			st.Result = up.Result
		}
	} else if up.IsError {
		st.IsError = true
	}
	st.Updated = time.Now()

	label := st.Name
	if label == "" {
		label = st.ID
	}
	// Agent progress no longer renders as a main-transcript row: the sidebar
	// SubAgents section lists every agent and the full-screen view shows its
	// conversation. The EntrySubagent record stays (in agentEntries, not in
	// s.entries) so export, find and /info keep including agent output.
	entry := s.agentEntries[id]
	if entry == nil {
		entry = &Entry{
			Kind:  EntrySubagent,
			Agent: copyAgentState(st),
			Done:  st.Done,
		}
		s.agentEntries[id] = entry
		s.currentAssistant = nil
		s.endReasoning(time.Now())
		s.SetStatus(fmt.Sprintf("Agent %s %s", label, statusWord(st)))
	} else {
		entry.Agent = copyAgentState(st)
		entry.Done = st.Done
		if st.Done {
			if st.IsError {
				s.SetStatus(fmt.Sprintf(s.trUI("Agent failed: %s"), label))
			} else {
				s.SetStatus(fmt.Sprintf(s.trUI("Agent completed: %s"), label))
			}
		} else if st.CurrentTool != "" {
			s.SetStatus("Agent " + label + " \u00b7 " + st.CurrentTool + "\u2026")
		} else {
			s.SetStatus("Agent " + label + " streaming\u2026")
		}
	}
	s.refreshAgentViewFor(id)
	s.refreshAgentPanels()
	s.pruneTerminalAgents()
}

// pruneTerminalAgents caps the number of finished subagents kept in the UI maps.
// agentOrder is append-ordered (oldest first), so the oldest terminals are
// dropped first; the running agent in front of them and every unfinished one
// stay. Teammates are never pruned: they are persistent (idle between board
// tasks, restored with their team) and bounded by the team size. Only the UI
// bookkeeping is touched - manager records, wait_agent and exports of the
// live transcript are unaffected.
func (s *Shell) pruneTerminalAgents() {
	terminals := 0
	for _, id := range s.agentOrder {
		if st := s.agents[id]; st != nil && st.Done && st.Kind != "teammate" {
			terminals++
		}
	}
	if terminals <= maxTrackedTerminalAgents {
		return
	}
	drop := terminals - maxTrackedTerminalAgents
	kept := s.agentOrder[:0]
	for _, id := range s.agentOrder {
		st := s.agents[id]
		if drop > 0 && st != nil && st.Done && st.Kind != "teammate" {
			delete(s.agents, id)
			delete(s.agentEntries, id)
			drop--
			continue
		}
		kept = append(kept, id)
	}
	s.agentOrder = kept
}

// ResetAgents drops every tracked subagent/teammate UI record, e.g. when the
// host switches sessions (workstream 5a): the new session must not show the
// previous session's runs. Manager records live elsewhere and are unaffected.
func (s *Shell) ResetAgents() {
	if s == nil {
		return
	}
	s.ui(func() { s.resetAgents() })
}

func (s *Shell) resetAgents() {
	if v := s.agentView; v != nil && v.dlg != nil {
		v.dlg.Close()
	}
	s.agents = map[string]*AgentState{}
	s.agentOrder = nil
	s.agentEntries = map[string]*Entry{}
	s.refreshAgentPanels()
}

func statusWord(st *AgentState) string {
	if st == nil {
		return "working"
	}
	if st.Done {
		if st.IsError {
			return "failed"
		}
		return "done"
	}
	if st.Status != "" {
		return st.Status
	}
	return "working"
}

// OpenAgents opens the live Agents & teams panel: one selectable row per
// subagent/teammate carrying only its status, elapsed time and current tool
// (never its task or output text), with a status card (kind, team, timing) in
// the detail pane. Rows are hover/click hotspots, ↑↓ move the selection and Enter opens
// the selected agent's full-screen view. It is safe to open while a turn or
// teammates are running.
func (s *Shell) OpenAgents() {
	if s.agentsOpen || s.agentsPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	// The rows carry "status · elapsed · tool", so the list takes a wider
	// share than the default; the status card fits in the rest.
	agentsLeftWidth := core.Percent(60)
	s.agentsOpen = true
	p := s.openListPanel(listPanelConfig{
		ID:             "agents",
		Title:          "Agents & teams",
		ListTitle:      "Agents & teammates",
		Placeholder:    "Filter agents\u2026",
		Width:          100,
		LeftWidth:      &agentsLeftWidth,
		SelectedID:     s.primaryAgentID(),
		FillList:       true,
		Items:          s.agentOverviewItems,
		DetailMarkdown: s.agentOverviewDetail,
		PollInterval:   time.Second,
		// Elapsed times advance once a second while anything is still
		// working; idle teammates and finished panels stop polling.
		Poll: func(*listPanelState) bool { return s.activeAgentCount() > 0 },
		Hint: func(n int) string {
			if n == 0 {
				return s.trUI("no agents yet") + " \u00b7 " + s.trUI("esc close")
			}
			return fmt.Sprintf("%d %s \u00b7 %d active \u00b7 \u2191\u2193 switch \u00b7 %s \u00b7 %s", n, s.trUI("agents"), s.activeAgentCount(), s.trUI("enter open"), s.trUI("esc close"))
		},
		OnSelect: func(pl *listPanelState, _ widgets.SelectItem, _ int) {
			if pl != nil {
				pl.updateDetail()
			}
		},
		OnKey: s.agentPanelEnterKey,
		OnClose: func() {
			s.agentsOpen = false
			s.agentsPanel = nil
		},
	})
	if p == nil {
		s.agentsOpen = false
		return
	}
	s.agentsPanel = p
}

// agentOverviewItems lists every tracked agent as one row: status icon and
// name on the left, "status · elapsed · tool" on the right. The row never
// carries the agent's task, streamed output or result.
func (s *Shell) agentOverviewItems(q string) []widgets.SelectItem {
	q = strings.ToLower(strings.TrimSpace(q))
	items := make([]widgets.SelectItem, 0, len(s.agentOrder))
	for _, id := range s.agentOrder {
		st := s.agents[id]
		if st == nil {
			continue
		}
		name := agentDisplayName(st)
		hay := strings.ToLower(strings.Join([]string{name, st.ID, st.Kind, st.Status, st.CurrentTool, st.TeamID, st.TeamName}, " "))
		if q != "" && !strings.Contains(hay, q) {
			continue
		}
		items = append(items, widgets.SelectItem{
			ID:          st.ID,
			Label:       agentStatusIcon(st) + " " + name,
			Description: agentOverviewLine(st),
		})
	}
	return items
}

// agentOverviewLine is the one-line status under an agent row: status word,
// elapsed time and the tool it is running right now. The team lives in the
// status card so the row fits a 110-column terminal without truncation.
func agentOverviewLine(st *AgentState) string {
	parts := []string{statusWord(st)}
	if elapsed := agentElapsed(st, time.Now()); elapsed != "" {
		parts = append(parts, elapsed)
	}
	if st.CurrentTool != "" && !st.Done {
		parts = append(parts, st.CurrentTool)
	}
	return strings.Join(parts, " \u00b7 ")
}

// agentOverviewDetail renders the selected agent's status card: identity,
// status and elapsed, kind/team/tool and timing facts. It deliberately omits
// the agent's task text, streamed output and result; those live in the
// full-screen view behind Enter.
func (s *Shell) agentOverviewDetail(pl *listPanelState, _ int) string {
	item, ok := pl.selected()
	if !ok {
		return ""
	}
	st := s.agents[item.ID]
	if st == nil {
		return ""
	}
	kind := agentKind(st)
	name := agentDisplayName(st)
	status := agentStatusIcon(st) + " " + statusWord(st)
	if elapsed := agentElapsed(st, time.Now()); elapsed != "" {
		status += " \u00b7 " + elapsed
	}
	facts := []string{"kind: " + kind}
	if st.ID != "" && st.ID != name {
		facts = append(facts, "id: "+st.ID)
	}
	if st.TeamID != "" {
		facts = append(facts, "team: "+agentTeamLabel(st))
	}
	if st.CurrentTool != "" && !st.Done {
		facts = append(facts, "tool: "+st.CurrentTool)
	}
	if st.StreamKind != "" && !st.Done {
		facts = append(facts, "stream: "+st.StreamKind)
	}
	if !st.StartedAt.IsZero() {
		// After a task the teammate's StartedAt is re-stamped at the park
		// instant: that is when it went idle, not when it started.
		label := "started: "
		if agentParkedIdle(st) {
			label = "idle since: "
		}
		facts = append(facts, label+st.StartedAt.Local().Format("15:04:05"))
	}
	if st.Duration > 0 {
		// A finished agent ran once; a parked teammate shows its last task.
		label := "ran: "
		if !st.Done {
			label = "last task: "
		}
		facts = append(facts, label+st.Duration.Round(time.Second).String())
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n**%s**\n\n", name, status)
	b.WriteString(strings.Join(facts, " \u00b7 ") + "\n")
	return b.String()
}

// refreshAgentsPanel pushes agent updates into the open Agents & teams panel
// (rows, elapsed times and the selected agent's status card).
func (s *Shell) refreshAgentsPanel() {
	if !s.agentsOpen || s.agentsPanel == nil {
		return
	}
	s.agentsPanel.refreshLive()
}

// AgentSnapshot returns a copy of tracked subagent/teammate states in display
// order.
func (s *Shell) AgentSnapshot() []AgentState {
	out := make([]AgentState, 0, len(s.agentOrder))
	for _, id := range s.agentOrder {
		if st := s.agents[id]; st != nil {
			out = append(out, copyAgentState(st))
		}
	}
	return out
}
