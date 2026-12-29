package tui2

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// --- Transcript filtering ------------------------------------------------------

// agentToolKeep lists the agent-family tools whose results the user reads in
// the main transcript. Every other ToolCategoryAgent call (spawn/list/team
// orchestration) is tracked by the sidebar SubAgents section instead, so its
// rows no longer appear in the chat panel.
var agentToolKeep = map[string]bool{
	"delegate":           true,
	"leader_inbox":       true,
	"teammate_results":   true,
	"team_review_digest": true,
	"wait_agent":         true,
}

// hiddenAgentTool reports whether a tool call belongs to the agent
// orchestration family and is not on the keep-list. The category map
// (internal/tool/category.go) is the source of truth, so newly registered
// task_/swarm_/cron_ tools hide without touching this file.
func hiddenAgentTool(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || agentToolKeep[name] {
		return false
	}
	return toolpkg.CategoryOf(name) == toolpkg.ToolCategoryAgent
}

// skipHiddenAgentTool handles a chunk/done/result event for a hidden tool: no
// row is created, and a placeholder row from an earlier nameless chunk (whose
// name was unknown at the time) is dropped. closeText mirrors the visible-row
// path by ending the current assistant block so following text starts fresh.
func (s *Shell) skipHiddenAgentTool(tc provider.ToolCallDelta, closeText bool) {
	if closeText {
		s.currentAssistant = nil
		// Freeze, never drop: a dropped block keeps its start without a
		// duration, so it ticks until the turn ends and the next reasoning
		// stretch opens a second row (owner report: consecutive "Thinking
		// 36s / 21s / 4.7s" rows whose clocks never stop).
		s.endReasoning(time.Now())
	}
	if target := s.findRunningTool(tc); target != nil {
		s.removeEntry(target)
	}
}

// restoredEntry converts a stored message into a transcript row, dropping
// agent-orchestration tool rows the main transcript no longer renders.
func restoredEntry(m Message) *Entry {
	e := entryFromMessage(m)
	if e.Kind == EntryTool && hiddenAgentTool(e.Tool.Name) {
		return nil
	}
	return e
}

// --- Timing --------------------------------------------------------------------

// agentElapsed renders an agent's elapsed time: the frozen Duration once it
// is done, otherwise the time since its current task started. Unknown timing
// (a zero StartedAt, for example in tests that inject state directly) renders
// empty so no fabricated value is shown. A parked (idle) teammate has no
// running clock: nothing is executing, so no elapsed time is shown - the
// status card keeps the last task's duration and the idle-since time instead.
func agentElapsed(st *AgentState, now time.Time) string {
	if st == nil {
		return ""
	}
	if st.Done {
		return formatToolDuration(st.Duration)
	}
	if agentParkedIdle(st) {
		return ""
	}
	return formatToolDuration(toolDurationSince(st.StartedAt, now))
}

// agentParkedIdle reports whether the agent sits idle between tasks (a
// persistent teammate after a task, or one that was shut down) - not working,
// so no elapsed clock applies.
func agentParkedIdle(st *AgentState) bool {
	return st != nil && !st.Done && (st.Status == "idle" || st.Status == "shutdown")
}

// trackedAgentCount counts agents with live state in display order.
func (s *Shell) trackedAgentCount() int {
	n := 0
	for _, id := range s.agentOrder {
		if s.agents[id] != nil {
			n++
		}
	}
	return n
}

// runningAgentCount counts agents that are still working.
func (s *Shell) runningAgentCount() int {
	n := 0
	for _, id := range s.agentOrder {
		if st := s.agents[id]; st != nil && !st.Done {
			n++
		}
	}
	return n
}

// primaryAgentID returns the first agent still working, else the first one
// that is not finished (an idle teammate), else the most recently seen one,
// else "". It is the initial cursor of the Agents & teams panel.
func (s *Shell) primaryAgentID() string {
	notDone := ""
	for _, id := range s.agentOrder {
		st := s.agents[id]
		if st == nil {
			continue
		}
		if agentIsActive(st) {
			return id
		}
		if notDone == "" && !st.Done {
			notDone = id
		}
	}
	if notDone != "" {
		return notDone
	}
	for i := len(s.agentOrder) - 1; i >= 0; i-- {
		if st := s.agents[s.agentOrder[i]]; st != nil {
			return st.ID
		}
	}
	return ""
}

