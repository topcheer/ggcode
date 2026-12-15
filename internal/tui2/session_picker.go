package tui2

import (
	"fmt"
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/widgets"
)

// OpenSessions opens a searchable session switcher.
func (s *Shell) OpenSessions() {
	if s.sessionsPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	p := s.openListPanel(listPanelConfig{
		ID:          "sessions.panel",
		Title:       fmt.Sprintf("Sessions (%d)", len(s.sessions)),
		Placeholder: "Filter sessions by title, model or id\u2026",
		Width:       82,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			items := make([]widgets.SelectItem, 0, len(s.sessions))
			for _, sess := range s.sessions {
				hay := strings.ToLower(sess.ID + " " + sess.Title + " " + sess.Detail)
				if q != "" && !strings.Contains(hay, q) {
					continue
				}
				label := sess.Title
				if label == "" {
					label = "New session"
				}
				if sess.Pinned {
					label = "\u2605 " + label
				}
				if sess.ID == s.activeSess {
					label += "  (current)"
				}
				items = append(items, widgets.SelectItem{ID: sess.ID, Label: label, Description: sess.Detail})
			}
			return items
		},
		Detail: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			for _, sess := range s.sessions {
				if sess.ID != item.ID {
					continue
				}
				lines := []string{"title: " + sess.Title}
				if sess.Detail != "" {
					lines = append(lines, "detail: "+sess.Detail)
				}
				if sess.Pinned {
					lines = append(lines, "pinned: yes")
				}
				return strings.Join(lines, "\n")
			}
			return ""
		},
		Hint: func(n int) string {
			if len(s.sessions) == 0 {
				return "no sessions \u00b7 esc close"
			}
			return fmt.Sprintf("%d/%d sessions \u00b7 enter switch \u00b7 esc close", n, len(s.sessions))
		},
		OnSelect: func(pl *listPanelState, item widgets.SelectItem, _ int) {
			s.switchSessionFromPicker(pl, item)
		},
		Actions: []listPanelAction{
			{
				Label: func(*listPanelState) string { return "Switch" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.switchSessionFromPicker(pl, item)
					}
				},
			},
		},
		OnClose: func() { s.sessionsPanel = nil },
	})
	s.sessionsPanel = p
}

// suppress unused core import if no key hooks are needed currently.
var _ = core.KeyRune

func (s *Shell) switchSessionFromPicker(pl *listPanelState, item widgets.SelectItem) {
	id := item.ID
	if id == s.activeSess {
		pl.close()
		return
	}
	pl.close()
	s.SelectSession(id)
}
