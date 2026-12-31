package tui2

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
)

// Sidebar TODO section: the live todo_write list between the session history
// and the dashboard, using the inline checklist glyphs ([x] done, [.] in
// progress, [ ] pending). The section only exists while the session has
// todos; its height is budgeted by applySidebarHeights like the other blocks.

// sidebarTodoMaxRows caps the rows listed; the rest is summarised "+N more".
const sidebarTodoMaxRows = 6

// todoStatus normalises todo_write status spellings onto checklist states.
func todoStatus(status string) toolpkg.CheckStatus {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "done", "completed", "x":
		return toolpkg.CheckDone
	case "in_progress", "active", ">", "working":
		return toolpkg.CheckActive
	default:
		return toolpkg.CheckPending
	}
}

// parseTodoArgs extracts the list a todo_write call carries. ok is false when
// the arguments are not a todo document (for example a streamed partial JSON
// chunk), so callers keep the previous list instead of clearing it. An
// explicit empty list is valid and clears the section.
func parseTodoArgs(args string) ([]toolpkg.Todo, bool) {
	raw := strings.TrimSpace(args)
	if raw == "" {
		return nil, false
	}
	var parsed struct {
		Todos []toolpkg.Todo `json:"todos"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil, false
	}
	if parsed.Todos == nil {
		return nil, false
	}
	return parsed.Todos, true
}

// syncTodosFromTool applies a todo_write call's arguments to the live list
// and re-budgets the sidebar. Other tools are ignored. It returns the change
// summary of this call against the previous list ("" when nothing changed or the
// arguments were not a todo document), which the call's tool row shows as its
// headline (tui2 retirement S3#40: the legacy TUI's todo change summary).
func (s *Shell) syncTodosFromTool(name, args string) string {
	if strings.TrimSpace(name) != "todo_write" {
		return ""
	}
	todos, ok := parseTodoArgs(args)
	if !ok {
		return ""
	}
	summary := s.summarizeTodoChanges(s.todoChanges(s.todos, todos))
	s.todos = todos
	s.refreshSidebarTodos()
	return summary
}

// syncTodosOnEntry is syncTodosFromTool for a live tool row: the call's change
// summary becomes the row's headline ("Todo 3/5 done" until a change is
// known). A later event for the same arguments (done, result) reports no
// change and keeps the headline the first complete parse produced.
func (s *Shell) syncTodosOnEntry(e *Entry) {
	if e == nil || e.Kind != EntryTool {
		return
	}
	summary := s.syncTodosFromTool(e.Tool.Name, e.Tool.Args)
	if summary == "" || e.Tool.Summary == summary {
		return
	}
	e.Tool.Summary = summary
	s.refreshEntry(e)
}

// todoChanges diffs a todo_write list against the previous one by item id, in
// list order: new items started / completed / added, items whose status moved
// (started / completed / updated), then removed items (sorted by id). Each
// change is a localized sentence.
func (s *Shell) todoChanges(prev, next []toolpkg.Todo) []string {
	previous := make(map[string]toolpkg.Todo, len(prev))
	for _, td := range prev {
		previous[td.ID] = td
	}
	current := make(map[string]toolpkg.Todo, len(next))
	changes := make([]string, 0, len(next))
	for _, td := range next {
		if _, dup := current[td.ID]; dup {
			continue
		}
		current[td.ID] = td
		p, existed := previous[td.ID]
		status := todoStatus(td.Status)
		switch {
		case !existed && status == toolpkg.CheckActive:
			changes = append(changes, fmt.Sprintf(s.trUI("Started %s"), todoLabel(td)))
		case !existed && status == toolpkg.CheckDone:
			changes = append(changes, fmt.Sprintf(s.trUI("Completed %s"), todoLabel(td)))
		case !existed:
			changes = append(changes, fmt.Sprintf(s.trUI("Added %s"), todoLabel(td)))
		case todoStatus(p.Status) != status && status == toolpkg.CheckActive:
			changes = append(changes, fmt.Sprintf(s.trUI("Started %s"), todoLabel(td)))
		case todoStatus(p.Status) != status && status == toolpkg.CheckDone:
			changes = append(changes, fmt.Sprintf(s.trUI("Completed %s"), todoLabel(td)))
		case todoStatus(p.Status) != status:
			changes = append(changes, fmt.Sprintf(s.trUI("Updated %s"), todoLabel(td)))
		}
	}
	removed := make([]string, 0, len(previous))
	for id := range previous {
		if _, exists := current[id]; !exists {
			removed = append(removed, id)
		}
	}
	sort.Strings(removed)
	for _, id := range removed {
		changes = append(changes, fmt.Sprintf(s.trUI("Removed %s"), todoLabel(previous[id])))
	}
	return changes
}

// summarizeTodoChanges is the one-line form of the changes: one change reads
// as itself, more are joined with "; " and capped at two plus "; N more".
func (s *Shell) summarizeTodoChanges(changes []string) string {
	if len(changes) == 0 {
		return ""
	}
	if len(changes) == 1 {
		return changes[0]
	}
	visible := changes
	if len(visible) > 2 {
		visible = visible[:2]
	}
	summary := strings.Join(visible, "; ")
	if rest := len(changes) - len(visible); rest > 0 {
		// The key carries its own separator ("; %d more", zh "；另有 %d 项").
		summary += fmt.Sprintf(s.trUI("; %d more"), rest)
	}
	return summary
}

// todoLabel is an item's text in a change sentence: its content on one line
// (capped like the legacy label), its id when the content is empty.
func todoLabel(td toolpkg.Todo) string {
	label := compactOneLine(td.Content, 48)
	if strings.TrimSpace(label) == "" {
		label = td.ID
	}
	return label
}

// replayTodosFromMessages restores the list from the last todo_write call of a
// reloaded transcript so a resumed session shows its todos again.
func (s *Shell) replayTodosFromMessages(msgs []Message) {
	var todos []toolpkg.Todo
	for _, m := range msgs {
		if strings.TrimSpace(m.ToolName) != "todo_write" {
			continue
		}
		if parsed, ok := parseTodoArgs(m.ToolArgs); ok {
			todos = parsed
		}
	}
	s.todos = todos
}

// clearTodos empties the live list (new session) and hides the section.
func (s *Shell) clearTodos() {
	if len(s.todos) == 0 {
		return
	}
	s.todos = nil
	s.refreshSidebarTodos()
}

// todosAllSettled reports whether every item reached a terminal state. The
// legacy TUI hid its todo sidebar in that case (internal/tui/activity_groups.go):
// a finished checklist carries no live state, so the section steps aside (the
// list stays reachable from the tasks panel).
func todosAllSettled(todos []toolpkg.Todo) bool {
	for _, td := range todos {
		if todoStatus(td.Status) == toolpkg.CheckDone {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(td.Status)) {
		case "failed", "blocked", "cancelled", "canceled":
			continue
		}
		return false
	}
	return true
}

// sidebarTodoHeight is the row count of the TODO section (0 when hidden: no
// todos, or every todo settled).
func (s *Shell) sidebarTodoHeight() int {
	if len(s.todos) == 0 || todosAllSettled(s.todos) {
		return 0
	}
	h := 1 + min(len(s.todos), sidebarTodoMaxRows)
	if len(s.todos) > sidebarTodoMaxRows {
		h++
	}
	return h
}

// sidebarTodoRows builds the title row ("TODO 2/5"), the visible checklist
// rows and the "+N more" summary. Every row opens the tasks panel.
func (s *Shell) sidebarTodoRows() []sidebarDashRow {
	if len(s.todos) == 0 || todosAllSettled(s.todos) {
		return nil
	}
	th := s.theme
	done := 0
	for _, td := range s.todos {
		if todoStatus(td.Status) == toolpkg.CheckDone {
			done++
		}
	}
	rows := make([]sidebarDashRow, 0, sidebarTodoMaxRows+2)
	rows = append(rows, sidebarDashRow{
		Segments: []sidebarDashSeg{
			seg("TODO ", th.Muted, true),
			seg(fmt.Sprintf("%d/%d", done, len(s.todos)), th.Accent, true),
		},
		Action: s.OpenTasks,
	})
	shown := min(len(s.todos), sidebarTodoMaxRows)
	for _, td := range s.todos[:shown] {
		glyph, role := checkGlyph(todoStatus(td.Status))
		textRole := toolpkg.RoleText
		if role == toolpkg.RoleSuccess {
			textRole = toolpkg.RoleMuted
		}
		rows = append(rows, sidebarDashRow{
			Segments: []sidebarDashSeg{
				{Text: glyph, Style: core.Style{Fg: s.toolRoleColor(role), Bold: role == toolpkg.RoleWarning}},
				{Text: td.Content, Style: core.Style{Fg: s.toolRoleColor(textRole)}},
			},
			Action: s.OpenTasks,
		})
	}
	if rest := len(s.todos) - shown; rest > 0 {
		rows = append(rows, sidebarDashRow{
			Segments: []sidebarDashSeg{seg("+"+strconv.Itoa(rest)+" "+s.trUI("more"), th.Muted, false)},
			Action:   s.OpenTasks,
		})
	}
	return rows
}

// newSidebarTodo builds the TODO section node. Rows are recomputed on draw so
// a todo_write event is reflected on the next frame; the node height comes
// from applySidebarHeights.
func (s *Shell) newSidebarTodo() *core.Node {
	th := s.theme
	node := core.NewNode("tui2.sidebar.todo")
	node.Style.FlexShrink = 0
	node.Style.Direction = core.Column
	node.Visible = false
	node.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		if n.Bounds.H <= 0 || n.Bounds.W <= 0 {
			return
		}
		rows := s.sidebarTodoRows()
		for i, row := range rows {
			if i >= n.Bounds.H {
				break
			}
			y := n.Bounds.Y + i
			bg := th.Panel
			hovered := i == s.sidebarTodoHover
			if hovered {
				bg = th.Hover
			}
			ctx.Fill(core.Rect{X: n.Bounds.X, Y: y, W: n.Bounds.W, H: 1}, core.Style{Bg: bg})
			x := n.Bounds.X
			rem := n.Bounds.W
			for _, sd := range row.Segments {
				if rem <= 0 {
					break
				}
				txt := textutil.Truncate(sd.Text, rem, "\u2026")
				if txt == "" {
					break
				}
				st := sd.Style
				st.Bg = bg
				if hovered {
					st.Bold = true
					st.Dim = false
				}
				ctx.Text(x, y, txt, st, "")
				w := textutil.Width(txt)
				x += w
				rem -= w
			}
		}
	}
	node.EventFunc = func(n *core.Node, ev *core.Event) bool {
		if ev.Type != core.EventMouse {
			return false
		}
		switch ev.Mouse.Action {
		case core.MouseMove, core.MouseEnter:
			idx := ev.Mouse.Y - n.Bounds.Y
			if idx != s.sidebarTodoHover {
				s.sidebarTodoHover = idx
				n.MarkDirty()
			}
			return true
		case core.MouseLeave:
			if s.sidebarTodoHover != -1 {
				s.sidebarTodoHover = -1
				n.MarkDirty()
			}
			return true
		case core.MouseClick:
			// Title, rows and the summary all lead to the tasks panel.
			s.OpenTasks()
			return true
		}
		return false
	}
	return node
}

// refreshSidebarTodos re-budgets the sidebar after the todo list changed.
func (s *Shell) refreshSidebarTodos() {
	if s.sidebarWrap == nil {
		return
	}
	s.applySidebarHeights()
	s.sidebarWrap.MarkDirty()
}
