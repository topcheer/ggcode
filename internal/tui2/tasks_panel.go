package tui2

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/widgets"
)

func taskStatusIcon(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed", "done":
		return "\u2713"
	case "in_progress", "in-progress", "running":
		return "\u25d0"
	case "stopped", "cancelled":
		return "\u2298"
	default:
		return "\u25cb"
	}
}

func (s *Shell) loadTodoItems() []toolpkg.Todo {
	sid := strings.TrimSpace(s.info().SessionID)
	path := toolpkg.TodoFilePath(sid)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var todos []toolpkg.Todo
	if err := json.Unmarshal(data, &todos); err != nil {
		return nil
	}
	return todos
}

// OpenTasks opens the task board + todo list panel.
func (s *Shell) OpenTasks() {
	if s.tasksPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	s.tasksPanel = s.openListPanel(listPanelConfig{
		ID:          "tasks.panel",
		Title:       "Tasks & todo",
		Placeholder: "Filter tasks and todos\u2026",
		Width:       86,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			var items []widgets.SelectItem
			if s.opts.TaskProvider != nil {
				for _, tk := range s.opts.TaskProvider() {
					hay := strings.ToLower(tk.ID + " " + tk.Subject + " " + tk.Description + " " + tk.Status + " " + tk.Owner)
					if q != "" && !strings.Contains(hay, q) {
						continue
					}
					icon := taskStatusIcon(tk.Status)
					desc := tk.Status
					if tk.Owner != "" {
						desc += " \u00b7 " + tk.Owner
					}
					items = append(items, widgets.SelectItem{
						ID: "task:" + tk.ID, Label: icon + " " + tk.Subject, Description: desc,
					})
				}
			}
			for _, td := range s.loadTodoItems() {
				hay := strings.ToLower(td.ID + " " + td.Content + " " + td.Status)
				if q != "" && !strings.Contains(hay, q) {
					continue
				}
				icon := taskStatusIcon(td.Status)
				label := icon + " " + td.Content
				items = append(items, widgets.SelectItem{ID: "todo:" + td.ID, Label: label, Description: "todo \u00b7 " + td.Status})
			}
			return items
		},
		Detail: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			if strings.HasPrefix(item.ID, "task:") {
				id := strings.TrimPrefix(item.ID, "task:")
				if s.opts.TaskProvider != nil {
					for _, tk := range s.opts.TaskProvider() {
						if tk.ID != id {
							continue
						}
						lines := []string{"task: " + tk.ID + " \u00b7 " + tk.Status}
						if tk.Owner != "" {
							lines = append(lines, "owner: "+tk.Owner)
						}
						if tk.Subject != "" {
							lines = append(lines, "subject: "+tk.Subject)
						}
						if tk.Description != "" {
							lines = append(lines, compactOneLine(tk.Description, 150))
						}
						if len(tk.BlockedBy) > 0 {
							lines = append(lines, "blocked by: "+strings.Join(tk.BlockedBy, ", "))
						}
						return strings.Join(lines, "\n")
					}
				}
			}
			return item.Label + "\n" + item.Description
		},
		DetailMarkdown: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			if strings.HasPrefix(item.ID, "task:") && s.opts.TaskProvider != nil {
				id := strings.TrimPrefix(item.ID, "task:")
				for _, tk := range s.opts.TaskProvider() {
					if tk.ID == id {
						return s.taskDetailMarkdown(tk)
					}
				}
			}
			return "## " + item.Label + "\n\n" + item.Description + "\n"
		},
		Hint: func(n int) string {
			if n == 0 {
				return s.trUI("no tasks or todos yet · task_create / todo_write populate this board · esc close")
			}
			return fmt.Sprintf("%d items \u00b7 enter toggle done \u00b7 ctrl+i in progress \u00b7 esc close", n)
		},
		OnSelect: func(pl *listPanelState, item widgets.SelectItem, _ int) {
			if !strings.HasPrefix(item.ID, "task:") {
				return
			}
			id := strings.TrimPrefix(item.ID, "task:")
			next := "completed"
			if s.opts.TaskProvider != nil {
				for _, tk := range s.opts.TaskProvider() {
					if tk.ID == id && strings.EqualFold(tk.Status, "completed") {
						next = "pending"
						break
					}
				}
			}
			s.setTaskStatus(pl, id, next)
		},
		OnKey: func(pl *listPanelState, ev *core.KeyEvent) bool {
			if ev.Key != core.KeyRune || ev.Mods&core.ModCtrl == 0 {
				return false
			}
			item, ok := pl.selected()
			if !ok || !strings.HasPrefix(item.ID, "task:") {
				return false
			}
			id := strings.TrimPrefix(item.ID, "task:")
			switch ev.Rune {
			case 'd', 'D':
				next := "completed"
				for _, tk := range s.opts.TaskProvider() {
					if tk.ID == id && strings.EqualFold(tk.Status, "completed") {
						next = "pending"
						break
					}
				}
				s.setTaskStatus(pl, id, next)
				return true
			case 'i', 'I':
				s.setTaskStatus(pl, id, "in_progress")
				return true
			}
			return false
		},
		OnClose: func() { s.tasksPanel = nil },
		Actions: []listPanelAction{
			{
				Label: func(pl *listPanelState) string {
					if item, ok := pl.selected(); ok && strings.HasPrefix(item.ID, "task:") {
						id := strings.TrimPrefix(item.ID, "task:")
						if s.opts.TaskProvider != nil {
							for _, tk := range s.opts.TaskProvider() {
								if tk.ID == id && strings.EqualFold(tk.Status, "completed") {
									return "Reopen"
								}
							}
						}
						return "Complete"
					}
					return "Complete"
				},
				OnClick: func(pl *listPanelState) {
					item, ok := pl.selected()
					if !ok || !strings.HasPrefix(item.ID, "task:") {
						return
					}
					id := strings.TrimPrefix(item.ID, "task:")
					next := "completed"
					for _, tk := range s.opts.TaskProvider() {
						if tk.ID == id && strings.EqualFold(tk.Status, "completed") {
							next = "pending"
						}
					}
					s.setTaskStatus(pl, id, next)
				},
			},
			{
				Label: func(*listPanelState) string { return "In progress" },
				OnClick: func(pl *listPanelState) {
					item, ok := pl.selected()
					if !ok || !strings.HasPrefix(item.ID, "task:") {
						return
					}
					s.setTaskStatus(pl, strings.TrimPrefix(item.ID, "task:"), "in_progress")
				},
			},
		},
	})
}

func (s *Shell) setTaskStatus(pl *listPanelState, id, status string) {
	if s.opts.OnTaskStatus == nil {
		s.toast("Task updates are unavailable", s.theme.Warning)
		return
	}
	if err := s.opts.OnTaskStatus(id, status); err != nil {
		s.toast("Task update failed: "+err.Error(), s.theme.Danger)
		return
	}
	s.toast("Task "+id+" \u2192 "+status, s.theme.Success)
	s.SetStatus("Task " + id + ": " + status)
	if pl != nil {
		pl.refresh(true)
	}
}
