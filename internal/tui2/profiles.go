package tui2

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/topcheer/go-opentui/widgets"
)

// ProfileInfo describes one config profile shown by the profile switcher.
type ProfileInfo struct {
	Name   string
	Path   string
	Active bool
}

// OpenProfiles opens the config-profile switcher. Selecting a profile invokes
// OnProfileSelect, which in production restarts the TUI with that config.
func (s *Shell) OpenProfiles() {
	if s.liveTopLayer() != nil || s.approval != nil {
		return
	}
	if s.opts.ProfileProvider == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Profile switching is unavailable in this session.")}, true)
		s.SetStatus(s.trUI("Profiles unavailable"))
		return
	}
	s.profiles = s.opts.ProfileProvider()
	s.openListPanel(listPanelConfig{
		ID:          "profiles.panel",
		Title:       "Profiles",
		ListTitle:   "Profiles",
		Placeholder: "Filter profiles…",
		Width:       84,
		Items: func(query string) []widgets.SelectItem {
			query = strings.ToLower(strings.TrimSpace(query))
			items := make([]widgets.SelectItem, 0, len(s.profiles))
			for _, p := range s.profiles {
				desc := p.Path
				if p.Active {
					desc = s.trUI("Active") + " · " + desc
				}
				hay := strings.ToLower(p.Name + " " + p.Path + " " + desc)
				if query != "" && !strings.Contains(hay, query) {
					continue
				}
				items = append(items, widgets.SelectItem{
					ID:          p.Path,
					Label:       p.Name,
					Description: desc,
					Data:        p.Path,
				})
			}
			return items
		},
		Detail: func(pl *listPanelState, index int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			for _, p := range s.profiles {
				if p.Path != item.ID {
					continue
				}
				lines := []string{
					s.trUI("profile") + ": " + p.Name,
					s.trUI("path") + ": " + p.Path,
				}
				if p.Active {
					lines = append(lines, s.trUI("Active"))
				}
				return strings.Join(lines, "\n")
			}
			return ""
		},
		Hint: func(n int) string {
			label := s.trUI("profiles")
			if n == 1 {
				label = s.trUI("profile")
			}
			return fmt.Sprintf("%d %s · %s · %s", n, label, s.trUI("enter switch (restarts TUI)"), s.trUI("esc close"))
		},
		OnSelect: func(_ *listPanelState, item widgets.SelectItem, index int) {
			s.switchProfile(item.ID)
		},
		Actions: []listPanelAction{
			{
				Label: func(*listPanelState) string { return "Switch" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.switchProfile(item.ID)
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

func (s *Shell) switchProfile(path string) {
	path = filepath.Clean(strings.TrimSpace(path))
	if path == "" || path == "." {
		return
	}
	if path == filepath.Clean(s.opts.ActiveProfile) {
		s.toast(s.trUI("Already in this profile"), s.theme.Muted)
		return
	}
	if s.opts.OnProfileSelect == nil {
		s.toast(s.trUI("Profile switching is unavailable in this session."), s.theme.Warning)
		return
	}
	if err := s.opts.OnProfileSelect(path); err != nil {
		s.toast(fmt.Sprintf(s.trUI("Switch failed: %s"), err.Error()), s.theme.Danger)
		return
	}
	s.opts.ActiveProfile = path
	name := filepath.Base(path)
	for i := range s.profiles {
		s.profiles[i].Active = s.profiles[i].Path == path
		if s.profiles[i].Path == path {
			name = s.profiles[i].Name
		}
	}
	msg := fmt.Sprintf(s.trUI("Switched to %s"), name)
	s.toast(msg, s.theme.Success)
	// D4 (S4#54): the same notice reaches the mobile share, without a row.
	s.ProjectSystemLine(msg)
}
