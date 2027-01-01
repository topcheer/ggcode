package tui2

import (
	"strings"
	"time"

	"github.com/topcheer/go-opentui/core"
)

const interruptConfirmWindow = 2 * time.Second

// handleComposerCancel is the composer's Esc action. Esc always applies to
// the draft first: if the composer has text or pending images, clear them and
// leave the running turn alone. Only an empty composer falls through to the
// interrupt state machine, where a running turn needs a second Esc/Ctrl+C.
func (s *Shell) handleComposerCancel() {
	if s == nil {
		return
	}
	if s.composerHasDraft() {
		s.clearComposerDraft()
		return
	}
	if s.handleEscapeBack() {
		return
	}
	s.handleInterrupt()
}

// handleEscapeBack is the Esc state machine of an agent panel under the Room
// (a back action is wired: the "← Room" button). Two Escapes leave the panel
// for the Room - the seat keeps working in the background, nothing is
// cancelled and nothing quits (owner ruling 2027-01-01: double Esc is "back
// to the Room", never /undo and never quit). An open panel/modal still takes
// one Esc to close; Ctrl+C keeps its cancel/quit semantics. Shells without a
// back action - the home screen outside the Room, pickers - fall through to
// the interrupt machine as before. Returns whether Esc was consumed here.
func (s *Shell) handleEscapeBack() bool {
	back := s.backAction()
	if back == nil {
		return false
	}
	if s.opts.IsVisible != nil && !s.opts.IsVisible() {
		return false
	}
	if s.liveTopLayer() != nil {
		s.handleInterrupt() // one Esc closes the open layer, as everywhere
		return true
	}
	now := time.Now()
	if s.confirmAction == "back" && now.Before(s.confirmUntil) {
		s.confirmAction = ""
		s.confirmUntil = time.Time{}
		s.SetStatus("Ready")
		back()
		return true
	}
	s.confirmAction = "back"
	s.confirmUntil = now.Add(interruptConfirmWindow)
	s.toast(s.trUI("Press Esc again to return to the Room"), s.theme.Warning)
	s.SetStatus("Press Esc again to return to the Room…")
	return true
}

// backAction is the "← Room" action the status bar's back button carries:
// the Options one (a seat panel) or the one SetBackAction installed later
// (the home shell shown as a panel under the Room, fleet_ui.go landing).
func (s *Shell) backAction() func() {
	if s == nil {
		return nil
	}
	if s.opts.OnBack != nil {
		return s.opts.OnBack
	}
	if s.backButton != nil && s.backButton.Node.Visible && s.backButton.OnClick != nil {
		return s.backButton.OnClick
	}
	return nil
}

// composerHasDraft reports whether the composer has user-entered content that
// Esc should clear before it can interrupt a running turn.
func (s *Shell) composerHasDraft() bool {
	if s == nil || s.composer == nil {
		return false
	}
	return strings.TrimSpace(s.composer.Value()) != "" || len(s.pendingImages) > 0
}

// clearComposerDraft removes the text and pending images without leaving the
// current composer mode or touching the running turn.
func (s *Shell) clearComposerDraft() {
	if s == nil || s.composer == nil {
		return
	}
	s.composer.Clear()
	if len(s.pendingImages) > 0 {
		s.pendingImages = nil
		s.refreshComposerPlaceholder()
	}
	s.historyNav = -1
	s.hideSlashSuggestions()
	s.SetStatus("Draft cleared")
}

// handleInterrupt implements the Ctrl+C state machine:
//   - any open panel/modal: one Ctrl+C closes it and returns to the main view
//   - a running turn: first Ctrl+C arms a cancel, second within the window
//     cancels the run (and queued follow-ups)
//   - idle: first Ctrl+C arms quit, second within the window exits the TUI
func (s *Shell) handleInterrupt() {
	// The keymap is application-wide and stays bound to the last shell that
	// bound it; under the Room that is a hidden shell (ShowRoom re-binds
	// nothing), and a hidden shell used to swallow the chord before this
	// function ran - Ctrl+C did nothing on the real binary while the test
	// harness, whose shells had no IsVisible, passed (owner report
	// 2026-12-29). Hidden under the Room the chord quits (the fleet host's
	// predicate says so); hidden under another panel it stays a no-op, as
	// the shown panel's own binding owns the chord there.
	hidden := s.opts.IsVisible != nil && !s.opts.IsVisible()
	if hidden && (s.interruptMeansQuit == nil || !s.interruptMeansQuit()) {
		return
	}
	if s.liveTopLayer() != nil {
		s.confirmAction = ""
		s.confirmUntil = time.Time{}
		s.app.CloseTopLayer()
		s.SetStatus("Ready")
		return
	}
	if !hidden && s.shellRun != nil && s.shellRun.running {
		s.cancelShellRun()
		s.SetStatus("Shell command cancelled")
		return
	}
	now := time.Now()
	want := "quit"
	if (s.running || s.compacting) && !(s.interruptMeansQuit != nil && s.interruptMeansQuit()) {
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
				s.toast(s.trUI("Compaction is still running"), s.theme.Warning)
				return
			}
		}
		s.Quit()
		return
	}
	s.confirmAction = want
	s.confirmUntil = now.Add(interruptConfirmWindow)
	if want == "cancel" {
		s.toast(s.trUI("Press Esc or Ctrl+C again to stop the run"), s.theme.Warning)
		s.SetStatus("Press Esc or Ctrl+C again to stop\u2026")
		return
	}
	s.toast(s.trUI("Press Esc or Ctrl+C again to quit"), s.theme.Warning)
	s.SetStatus("Press Esc or Ctrl+C again to quit")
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
