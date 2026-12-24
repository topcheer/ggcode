package tui2

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/topcheer/go-opentui/widgets"
)

// WorkspaceInfo describes one recent workspace shown by the workspace switcher.
type WorkspaceInfo struct {
	Path     string
	Name     string
	Sessions int
	LastUsed time.Time
	Active   bool
}

// OpenWorkspaces opens the workspace switcher. Selecting a workspace invokes
// OnWorkspaceSelect, which in production restarts the TUI in that directory.
func (s *Shell) OpenWorkspaces() {
	if s.liveTopLayer() != nil || s.approval != nil {
		return
	}
	if s.opts.WorkspaceProvider == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Workspace switching is unavailable in this session.")}, true)
		s.SetStatus(s.trUI("Workspace unavailable"))
		return
	}
	s.workspaces = s.opts.WorkspaceProvider()
	s.openListPanel(listPanelConfig{
		ID:          "workspaces.panel",
		Title:       "Workspaces",
		ListTitle:   "Workspaces",
		Placeholder: "Filter workspaces…",
		Width:       88,
		Items: func(query string) []widgets.SelectItem {
			query = strings.ToLower(strings.TrimSpace(query))
			items := make([]widgets.SelectItem, 0, len(s.workspaces))
			for _, w := range s.workspaces {
				name := w.Name
				if name == "" {
					name = filepath.Base(w.Path)
				}
				desc := w.Path
				if w.Sessions > 0 {
					label := s.trUI("sessions")
					if w.Sessions == 1 {
						label = s.trUI("session count")
					}
					desc = fmt.Sprintf("%d %s · %s", w.Sessions, label, w.Path)
				}
				if w.Active {
					desc = s.trUI("Active") + " · " + desc
				}
				hay := strings.ToLower(w.Path + " " + name + " " + desc)
				if query != "" && !strings.Contains(hay, query) {
					continue
				}
				items = append(items, widgets.SelectItem{
					ID:          w.Path,
					Label:       name,
					Description: desc,
					Data:        w.Path,
				})
			}
			return items
		},
		Detail: func(pl *listPanelState, index int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			for _, w := range s.workspaces {
				if w.Path != item.ID {
					continue
				}
				lines := []string{
					s.trUI("path") + ": " + w.Path,
					fmt.Sprintf("%s: %d", s.trUI("sessions"), w.Sessions),
				}
				if !w.LastUsed.IsZero() {
					lines = append(lines, s.trUI("last used")+": "+w.LastUsed.Format("2006-01-02 15:04"))
				}
				if w.Active {
					lines = append(lines, s.trUI("Active"))
				}
				return strings.Join(lines, "\n")
			}
			return ""
		},
		Hint: func(n int) string {
			return fmt.Sprintf("%d %s · %s · %s", n, s.trUI("workspaces"), s.trUI("enter switch (restarts TUI)"), s.trUI("esc close"))
		},
		OnSelect: func(_ *listPanelState, item widgets.SelectItem, index int) {
			s.switchWorkspace(item.ID)
		},
		Actions: []listPanelAction{
			{
				Label: func(*listPanelState) string { return "Switch" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.switchWorkspace(item.ID)
					}
				},
			},
			{
				Label: func(*listPanelState) string { return "Copy path" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						if s.app.CopyText(item.ID) {
							s.toast(s.trUI("Path copied"), s.theme.Success)
						}
					}
				},
			},
		},
	})
}

func (s *Shell) switchWorkspace(path string) {
	path = filepath.Clean(strings.TrimSpace(path))
	if path == "" || path == "." {
		return
	}
	if path == filepath.Clean(s.opts.ActiveWorkspace) {
		s.toast(s.trUI("Already in this workspace"), s.theme.Muted)
		return
	}
	if s.opts.OnWorkspaceSelect == nil {
		s.toast(s.trUI("Workspace switching is unavailable in this session."), s.theme.Warning)
		return
	}
	if err := s.opts.OnWorkspaceSelect(path); err != nil {
		s.toast(fmt.Sprintf(s.trUI("Switch failed: %s"), err.Error()), s.theme.Danger)
		return
	}
	s.opts.ActiveWorkspace = path
	for i := range s.workspaces {
		s.workspaces[i].Active = s.workspaces[i].Path == path
	}
	msg := fmt.Sprintf(s.trUI("Switched to %s"), filepath.Base(path))
	s.toast(msg, s.theme.Success)
	// D4 (S4#54): the same notice reaches the mobile share, without a row.
	s.ProjectSystemLine(msg)
}
