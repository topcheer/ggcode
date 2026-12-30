package tui2

import (
	"fmt"
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/widgets"
)

func agentKind(st *AgentState) string {
	if st == nil {
		return ""
	}
	if strings.TrimSpace(st.Kind) != "" {
		return st.Kind
	}
	return "subagent"
}

func agentDisplayName(st *AgentState) string {
	if st == nil {
		return "agent"
	}
	if name := strings.TrimSpace(st.Name); name != "" {
		return name
	}
	if id := strings.TrimSpace(st.ID); id != "" {
		return id
	}
	return "agent"
}

func agentStatusIcon(st *AgentState) string {
	if st == nil {
		return "\u25cb"
	}
	if st.Done {
		if st.IsError {
			return "\u2717"
		}
		return "\u2713"
	}
	if st.IsError {
		return "\u2717"
	}
	if st.Status == "idle" || st.Status == "shutdown" {
		return "\u25cb"
	}
	return "\u25cf"
}

func agentItemDescription(st *AgentState) string {
	parts := []string{statusWord(st)}
	if st.CurrentTool != "" && !st.Done {
		parts = append(parts, "tool "+st.CurrentTool)
	}
	if st.TeamID != "" {
		parts = append(parts, "team "+agentTeamLabel(st))
	}
	return strings.Join(parts, " \u00b7 ")
}

// agentStreamMarkdown renders a subagent/teammate's streaming body with the
// exact same Markdown renderer used by the main transcript rows.
func (s *Shell) agentStreamMarkdown(st *AgentState) string {
	if st == nil {
		return ""
	}
	body := subagentBodyText(*st)
	if strings.TrimSpace(body) == "" {
		if st.Done {
			return "_completed without textual output_"
		}
		return "_waiting for output\u2026_"
	}
	return body
}

// agentLiveMarkdown renders the selected agent's live loop: identity, status,
// current tool, and the streaming body. The panel's detail pane is Markdown so
// code blocks and lists in agent output render like the main transcript.
func (s *Shell) agentLiveMarkdown(st *AgentState) string {
	if st == nil {
		return ""
	}
	kind := agentKind(st)
	name := agentDisplayName(st)
	meta := []string{kind, statusWord(st)}
	if st.TeamID != "" {
		meta = append(meta, "team "+agentTeamLabel(st))
	}
	if st.CurrentTool != "" && !st.Done {
		meta = append(meta, "tool "+st.CurrentTool)
	}
	if st.StreamKind != "" && !st.Done {
		meta = append(meta, "stream "+st.StreamKind)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s %s\n\n", agentStatusIcon(st), name)
	b.WriteString(strings.Join(meta, " \u00b7 ") + "\n\n")
	body := subagentBodyText(*st)
	if strings.TrimSpace(body) == "" {
		if st.Done {
			body = "_completed without textual output_"
		} else {
			body = "_waiting for output\u2026_"
		}
	}
	b.WriteString(body)
	return b.String()
}

// OpenAgentLive opens the live agent-loop panel focused on one subagent or
// teammate. The detail pane streams the selected agent's output and follows new
// deltas while the viewport is at the bottom.
func (s *Shell) OpenAgentLive(agentID string) {
	if s.agentLivePanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	p := s.openListPanel(listPanelConfig{
		ID:          "agents.live",
		Title:       "Agent loop",
		ListTitle:   "Agents & teammates",
		Placeholder: "Filter agents\u2026",
		Width:       96,
		SelectedID:  strings.TrimSpace(agentID),
		Items: func(q string) []widgets.SelectItem {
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
					Description: agentKind(st) + " \u00b7 " + agentItemDescription(st),
				})
			}
			return items
		},
		DetailMarkdown: func(pl *listPanelState, _ int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			return s.agentLiveMarkdown(s.agents[item.ID])
		},
		Hint: func(n int) string {
			active, total := s.agentLiveCounts()
			if total == 0 {
				return s.trUI("no agents yet") + " \u00b7 " + s.trUI("esc close")
			}
			return fmt.Sprintf("%d/%d %s \u00b7 %d active \u00b7 \u2191\u2193 switch \u00b7 pgup/pgdn scroll \u00b7 esc close", n, total, s.trUI("agents"), active)
		},
		OnSelect: func(pl *listPanelState, _ widgets.SelectItem, _ int) {
			if pl != nil {
				pl.updateDetail()
			}
		},
		OnKey:   s.agentPanelEnterKey,
		OnClose: func() { s.agentLivePanel = nil },
	})
	if p != nil {
		s.agentLivePanel = p
		if p.detailScroll != nil {
			p.detailScroll.StickyBottom = true
			p.detailScroll.ScrollToBottom()
		}
	}
}

