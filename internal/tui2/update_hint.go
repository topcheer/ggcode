package tui2

import "strings"

// SetUpdateHint shows (or clears) the sidebar's "update available" row. The
// host's startup check calls it with the release it found - current and latest
// version; an empty latest clears it. The legacy TUI kept such a hint in its
// sidebar until the user updated (tui2 retirement S6#60); tui2 only ever landed
// a one-shot system row that scrolled away with the transcript. Safe off the
// UI thread (the check runs on its own goroutine).
func (s *Shell) SetUpdateHint(current, latest string) {
	if s == nil {
		return
	}
	current, latest = strings.TrimSpace(current), strings.TrimSpace(latest)
	if latest == "" {
		current = ""
	}
	s.ui(func() {
		if s.updateHintFrom == current && s.updateHintTo == latest {
			return
		}
		s.updateHintFrom, s.updateHintTo = current, latest
		s.refreshSidebarDashboard()
	})
}

// UpdateHint is the release the sidebar's update row names; latest is "" while
// no update is pending. Read on the UI thread (SetUpdateHint writes there).
func (s *Shell) UpdateHint() (current, latest string) {
	if s == nil {
		return "", ""
	}
	return s.updateHintFrom, s.updateHintTo
}

// openUpdateFromHint is the sidebar row's action: the update review panel for
// the release the startup check found, with no second network round trip on
// the UI thread (Confirm goes through OnUpdateApply, which re-checks while it
// prepares).
func (s *Shell) openUpdateFromHint() {
	if strings.TrimSpace(s.updateHintTo) == "" {
		return
	}
	s.OpenUpdateReview(UpdateReview{
		CurrentVersion: s.updateHintFrom,
		LatestVersion:  s.updateHintTo,
		HasUpdate:      true,
	})
}
