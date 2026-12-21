package tui2

import (
	"encoding/json"
	"fmt"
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
// and re-budgets the sidebar. Other tools are ignored.
func (s *Shell) syncTodosFromTool(name, args string) {
	if strings.TrimSpace(name) != "todo_write" {
		return
	}
	todos, ok := parseTodoArgs(args)
	if !ok {
		return
	}
	s.todos = todos
	s.refreshSidebarTodos()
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
