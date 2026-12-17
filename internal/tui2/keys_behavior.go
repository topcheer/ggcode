package tui2

import (
	"strings"
	"time"

	"github.com/topcheer/go-opentui/core"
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
	if s.shellRun != nil && s.shellRun.running {
		s.cancelShellRun()
		s.SetStatus("Shell command cancelled")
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

// handleComposerHistoryKey lets Up/Down recall submitted prompts when the
// composer is empty (or while browsing history). Slash completion gets first
// refusal via handleSlashNavKey, so command suggestions still navigate.
func (s *Shell) handleComposerHistoryKey(ev *core.KeyEvent) bool {
	if s.composer == nil || len(s.history) == 0 || ev.Mods != 0 {
		return false
	}
	switch ev.Key {
	case core.KeyUp:
		if s.historyNav < 0 {
			if strings.TrimSpace(s.composer.Value()) != "" {
				return false
			}
			s.historyNav = len(s.history) - 1
		} else if s.historyNav > 0 {
			s.historyNav--
		} else {
			return true
		}
		s.loadHistoryAt(s.historyNav)
		return true
	case core.KeyDown:
		if s.historyNav < 0 {
			return false
		}
		if s.historyNav < len(s.history)-1 {
			s.historyNav++
			s.loadHistoryAt(s.historyNav)
			return true
		}
		s.historyNav = -1
		s.historyLoading = true
		s.composer.SetValue("")
		s.historyLoading = false
		s.hideSlashSuggestions()
		return true
	}
	return false
}

func (s *Shell) loadHistoryAt(i int) {
	if i < 0 || i >= len(s.history) {
		return
	}
	s.historyLoading = true
	s.composer.SetValue(s.history[i])
	s.historyLoading = false
	s.hideSlashSuggestions()
	s.NodeMarkDirty()
}

func (s *Shell) NodeMarkDirty() {
	if s.composer != nil {
		s.composer.Node.MarkDirty()
	}
}
