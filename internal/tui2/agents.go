package tui2

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// AgentState tracks the live state of one subagent or swarm teammate for the
// transcript and the live Agents/teams panel.
type AgentState struct {
	ID          string
	Name        string
	Kind        string
	TeamID      string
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
	Status      string
	CurrentTool string
	StreamKind  string
	Text        string
	Result      string
	IsError     bool
	Done        bool
}

const maxAgentStreamRunes = 16000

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
	if up.CurrentTool != "" {
		st.CurrentTool = up.CurrentTool
	}
	if up.Status != "" {
		st.Status = up.Status
	} else if !st.Done && st.Status == "" {
		st.Status = "working"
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
				s.SetStatus("Agent failed: " + label)
			} else {
				s.SetStatus("Agent completed: " + label)
			}
		} else if st.CurrentTool != "" {
			s.SetStatus("Agent " + label + " \u00b7 " + st.CurrentTool + "\u2026")
		} else {
			s.SetStatus("Agent " + label + " streaming\u2026")
		}
	}
	s.refreshAgentViewFor(id)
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

// OpenAgents opens the live Agents & teams panel. It is safe to open while a
// turn or teammates are running.
func (s *Shell) OpenAgents() {
	if s.agentsOpen || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	s.agentsOpen = true
	th := s.theme
	cleanup := func() {
		s.agentsOpen = false
		s.agentsDLG = nil
		s.agentsMD = nil
		s.agentsHint = nil
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "agents",
		Title:       "Agents & teams",
		Width:       86,
		ScrollBody:  true,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	md := s.newMarkdown("agents.body", s.markdownOpts(""))
	md.Node.Style.Width = core.Percent(100)
	dlg.Body.AddChild(md.Node)
	bindDialogScrollKeys(dlg)
	// Enter opens the full-screen view of the first running (or most recent)
	// agent; a specific agent is one click away from the sidebar rows.
	origAgentsKey := dlg.Root.KeyFunc
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if ev.Key == core.KeyEnter {
			if id := s.primaryAgentID(); id != "" {
				dlg.Close()
				s.OpenAgentView(id)
				return true
			}
		}
		if origAgentsKey != nil {
			return origAgentsKey(n, ev)
		}
		return false
	}
	hint := widgets.NewText("agents.hint", widgets.TextOptions{
		Text:  "live \u00b7 " + s.trUI("enter open") + " \u00b7 " + s.trUI("\u2191\u2193 pgup/pgdn scroll \u00b7 esc close"),
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	dlg.Footer.AddChild(hint.Node)

	s.agentsDLG = dlg
	s.agentsMD = md
	s.agentsHint = hint
	s.refreshAgentsPanel()
	r := route.Route{Kind: route.Dialog, ID: "agents"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: dlg.Root, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}

func (s *Shell) refreshAgentsPanel() {
	if !s.agentsOpen || s.agentsMD == nil || s.agentsDLG == nil {
		return
	}
	atBottom := true
	if sc := s.agentsDLG.Scroll; sc != nil {
		atBottom = sc.MaxOffset() == 0 || sc.Offset() >= sc.MaxOffset()
	}
	s.agentsMD.SetText(s.agentsPanelMarkdown())
	if sc := s.agentsDLG.Scroll; sc != nil && atBottom {
		sc.ScrollToBottom()
	}
	active := 0
	for _, id := range s.agentOrder {
		if st := s.agents[id]; st != nil && !st.Done {
			active++
		}
	}
	if s.agentsHint != nil {
		if active > 0 {
			s.agentsHint.SetText(fmt.Sprintf("%d active \u00b7 %d total \u00b7 live \u00b7 %s \u00b7 %s", active, len(s.agentOrder), s.trUI("enter open"), s.trUI("esc close")))
		} else if len(s.agentOrder) > 0 {
			s.agentsHint.SetText(fmt.Sprintf("%d agents \u00b7 live \u00b7 %s \u00b7 %s", len(s.agentOrder), s.trUI("enter open"), s.trUI("esc close")))
		}
	}
}

func (s *Shell) agentsPanelMarkdown() string {
	if len(s.agentOrder) == 0 {
		return "# Agents & teams\n\nNo active or recent subagents yet.\n\n" +
			"- **spawn_agent** / **best_of_n** / **workflow_run** start subagents\n" +
			"- **teammate_spawn** starts swarm teammates\n\n" +
			"Streaming output and final results appear here live while they work."
	}
	var b strings.Builder
	b.WriteString("# Agents & teams\n\n")
	for _, id := range s.agentOrder {
		st := s.agents[id]
		if st == nil {
			continue
		}
		kind := st.Kind
		if kind == "" {
			kind = "subagent"
		}
		name := st.Name
		if name == "" {
			name = st.ID
		}
		status := statusWord(st)
		icon := "\u25cf"
		if st.Done && !st.IsError {
			icon = "\u2713"
		} else if st.IsError {
			icon = "\u2717"
		}
		fmt.Fprintf(&b, "## %s %s \u00b7 %s\n\n", icon, name, status)
		meta := []string{"kind: " + kind}
		if st.ID != "" && st.ID != name {
			meta = append(meta, "id: "+st.ID)
		}
		if st.TeamID != "" {
			meta = append(meta, "team: "+st.TeamID)
		}
		if st.CurrentTool != "" && !st.Done {
			meta = append(meta, "tool: "+st.CurrentTool)
		}
		if st.StreamKind != "" && !st.Done {
			meta = append(meta, "stream: "+st.StreamKind)
		}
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
		b.WriteString("\n\n")
	}
	return b.String()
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