// agentLiveCounts reports working (not done, not idle/shutdown) and total
// tracked subagents/teammates.
func (s *Shell) agentLiveCounts() (active, total int) {
	for _, id := range s.agentOrder {
		st := s.agents[id]
		if st == nil {
			continue
		}
		total++
		if agentIsActive(st) {
			active++
		}
	}
	return active, total
}

// OpenSubagents opens the live subagents panel. Selecting an entry renders its
// streaming response in the detail pane with the main panel's Markdown
// renderer; Up/Down switch between subagents.
func (s *Shell) OpenSubagents() {
	if s.subagentsPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	p := s.openListPanel(listPanelConfig{
		ID:          "subagents.panel",
		Title:       "Subagents",
		ListTitle:   "Active subagents",
		Placeholder: "Filter subagents\u2026",
		Width:       92,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			items := make([]widgets.SelectItem, 0, len(s.agentOrder))
			for _, id := range s.agentOrder {
				st := s.agents[id]
				if st == nil || agentKind(st) != "subagent" {
					continue
				}
				name := agentDisplayName(st)
				hay := strings.ToLower(strings.Join([]string{name, st.ID, st.Status, st.CurrentTool, st.TeamID, st.TeamName}, " "))
				if q != "" && !strings.Contains(hay, q) {
					continue
				}
				items = append(items, widgets.SelectItem{
					ID:          st.ID,
					Label:       agentStatusIcon(st) + " " + name,
					Description: agentItemDescription(st),
				})
			}
			return items
		},
		DetailMarkdown: func(pl *listPanelState, _ int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			return s.agentStreamMarkdown(s.agents[item.ID])
		},
		Hint: func(n int) string {
			active, total := s.subagentCounts()
			if total == 0 {
				return s.trUI("no subagents yet") + " \u00b7 " + s.trUI("esc close")
			}
			return fmt.Sprintf("%d/%d %s \u00b7 %d active \u00b7 \u2191\u2193 switch \u00b7 pgup/pgdn scroll \u00b7 esc close", n, total, s.trUI("subagents"), active)
		},
		OnSelect: func(pl *listPanelState, _ widgets.SelectItem, _ int) {
			if pl != nil {
				pl.updateDetail()
			}
		},
		OnKey:   s.agentPanelEnterKey,
		OnClose: func() { s.subagentsPanel = nil },
	})
	if p != nil {
		s.subagentsPanel = p
	}
}

// swarmTeamOrder returns team IDs in first-seen teammate order.
func (s *Shell) swarmTeamOrder() []string {
	seen := map[string]bool{}
	out := make([]string, 0)
	for _, id := range s.agentOrder {
		st := s.agents[id]
		if st == nil || agentKind(st) != "teammate" {
			continue
		}
		teamID := strings.TrimSpace(st.TeamID)
		if teamID == "" {
			teamID = "session"
		}
		if !seen[teamID] {
			seen[teamID] = true
			out = append(out, teamID)
		}
	}
	return out
}

func (s *Shell) swarmTeamMembers(teamID string) []*AgentState {
	out := make([]*AgentState, 0)
	for _, id := range s.agentOrder {
		st := s.agents[id]
		if st == nil || agentKind(st) != "teammate" {
			continue
		}
		tid := strings.TrimSpace(st.TeamID)
		if tid == "" {
			tid = "session"
		}
		if tid == teamID {
			out = append(out, st)
		}
	}
	return out
}