// ensureAgentTicker keeps a 1s ticker alive while any agent is running so the
// sidebar elapsed column and the full-screen header advance even after the
// leader's own turn has ended (teammates keep working). It shares the test
// knob elapsedTickInterval with the tool-row elapsed ticker.
func (s *Shell) ensureAgentTicker() {
	running := s.runningAgentCount() > 0
	switch {
	case running && s.agentTickStop == nil && s.app != nil:
		interval := s.elapsedTickInterval
		if interval <= 0 {
			interval = time.Second
		}
		s.agentTickStop = s.app.AddTicker(interval, func(time.Time) { s.refreshAgentElapsed() })
	case !running && s.agentTickStop != nil:
		s.agentTickStop()
		s.agentTickStop = nil
	}
}

// refreshAgentElapsed redraws the surfaces that show a live elapsed time. The
// sidebar rows cache their "elapsed status" text at rebuild time, so the tick
// has to rebuild them (cheap: one row per tracked agent) before marking the
// section dirty; the view header renders its elapsed live.
func (s *Shell) refreshAgentElapsed() {
	if s.runningAgentCount() == 0 {
		return
	}
	if a := s.agentSidebar; a != nil && a.node.Visible {
		a.rebuild(s)
		a.node.MarkDirty()
	}
	if v := s.agentView; v != nil && v.header != nil {
		v.refreshHeader(s)
	}
}

// --- Sidebar SubAgents section -------------------------------------------------

// maxSidebarAgentRows caps the agent rows shown inline; the rest collapse
// into a "+N more" row that opens the full list.
const maxSidebarAgentRows = 6

// agentsStripMinWidth is the terminal width below which the bottom
// "◆ N agents" segment is hidden so the mode/model controls stay visible.
const agentsStripMinWidth = 60

// agentSidebarRow is one line of the sidebar SubAgents section. Header and
// "+N more" rows carry no agentID and open the agent list instead.
type agentSidebarRow struct {
	agentID string
	icon    string
	name    string
	right   string
	running bool
	failed  bool
	more    int
}

// agentSidebarState is the sidebar's SubAgents section: a clickable header
// with running/total counts followed by one row per agent. It sits between
// the History list and the dashboard and is only visible while agents exist.
type agentSidebarState struct {
	node  *core.Node
	rows  []agentSidebarRow
	hover int
	sel   int
	// count is the tracked agent count the last height budget ran with.
	count int
}

// newSidebarAgentsSection builds the (initially hidden) SubAgents section.
func (s *Shell) newSidebarAgentsSection() *agentSidebarState {
	a := &agentSidebarState{hover: -1, sel: -1}
	node := core.NewNode("tui2.sidebar.agents")
	node.Style.Height = core.Px(0)
	node.Style.FlexShrink = 0
	node.Visible = false
	node.DrawFunc = func(n *core.Node, ctx *core.DrawContext) { a.draw(s, n, ctx) }
	node.EventFunc = func(n *core.Node, ev *core.Event) bool { return a.event(s, n, ev) }
	node.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool { return a.key(s, n, ev) }
	a.node = node
	return a
}

// sidebarAgentsHeight is the section's row budget: header plus up to
// maxSidebarAgentRows rows plus the "+N more" row; zero with no agents.
func (s *Shell) sidebarAgentsHeight() int {
	n := s.trackedAgentCount()
	if n == 0 {
		return 0
	}
	h := 1 + min(n, maxSidebarAgentRows)
	if n > maxSidebarAgentRows {
		h++
	}
	return h
}

// rebuild recomputes the rows from the tracked agent states.
func (a *agentSidebarState) rebuild(s *Shell) {
	now := time.Now()
	ids := make([]string, 0, len(s.agentOrder))
	for _, id := range s.agentOrder {
		if s.agents[id] != nil {
			ids = append(ids, id)
		}
	}
	rows := make([]agentSidebarRow, 0, len(ids)+2)
	rows = append(rows, agentSidebarRow{}) // header; counts are drawn live
	for _, id := range ids[:min(len(ids), maxSidebarAgentRows)] {
		st := s.agents[id]
		status := statusWord(st)
		if !st.Done && st.CurrentTool != "" {
			status = st.CurrentTool
		}
		right := status
		if elapsed := agentElapsed(st, now); elapsed != "" {
			right = elapsed + " " + status
		}
		rows = append(rows, agentSidebarRow{
			agentID: id,
			icon:    agentStatusIcon(st),
			name:    agentDisplayName(st),
			right:   right,
			// A parked teammate is not working: same neutral colour as done.
			running: agentIsActive(st),
			failed:  st.IsError || st.Status == "failed",
		})
	}
	if extra := len(ids) - maxSidebarAgentRows; extra > 0 {
		rows = append(rows, agentSidebarRow{more: extra})
	}
	a.rows = rows
	if a.sel < 0 && len(rows) > 1 {
		a.sel = 1
	}
	if a.sel >= len(rows) {
		a.sel = max(0, len(rows)-1)
	}
}

