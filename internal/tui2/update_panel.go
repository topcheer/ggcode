package tui2

import (
	"fmt"

	"github.com/topcheer/go-opentui/widgets"
)

// OpenUpdateReview shows the current -> latest version and asks for
// confirmation before the existing prepare + exec-restart path runs.
func (s *Shell) OpenUpdateReview(review UpdateReview) {
	if s.updatePanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	status := "No update available."
	if review.HasUpdate {
		status = "Update available."
	}
	notes := review.Notes
	if notes == "" {
		notes = "Release notes are not available in this build."
	}
	detail := fmt.Sprintf("## %s\n\nCurrent version: **%s**\n\nLatest version: **%s**\n\n%s", status, review.CurrentVersion, review.LatestVersion, notes)
	s.updatePanel = s.openListPanel(listPanelConfig{
		ID:          "update.review",
		Title:       "Update Review",
		ListTitle:   "Update",
		Placeholder: "Filter update details…",
		Width:       90,
		Items: func(string) []widgets.SelectItem {
			return []widgets.SelectItem{{ID: "update", Label: status, Description: review.CurrentVersion + " -> " + review.LatestVersion}}
		},
		DetailMarkdown: func(*listPanelState, int) string { return detail },
		Hint:           func(int) string { return s.trUI("confirm apply · esc cancel") },
		Actions: []listPanelAction{
			{
				Label: func(*listPanelState) string { return "Confirm" },
				OnClick: func(pl *listPanelState) {
					if s.opts.OnUpdateApply == nil {
						s.toast("Update apply is unavailable", s.theme.Warning)
						return
					}
					result, err := s.opts.OnUpdateApply()
					if err != nil {
						s.appendEntry(&Entry{Kind: EntryError, Text: "Update failed: " + err.Error()}, true)
						s.toast("Update failed", s.theme.Danger)
						return
					}
					if result != "" {
						s.appendEntry(&Entry{Kind: EntrySystem, Text: result}, true)
					}
					pl.close()
				},
			},
			{
				Label:   func(*listPanelState) string { return "Cancel" },
				OnClick: func(pl *listPanelState) { pl.close() },
			},
		},
		OnClose: func() { s.updatePanel = nil },
	})
}