func (s *Shell) swarmTeamSummaryMarkdown(teamID string) string {
	members := s.swarmTeamMembers(teamID)
	working, idle, failed := 0, 0, 0
	for _, st := range members {
		switch {
		case st.IsError || st.Status == "failed":
			failed++
		case !st.Done && st.Status != "idle" && st.Status != "shutdown":
			working++
		default:
			idle++
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Team %s\n\n", s.teamLabel(teamID))
	fmt.Fprintf(&b, "%d %s \u00b7 %d working \u00b7 %d idle", len(members), s.trUI("teammates"), working, idle)
	if failed > 0 {
		fmt.Fprintf(&b, " \u00b7 %d failed", failed)
	}
	b.WriteString("\n\n")
	for _, st := range members {
		fmt.Fprintf(&b, "## %s %s \u00b7 %s\n\n", agentStatusIcon(st), agentDisplayName(st), statusWord(st))
		body := subagentBodyText(*st)
		if strings.TrimSpace(body) == "" {
			if st.Done {
				body = "_completed without textual output_"
			} else {
				body = "_waiting for output\u2026_"
			}
		}
		b.WriteString(body)
		b.WriteString("\n\n")
	}
	return strings.TrimSpace(b.String())
}

// OpenSwarm opens the persistent swarm teammates panel: teams and teammates
// are listed together; selecting a teammate renders its live streaming
// response with the main panel's Markdown renderer.
func (s *Shell) OpenSwarm() {
	if s.swarmPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	p := s.openListPanel(listPanelConfig{
		ID:          "swarm.panel",
		Title:       "Swarm teammates",
		ListTitle:   "Teams & teammates",
		Placeholder: "Filter teams or teammates\u2026",
		Width:       92,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			items := make([]widgets.SelectItem, 0)
			for _, teamID := range s.swarmTeamOrder() {
				members := s.swarmTeamMembers(teamID)
				working := 0
				for _, st := range members {
					if st.IsError || st.Status == "failed" {
						continue
					}
					if !st.Done && st.Status != "idle" && st.Status != "shutdown" {
						working++
					}
				}
				teamLabel := "\u25c6 team " + s.teamLabel(teamID)
				teamHay := strings.ToLower(teamID + " " + s.teamLabel(teamID) + " team")
				if q == "" || strings.Contains(teamHay, q) {
					items = append(items, widgets.SelectItem{
						ID:          "team:" + teamID,
						Label:       teamLabel,
						Description: fmt.Sprintf("%d %s \u00b7 %d working", len(members), s.trUI("teammates"), working),
					})
				}
				for _, st := range members {
					name := agentDisplayName(st)
					hay := strings.ToLower(strings.Join([]string{name, st.ID, st.Status, st.CurrentTool, teamID}, " "))
					if q != "" && !strings.Contains(hay, q) {
						continue
					}
					items = append(items, widgets.SelectItem{
						ID:          "mate:" + st.ID,
						Label:       "  " + agentStatusIcon(st) + " " + name,
						Description: agentItemDescription(st),
					})
				}
			}
			return items
		},
		DetailMarkdown: func(pl *listPanelState, _ int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			switch {
			case strings.HasPrefix(item.ID, "team:"):
				return s.swarmTeamSummaryMarkdown(strings.TrimPrefix(item.ID, "team:"))
			case strings.HasPrefix(item.ID, "mate:"):
				return s.agentStreamMarkdown(s.agents[strings.TrimPrefix(item.ID, "mate:")])
			}
			return ""
		},
		Hint: func(n int) string {
			teams, mates, working := s.swarmCounts()
			if mates == 0 {
				return s.trUI("no teammates yet") + " \u00b7 " + s.trUI("esc close")
			}
			return fmt.Sprintf("%d/%d %s \u00b7 %d %s \u00b7 %d working \u00b7 \u2191\u2193 switch \u00b7 pgup/pgdn scroll \u00b7 esc close", n, teams+mates, s.trUI("entries"), teams, s.trUI("teams"), working)
		},
		OnSelect: func(pl *listPanelState, _ widgets.SelectItem, _ int) {
			if pl != nil {
				pl.updateDetail()
			}
		},
		OnKey:   s.agentPanelEnterKey,
		OnClose: func() { s.swarmPanel = nil },
	})
	if p != nil {
		s.swarmPanel = p
	}
}

// refreshAgentPanels pushes an agent update into any live panels, the sidebar
// SubAgents section, the bottom status strip and the sidebar dashboard.
func (s *Shell) refreshAgentPanels() {
	if s.agentLivePanel != nil {
		s.agentLivePanel.refreshLive()
	}
	if s.subagentsPanel != nil {
		s.subagentsPanel.refreshLive()
	}
	if s.swarmPanel != nil {
		s.swarmPanel.refreshLive()
	}
	if s.agentsOpen {
		s.refreshAgentsPanel()
	}
	s.refreshSidebarAgents()
	s.refreshAgentsStrip()
	s.refreshSidebarDashboard()
}

// agentPanelEnterKey is the OnKey hook of the agent list panels: Enter on a
// selected agent closes the panel and opens that agent's full-screen view.
// Team rows and other keys are left to the panel.
func (s *Shell) agentPanelEnterKey(p *listPanelState, ev *core.KeyEvent) bool {
	if p == nil || ev.Key != core.KeyEnter {
		return false
	}
	item, ok := p.selected()
	if !ok || strings.HasPrefix(item.ID, "team:") {
		return false
	}
	id := strings.TrimPrefix(item.ID, "mate:")
	if s.agents[id] == nil {
		return false
	}
	p.close()
	s.OpenAgentView(id)
	return true
}

// subagentCounts reports active (not done) and total tracked subagents.
func (s *Shell) subagentCounts() (active, total int) {
	for _, id := range s.agentOrder {
		st := s.agents[id]
		if st == nil || agentKind(st) != "subagent" {
			continue
		}
		total++
		if !st.Done {
			active++
		}
	}
	return active, total
}

// swarmCounts reports teams, teammates, and working teammates.
func (s *Shell) swarmCounts() (teams, mates, working int) {
	teams = len(s.swarmTeamOrder())
	for _, id := range s.agentOrder {
		st := s.agents[id]
		if st == nil || agentKind(st) != "teammate" {
			continue
		}
		mates++
		if !st.Done && !st.IsError && st.Status != "idle" && st.Status != "shutdown" {
			working++
		}
	}
	return teams, mates, working
}
