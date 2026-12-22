package tui2

import (
	"strings"

	"github.com/topcheer/go-opentui/core"
)

// composerMode is the current input mode of the composer. The modes mirror
// the legacy TUI: normal chat, shell command, and LAN chat. The prompt glyph
// is the only persistent mode label; no YOU/ASSISTANT/TOOL words are shown.
type composerMode uint8

const (
	composerNormal composerMode = iota
	composerShell
	composerChat
)

const (
	composerShellPlaceholder = "Shell command · Esc exits"
	composerChatPlaceholder  = "LAN chat · @ picks a person · Esc exits"
)

// handleComposerModeKey intercepts the mode-entry keys before the textarea,
// slash completion, or prompt history see them.
func (s *Shell) handleComposerModeKey(ev *core.KeyEvent) bool {
	if s == nil || s.composer == nil || ev == nil {
		return false
	}
	if ev.Key == core.KeyEsc && s.composerMode != composerNormal {
		// Esc applies to the draft first: clear typed text/images, then a
		// second Esc exits the mode. The running turn is untouched until the
		// draft is empty.
		if s.composerHasDraft() {
			s.clearComposerDraft()
			return true
		}
		if s.shellRun != nil && s.shellRun.running {
			s.cancelShellRun()
			return true
		}
		s.exitComposerMode()
		return true
	}
	if ev.Key != core.KeyRune || ev.Mods != 0 {
		return false
	}
	switch s.composerMode {
	case composerNormal:
		switch ev.Rune {
		case '$', '!':
			if strings.TrimSpace(s.composer.Value()) != "" {
				return false
			}
			s.enterComposerMode(composerShell)
			return true
		case '#':
			if strings.TrimSpace(s.composer.Value()) != "" {
				return false
			}
			s.enterComposerMode(composerChat)
			s.prefillLANChatReply()
			return true
		case '@':
			if s.composerAtWordBoundary() {
				s.openMentionPicker()
				return true
			}
		}
	case composerChat:
		if ev.Rune == '@' && s.composerAtWordBoundary() {
			s.openLanChatMentionPicker()
			return true
		}
	case composerShell:
		// Shell mode has no inline picker; '@' is literal shell syntax.
	}
	return false
}

// composerAtWordBoundary reports whether typing '@' should open a picker. It
// avoids hijacking email addresses and other literal uses in the middle of a
// word while still allowing '@' at the start of an empty composer.
func (s *Shell) composerAtWordBoundary() bool {
	value := s.composer.Value()
	if strings.TrimSpace(value) == "" {
		return true
	}
	r := []rune(value)
	if len(r) == 0 {
		return true
	}
	last := r[len(r)-1]
	return last == ' ' || last == '\t' || last == '\n' || last == '(' || last == '[' || last == '{'
}

func (s *Shell) enterComposerMode(mode composerMode) {
	if s == nil || s.composer == nil {
		return
	}
	if s.composerMode == mode {
		return
	}
	if s.running {
		s.toast("Wait for the current response to finish", s.theme.Warning)
		return
	}
	s.composerMode = mode
	s.composer.Clear()
	s.hideSlashSuggestions()
	s.applyComposerModePrompt()
	s.composer.Node.MarkDirty()
	s.app.Focus(s.composer.Node)
}

func (s *Shell) exitComposerMode() {
	if s == nil || s.composerMode == composerNormal {
		return
	}
	s.composerMode = composerNormal
	s.hideSlashSuggestions()
	s.applyComposerModePrompt()
	if s.composer != nil {
		s.refreshComposerPlaceholder()
		s.composer.Node.MarkDirty()
		s.app.Focus(s.composer.Node)
	}
}

func (s *Shell) applyComposerModePrompt() {
	if s.composerPrompt == nil {
		return
	}
	text := "\u276f"
	color := s.theme.Accent
	switch s.composerMode {
	case composerShell:
		text = "$ "
		color = s.theme.Warning
	case composerChat:
		text = "# "
		color = s.theme.Cyan
	}
	s.composerPrompt.SetText(text)
	s.composerPrompt.Style = core.Style{Fg: color, Bold: true, Bg: s.theme.Panel}
	s.composerPrompt.Node.MarkDirty()
	if s.composer != nil {
		s.composer.Placeholder = s.composerModePlaceholder()
		s.composer.Node.MarkDirty()
	}
}

func (s *Shell) composerModePlaceholder() string {
	switch s.composerMode {
	case composerShell:
		return s.trUI(composerShellPlaceholder)
	case composerChat:
		return s.trUI(composerChatPlaceholder)
	default:
		if s.language == "zh" {
			return "输入消息或 /命令…（Enter 发送 · Ctrl+J 换行 · Ctrl+P 命令面板）"
		}
		return composerIdlePlaceholder
	}
}
