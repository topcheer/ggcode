package tui2

import (
	"fmt"
	"sync/atomic"

	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/go-opentui/widgets"
)

// updateApplyInflight serialises OnUpdateApply, which downloads the release
// binary and can run for minutes. It is package-level on purpose: production
// runs one Shell per process, and a Shell field would widen this fix into
// shell.go, which another in-flight branch is editing.
var updateApplyInflight atomic.Bool

// OpenUpdateReview shows the current -> latest version and asks for
// confirmation before the existing prepare + exec-restart path runs.
func (s *Shell) OpenUpdateReview(review UpdateReview) {
	if s.updatePanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	status := s.trUI("No update available.")
	if review.HasUpdate {
		status = s.trUI("Update available.")
	}
	notes := review.Notes
	if notes == "" {
		notes = s.trUI("Release notes are not available in this build.")
	}
	// The body and the titles go through trUI (#6235 L1 (2)): only status used
	// to, so zh users read "删除失败"-style mixed screens here too.
	detail := fmt.Sprintf(s.trUI("## %s\n\nCurrent version: **%s**\n\nLatest version: **%s**\n\n%s"), status, review.CurrentVersion, review.LatestVersion, notes)
	// confirmApply is the Confirm button and Enter (the hint names both).
	confirmApply := func(pl *listPanelState) {
		if s.opts.OnUpdateApply == nil {
			s.toast(s.trUI("Update apply is unavailable"), s.theme.Warning)
			return
		}
		// OnUpdateApply downloads the binary before it returns, so it must
		// not run inside the click handler: the UI thread would freeze for
		// the whole download. Close the panel at once, hand the download to
		// a safego goroutine and apply the result back on the UI thread.
		if !updateApplyInflight.CompareAndSwap(false, true) {
			s.toast(s.trUI("Update download already in progress"), s.theme.Warning)
			return
		}
		apply := s.opts.OnUpdateApply
		pl.close()
		// Exact catalog keys: SetStatus translates them itself and keeps
		// the key in statusRaw for SetLanguage to re-translate, so no
		// inner trUI here (F3 #6280 note 2, the lifecycle.go rule) - in a
		// non-English shell the translated text is what statusRaw held,
		// and a live /lang switch left the line in the old language.
		s.SetStatus("Downloading update…")
		safego.Go("tui2-update-apply", func() {
			// Reset on every exit path (including a recovered panic) so a
			// failed download can be retried.
			defer updateApplyInflight.Store(false)
			result, err := apply()
			s.ui(func() {
				if err != nil {
					// The entry is formatted after translating, so its trUI stays.
					s.appendEntry(&Entry{Kind: EntryError, Text: fmt.Sprintf(s.trUI("Update failed: %s"), err.Error())}, true)
					s.toast(s.trUI("Update failed"), s.theme.Danger) // toast() renders verbatim: trUI required
					s.SetStatus("Update failed")
					return
				}
				if result != "" {
					s.appendEntry(&Entry{Kind: EntrySystem, Text: result}, true)
				}
				// The update is prepared (a restart applies it): the sidebar's
				// pending-release row goes with it (S6#60).
				s.SetUpdateHint("", "")
				s.SetStatus("Update prepared")
			})
		})
	}
	s.updatePanel = s.openListPanel(listPanelConfig{
		ID:          "update.review",
		Title:       s.trUI("Update Review"),
		ListTitle:   s.trUI("Update"),
		Placeholder: "Filter update details…",
		Width:       90,
		Items: func(string) []widgets.SelectItem {
			return []widgets.SelectItem{{ID: "update", Label: status, Description: review.CurrentVersion + " -> " + review.LatestVersion}}
		},
		DetailMarkdown: func(*listPanelState, int) string { return detail },
		Hint:           func(int) string { return s.trUI("enter confirm apply · esc cancel") },
		OnSelect:       func(pl *listPanelState, _ widgets.SelectItem, _ int) { confirmApply(pl) },
		Actions: []listPanelAction{
			{
				Label:   func(*listPanelState) string { return s.trUI("Confirm") },
				OnClick: confirmApply,
			},
			{
				Label:   func(*listPanelState) string { return s.trUI("Cancel") },
				OnClick: func(pl *listPanelState) { pl.close() },
			},
		},
		OnClose: func() { s.updatePanel = nil },
	})
}
