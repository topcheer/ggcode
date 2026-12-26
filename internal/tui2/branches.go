package tui2

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/topcheer/go-opentui/widgets"
)

// branchSession forks (or rewinds) the active session through OnSessionBranch
// and switches the shell to the resulting session in place.
func (s *Shell) branchSession(rewind bool, arg string) {
	if s.running {
		s.toast(s.trUI("Run in progress · esc to cancel"), s.theme.Warning)
		return
	}
	if s.compacting {
		s.toast(s.trUI("Compacting context · please wait"), s.theme.Warning)
		return
	}
	if s.opts.OnSessionBranch == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Branching is unavailable in this session."}, true)
		s.SetStatus("Branching unavailable")
		return
	}
	dropRounds := 0
	if rewind {
		dropRounds = 1
	}
	if strings.TrimSpace(arg) != "" {
		n, err := strconv.Atoi(strings.TrimSpace(arg))
		if err != nil || n < 0 || (rewind && n < 1) {
			s.appendEntry(&Entry{Kind: EntryError, Text: "Usage: /branch [N] or /rewind [N] (N must be a positive turn count)"}, true)
			s.SetStatus("Invalid branch count")
			return
		}
		dropRounds = n
	}
	res, err := s.opts.OnSessionBranch(dropRounds, rewind)
	if err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Branch failed: " + err.Error()}, true)
		s.SetStatus("Branch failed")
		return
	}
	if res.Summary.ID == "" {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Branch failed: no session returned"}, true)
		s.SetStatus("Branch failed")
		return
	}
	// Insert/replace the summary at the top and switch active session.
	filtered := make([]SessionSummary, 0, len(s.sessions)+1)
	filtered = append(filtered, res.Summary)
	for _, sess := range s.sessions {
		if sess.ID != res.Summary.ID {
			filtered = append(filtered, sess)
		}
	}
	s.sessions = filtered
	s.activeSess = res.Summary.ID
	s.opts.SessionName = res.Summary.Title
	s.SetMessages(res.Messages)
	// The host's share rebind (and anything else that snapshots the session)
	// runs only now, with the branched session's transcript in place.
	if cb := s.opts.OnSessionBranchLoaded; cb != nil {
		cb()
	}
	s.rebuildSidebar()
	s.updateHeader()
	s.SetStatus(fmt.Sprintf(s.trUI("Switched to %s"), res.Summary.Title))
	s.toast("Created "+res.Summary.Title, s.theme.Success)
}

func (s *Shell) switchBranchByID(id string) {
	if id == "" {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Usage: /branch-switch <session-id> (see /branches for IDs)"}, true)
		s.SetStatus("Missing branch id")
		return
	}
	if id == s.activeSess {
		s.SetStatus("Already in this session")
		return
	}
	// selectSession refuses a switch while a turn runs, but that guard only
	// covers the in-list path below; the direct OnSessionSelect call for a
	// branch outside the sidebar would DetachSession + ag.Clear() under the
	// running backend. Refuse up front, for both paths, like /branch does.
	if s.running {
		s.toast(s.trUI("Run in progress \u00b7 esc to cancel"), s.theme.Warning)
		return
	}
	if s.compacting {
		s.toast(s.trUI("Compacting context \u00b7 please wait"), s.theme.Warning)
		return
	}
	for _, sess := range s.sessions {
		if sess.ID == id {
			s.SelectSession(id)
			return
		}
	}
	if cb := s.opts.OnSessionSelect; cb != nil {
		if err := cb(id); err != nil {
			s.appendEntry(&Entry{Kind: EntryError, Text: "Branch switch failed: " + err.Error()}, true)
			s.SetStatus("Branch switch failed")
		}
		return
	}
	s.appendEntry(&Entry{Kind: EntryError, Text: "Branch not found: " + id}, true)
	s.SetStatus("Branch not found")
}

// OpenBranches lists the current session's parent, siblings and children.
func (s *Shell) OpenBranches() {
	if s.branchesPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	if s.opts.OnSessionBranches == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Branch listing is unavailable in this session."}, true)
		s.SetStatus("Branches unavailable")
		return
	}
	s.branchesPanel = s.openListPanel(listPanelConfig{
		ID:          "branches.panel",
		Title:       "Branches",
		Placeholder: "Filter branches by title, relation or id…",
		Width:       88,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			infos := s.opts.OnSessionBranches()
			items := make([]widgets.SelectItem, 0, len(infos))
			for _, info := range infos {
				hay := strings.ToLower(info.ID + " " + info.Title + " " + info.Detail + " " + info.Relation)
				if q != "" && !strings.Contains(hay, q) {
					continue
				}
				title := info.Title
				if title == "" {
					title = info.ID
				}
				prefix := ""
				if info.Current {
					prefix = "● "
				}
				label := prefix + title
				if info.Relation != "" {
					label += " · " + info.Relation
				}
				items = append(items, widgets.SelectItem{ID: info.ID, Label: label, Description: compactOneLine(info.Detail, 62)})
			}
			return items
		},
		Detail: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			for _, info := range s.opts.OnSessionBranches() {
				if info.ID != item.ID {
					continue
				}
				lines := []string{"session: " + info.ID}
				if info.Title != "" {
					lines = append(lines, "title: "+info.Title)
				}
				if info.Relation != "" {
					lines = append(lines, "relation: "+info.Relation)
				}
				if info.Detail != "" {
					lines = append(lines, "detail: "+info.Detail)
				}
				if info.Current {
					lines = append(lines, "current: yes")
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
			for _, info := range s.opts.OnSessionBranches() {
				if info.ID == item.ID {
					return s.branchDetailMarkdown(info)
				}
			}
			return ""
		},
		Hint: func(n int) string { return fmt.Sprintf("%d branches · enter switch · esc close", n) },
		OnSelect: func(pl *listPanelState, item widgets.SelectItem, _ int) {
			s.switchBranchFromPanel(pl, item)
		},
		Actions: []listPanelAction{
			{
				Label: func(*listPanelState) string { return "Switch" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.switchBranchFromPanel(pl, item)
					}
				},
			},
		},
		OnClose: func() { s.branchesPanel = nil },
	})
}

func (s *Shell) switchBranchFromPanel(pl *listPanelState, item widgets.SelectItem) {
	id := item.ID
	// Same guard as switchBranchByID, before the panel closes: a running
	// turn must not lose its session to the direct OnSessionSelect path.
	if s.running {
		s.toast(s.trUI("Run in progress \u00b7 esc to cancel"), s.theme.Warning)
		return
	}
	if s.compacting {
		s.toast(s.trUI("Compacting context \u00b7 please wait"), s.theme.Warning)
		return
	}
	pl.close()
	if id == s.activeSess {
		return
	}
	for _, sess := range s.sessions {
		if sess.ID == id {
			s.SelectSession(id)
			return
		}
	}
	if cb := s.opts.OnSessionSelect; cb != nil {
		if err := cb(id); err != nil {
			s.appendEntry(&Entry{Kind: EntryError, Text: "Branch switch failed: " + err.Error()}, true)
			s.SetStatus("Branch switch failed")
		}
	}
}
