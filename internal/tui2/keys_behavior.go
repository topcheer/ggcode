package tui2

import (
	"time"
)

const interruptConfirmWindow = 2 * time.Second

// handleInterrupt implements the Ctrl+C state machine:
//   - any open panel/modal: one Ctrl+C closes it and returns to the main view
//   - a running turn: first Ctrl+C arms a cancel, second within the window
//     cancels the run (and queued follow-ups)
//   - idle: first Ctrl+C arms quit, second within the window exits the TUI
func (s *Shell) handleInterrupt() {
	if s.liveTopLayer() != nil {
		s.confirmAction = ""
		s.confirmUntil = time.Time{}
		s.app.CloseTopLayer()
		s.SetStatus("Ready")
		return
	}
	now := time.Now()
	want := "quit"
	if s.running || s.compacting {
		want = "cancel"
	}
	if s.confirmAction == want && now.Before(s.confirmUntil) {
		s.confirmAction = ""
		s.confirmUntil = time.Time{}
		if want == "cancel" {
			if s.running {
				s.CancelRun()
				s.SetStatus("Cancelling\u2026")
				return
			}
			if s.compacting {
				s.toast("Compaction is still running", s.theme.Warning)
				return
			}
		}
		if s.running {
			s.CancelRun()
		}
		s.app.Quit()
		return
	}
	s.confirmAction = want
	s.confirmUntil = now.Add(interruptConfirmWindow)
	if want == "cancel" {
		s.toast("Press Ctrl+C again to stop the run", s.theme.Warning)
		s.SetStatus("Press Ctrl+C again to stop\u2026")
		return
	}
	s.toast("Press Ctrl+C again to quit", s.theme.Warning)
	s.SetStatus("Press Ctrl+C again to quit")
}