// refreshSidebarAgents rebuilds the rows and re-runs the sidebar height
// budget when the agent count changed. It is part of the refreshAgentPanels
// chain, so every agent update keeps the section current.
func (s *Shell) refreshSidebarAgents() {
	a := s.agentSidebar
	if a == nil {
		return
	}
	a.rebuild(s)
	if n := s.trackedAgentCount(); n != a.count {
		a.count = n
		s.applySidebarHeights()
	}
	a.node.MarkDirty()
	s.ensureAgentTicker()
}

// applyHeight is called from applySidebarHeights with the budgeted rows.
func (a *agentSidebarState) applyHeight(h int) {
	if a == nil || a.node == nil {
		return
	}
	a.node.Visible = h > 0
	a.node.Style.Height = core.Px(max(0, h))
	if !a.node.Visible {
		a.hover = -1
	}
	a.node.MarkDirty()
}

func (a *agentSidebarState) draw(s *Shell, n *core.Node, ctx *core.DrawContext) {
	th := s.theme
	ctx.Fill(n.Bounds, core.Style{Bg: th.Panel})
	width := n.Bounds.W
	if width <= 0 {
		return
	}
	running, total := s.agentLiveCounts()
	for i, row := range a.visibleRows(n.Bounds.H) {
		y := n.Bounds.Y + i
		if y >= n.Bounds.Bottom() {
			break
		}
		bg := th.Panel
		hovered := i == a.hover
		if hovered {
			bg = th.Hover
		}
		ctx.Fill(core.Rect{X: n.Bounds.X, Y: y, W: width, H: 1}, core.Style{Bg: bg})
		switch {
		case row.more > 0:
			ctx.Text(n.Bounds.X, y, textutil.Truncate(fmt.Sprintf("+%d more", row.more), width, "\u2026"),
				core.Style{Fg: th.Muted, Bg: bg, Dim: !hovered}, "")
		case row.agentID == "":
			label := strings.ToUpper(s.trUI("SubAgents")) + fmt.Sprintf(" %d/%d", running, total)
			style := core.Style{Fg: th.Muted, Bold: true, Dim: true, Bg: bg}
			if hovered {
				style.Fg = th.Accent
				style.Dim = false
			}
			ctx.Text(n.Bounds.X, y, textutil.Truncate(label, width, "\u2026"), style, "")
		default:
			iconColor := th.Success
			if row.failed {
				iconColor = th.Danger
			} else if row.running {
				iconColor = th.Accent
			}
			ctx.Text(n.Bounds.X, y, row.icon, core.Style{Fg: iconColor, Bg: bg, Bold: true}, "")
			// Right-aligned "elapsed status"; the name yields first.
			avail := width - 2
			right := textutil.Truncate(row.right, max(0, avail-4), "\u2026")
			nameW := avail - textutil.Width(right) - 1
			if nameW < 4 {
				right = ""
				nameW = avail
			}
			nameStyle := core.Style{Fg: th.Text, Bg: bg, Bold: hovered}
			ctx.Text(n.Bounds.X+2, y, textutil.Truncate(row.name, nameW, "\u2026"), nameStyle, "")
			if right != "" {
				ctx.Text(n.Bounds.X+width-textutil.Width(right), y, right, core.Style{Fg: th.Muted, Bg: bg, Dim: true}, "")
			}
		}
	}
}

