package tui2

import (
	"fmt"
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/widgets"
)

// OpenSessions opens a searchable session switcher.
func (s *Shell) OpenSessions() {
	s.openSessions("")
}

// openSessions opens the switcher with query pre-filled in the filter box ("
// for every session): /resume <text> with several matches enters this way, so
// the list shows what matched and the box explains why.
func (s *Shell) openSessions(query string) {
	if s.sessionsPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	p := s.openListPanel(listPanelConfig{
		ID:           "sessions.panel",
		Title:        fmt.Sprintf("Sessions (%d)", len(s.sessions)),
		InitialQuery: query,
		Placeholder:  "Filter sessions by title, preview, model or id\u2026",
		Width:        82,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			items := make([]widgets.SelectItem, 0, len(s.sessions))
			for _, sess := range s.sessions {
				hay := strings.ToLower(sess.ID + " " + sess.Title + " " + sess.Detail + " " + sess.Preview + " " + strings.Join(sess.Tags, " "))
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
				if sess.Locked {
					label = sessionLockMarker + " " + label
				}
				if sess.ID == s.activeSess {
					label += "  (current)"
				}
				desc := sess.Detail
				if sess.Locked {
					if badge := s.sessionLockBadge(sess); badge != "" {
						if desc != "" {
							desc = badge + " \u00b7 " + desc
						} else {
							desc = badge
						}
					}
				}
				if len(sess.Tags) > 0 {
					desc = "#" + strings.Join(sess.Tags, " #") + " \u00b7 " + desc
				}
				items = append(items, widgets.SelectItem{ID: sess.ID, Label: label, Description: desc})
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
				if strings.TrimSpace(sess.Preview) != "" {
					lines = append(lines, "preview: "+compactOneLine(sess.Preview, 120))
				}
				if len(sess.Tags) > 0 {
					lines = append(lines, "tags: "+strings.Join(sess.Tags, ", "))
				}
				if sess.Detail != "" {
					lines = append(lines, "detail: "+sess.Detail)
				}
				if sess.Pinned {
					lines = append(lines, "pinned: yes")
				}
				if sess.Locked {
					lines = append(lines, "locked: "+s.sessionLockMessage(sess.LockHolderPID, sess.LockHolderSuspended))
				}
				return strings.Join(lines, "\n")
			}
			return ""
		},
		DetailMarkdown: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			for _, sess := range s.sessions {
				if sess.ID == item.ID {
					return sessionDetailMarkdown(sess)
				}
			}
			return ""
		},
		Hint: func(n int) string {
			if len(s.sessions) == 0 {
				return s.trUI("no sessions · esc close")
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
			{
				Label: func(pl *listPanelState) string {
					if item, ok := pl.selected(); ok {
						for _, sess := range s.sessions {
							if sess.ID == item.ID && sess.Pinned {
								return "Unpin"
							}
						}
					}
					return "Pin"
				},
				OnClick: func(pl *listPanelState) {
					item, ok := pl.selected()
					if !ok {
						return
					}
					pinned := false
					for _, sess := range s.sessions {
						if sess.ID == item.ID && sess.Pinned {
							pinned = true
						}
					}
					if s.SetSessionPinnedByID(item.ID, !pinned) {
						pl.refresh(true)
					}
				},
			},
			{
				Label: func(*listPanelState) string { return "Rename" },
				OnClick: func(pl *listPanelState) {
					item, ok := pl.selected()
					if !ok {
						return
					}
					title := ""
					for _, sess := range s.sessions {
						if sess.ID == item.ID {
							title = sess.Title
							break
						}
					}
					pl.close()
					s.openRenameSessionFor(item.ID, title)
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
	// The navigator pop can still be settling when close returns; allow this
	// switch to proceed even if the picker is briefly reported as the live
	// layer. Public SelectSession keeps its overlay guard.
	//
	// Keep the picker open when the switch is rejected (for example a session
	// locked by another instance) so the warning stays visible and the user
	// can immediately pick another row.
	if s.selectSession(id, true) {
		pl.close()
	}
}