// visibleRows returns the rows drawn in a section of the given height. When
// the height budget capped the section, the header, as many agent rows as
// fit and the "+N more" row (folded to cover the hidden agents) remain so the
// path to the full list stays visible.
func (a *agentSidebarState) visibleRows(h int) []agentSidebarRow {
	rows := a.rows
	if h <= 0 || len(rows) <= h || len(rows) < 2 || rows[len(rows)-1].more <= 0 {
		return rows
	}
	excess := len(rows) - h
	more := rows[len(rows)-1]
	more.more += excess
	out := make([]agentSidebarRow, 0, h)
	out = append(out, rows[:len(rows)-1-excess]...)
	return append(out, more)
}

func (a *agentSidebarState) event(s *Shell, n *core.Node, ev *core.Event) bool {
	if ev.Type != core.EventMouse {
		return false
	}
	switch ev.Mouse.Action {
	case core.MouseMove, core.MouseEnter:
		idx := ev.Mouse.Y - n.Bounds.Y
		if idx != a.hover {
			a.hover = idx
			n.MarkDirty()
		}
		return true
	case core.MouseLeave:
		if a.hover != -1 {
			a.hover = -1
			n.MarkDirty()
		}
		return true
	case core.MouseClick:
		idx := ev.Mouse.Y - n.Bounds.Y
		if rows := a.visibleRows(n.Bounds.H); idx >= 0 && idx < len(rows) {
			a.openRow(s, rows[idx])
			return true
		}
	}
	return false
}

// key lets Enter open the selected row when the section holds focus;
// Up/Down move the selection.
func (a *agentSidebarState) key(s *Shell, n *core.Node, ev *core.KeyEvent) bool {
	switch ev.Key {
	case core.KeyUp:
		if a.sel > 0 {
			a.sel--
			n.MarkDirty()
		}
		return true
	case core.KeyDown:
		if a.sel < len(a.rows)-1 {
			a.sel++
			n.MarkDirty()
		}
		return true
	case core.KeyEnter:
		if rows := a.visibleRows(n.Bounds.H); a.sel >= 0 && a.sel < len(rows) {
			a.openRow(s, rows[a.sel])
		}
		return true
	}
	return false
}

// openRow opens a row: the header and "+N more" rows lead to the full agent
// list, an agent row to that agent's full-screen view.
func (a *agentSidebarState) openRow(s *Shell, row agentSidebarRow) {
	if row.agentID == "" {
		s.OpenAgents()
		return
	}
	s.OpenAgentView(row.agentID)
}

// --- Bottom status strip -------------------------------------------------------

// newAgentsStrip builds the "◆ N agents" status-bar segment. It is hidden
// until an agent is tracked and when the terminal is too narrow.
func (s *Shell) newAgentsStrip() *widgets.Text {
	th := s.theme
	seg := widgets.NewText("tui2.status.agents", widgets.TextOptions{
		Style: core.Style{Fg: th.Muted, Bg: th.Panel},
		Wrap:  textutil.NoWrap,
	})
	seg.Node.Style.Height = core.Px(1)
	seg.Node.Style.FlexShrink = 0
	seg.Node.Style.Margin = core.Insets{Left: 1}
	seg.Node.Visible = false
	s.clickableSegment(seg, func(*core.Node) { s.OpenAgents() })
	return seg
}

// refreshAgentsStrip updates the segment text: "◆ N agents", emphasized
// (bold) while at least one agent is still running, dim once all are done.
func (s *Shell) refreshAgentsStrip() {
	seg := s.agentsStrip
	if seg == nil {
		return
	}
	total := s.trackedAgentCount()
	if total == 0 {
		s.updateAgentsStripVisibility(0)
		return
	}
	running := s.runningAgentCount()
	seg.Style.Bold = running > 0
	seg.Style.Dim = running == 0
	seg.SetText(fmt.Sprintf("\u25c6 %d %s", total, s.trUI("agents")))
	s.updateAgentsStripVisibility(s.terminalWidth())
}

// updateAgentsStripVisibility hides the segment on narrow terminals (below
// agentsStripMinWidth) so it never pushes the mode/model controls off-screen.
// width 0 always hides.
func (s *Shell) updateAgentsStripVisibility(w int) {
	seg := s.agentsStrip
	if seg == nil {
		return
	}
	show := w >= agentsStripMinWidth && s.trackedAgentCount() > 0
	if seg.Node.Visible != show {
		seg.Node.Visible = show
	}
	if show {
		seg.Node.MarkDirty()
	}
}

func (s *Shell) terminalWidth() int {
	if s.app == nil {
		return 0
	}
	w, _ := s.app.Size()
	return w
}
