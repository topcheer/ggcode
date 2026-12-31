package tui2

import (
	"fmt"
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

const maxPromptHistory = 200

// recordHistory stores an accepted prompt for Ctrl+R recall. Consecutive
// duplicates are collapsed and old entries are trimmed.
func (s *Shell) recordHistory(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if n := len(s.history); n > 0 && s.history[n-1] == text {
		return
	}
	s.history = append(s.history, text)
	if len(s.history) > maxPromptHistory {
		s.history = append([]string(nil), s.history[len(s.history)-maxPromptHistory:]...)
	}
}

// resetHistoryFromMessages rebuilds recall history from a session transcript.
// Turns the host injected rather than the human typed stay out of the recall
// list (isAutoInjectedPrompt), like the legacy TUI's restoreHistoryFromMessages.
func (s *Shell) resetHistoryFromMessages(msgs []Message) {
	s.history = nil
	for _, m := range msgs {
		if !strings.EqualFold(strings.TrimSpace(m.Role), "user") || isAutoInjectedPrompt(m) {
			continue
		}
		s.recordHistory(m.Text)
	}
}

// isAutoInjectedPrompt reports whether a stored user turn was written by the
// runtime rather than typed by the human: a user message carrying a non-human
// Origin ("" is unknown - older transcripts - and stays recallable), or one
// of the bracket-tagged notices the host injects as user turns ("[cron]
// firing ...", "[LAN Chat] <nick>: ...", queued-prompt and compaction notices)
// or an advisory prefix. The bracket rule is the legacy TUI's
// (isAutoInjectedUserMessage): a leading "[" closed within the first 50
// bytes, on a text of at least 20 bytes, so a short "[WIP] why?" the human
// typed is still recalled.
func isAutoInjectedPrompt(m Message) bool {
	if origin := strings.TrimSpace(m.Origin); origin != "" && origin != humanTurnOrigin {
		return true
	}
	return isAutoInjectedUserText(m.Text)
}

func isAutoInjectedUserText(text string) bool {
	text = strings.TrimSpace(text)
	if len(text) < 20 {
		return false
	}
	if text[0] == '[' {
		head := text
		if len(head) > 50 {
			head = head[:50]
		}
		if strings.Contains(head, "]") {
			return true
		}
	}
	for _, phrase := range []string{
		"Code quality advisory:",
		"Before finishing:",
		"Before finishing your request",
		"You are entering autopilot mode",
		"You are in autopilot mode",
	} {
		if strings.HasPrefix(text, phrase) {
			return true
		}
	}
	return false
}

// OpenHistory opens the prompt-history picker unless another modal is active.
func (s *Shell) OpenHistory() {
	if s.historyOpen || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	s.historyOpen = true
	th := s.theme
	cleanup := func() {
		s.historyOpen = false
		s.historyDLG = nil
		s.historyIn = nil
		s.historySel = nil
		s.historyHint = nil
		s.historyHits = nil
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "history",
		Title:       s.trUI("Prompt history"),
		Width:       68,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	filter := widgets.NewInput("history.filter", widgets.InputOptions{
		Style:       core.Style{Bg: th.Panel, Fg: th.Text},
		FocusStyle:  core.Style{Bg: th.Panel, Fg: th.Text},
		CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg},
		Placeholder: s.trUI("Filter earlier prompts\u2026"),
		OnChange:    s.filterHistory,
		OnSubmit:    func(string) { s.loadSelectedHistory() },
		OnCancel:    func() { dlg.Close() },
	})
	sel := widgets.NewSelect("history.list", widgets.SelectOptions{
		Style:         core.Style{Fg: th.Text},
		SelectedStyle: core.Style{Bg: th.AccentSoft, Fg: th.Text, Bold: true},
		HoverStyle:    core.Style{Bg: th.Hover},
		Description:   core.Style{Fg: th.Muted},
		Padding:       core.Symmetric(0, 1),
		MaxVisible:    8,
		OnSelect: func(item widgets.SelectItem, index int) {
			s.loadSelectedHistory()
		},
	})
	origFilterKey := filter.Node.KeyFunc
	filter.Node.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		switch ev.Key {
		case core.KeyUp, core.KeyDown, core.KeyHome, core.KeyEnd:
			if sel.Node.KeyFunc != nil && sel.Node.KeyFunc(sel.Node, ev) {
				return true
			}
		}
		if origFilterKey != nil {
			return origFilterKey(n, ev)
		}
		return false
	}
	dlg.Body.Style.Gap = 1
	dlg.Body.AddChild(filter.Node)
	dlg.Body.AddChild(sel.Node)
	hint := widgets.NewText("history.hint", widgets.TextOptions{
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	dlg.Footer.AddChild(hint.Node)

	s.historyDLG = dlg
	s.historyIn = filter
	s.historySel = sel
	s.historyHint = hint
	s.filterHistory("")
	r := route.Route{Kind: route.Dialog, ID: "history"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: filter.Node, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}

func historyPromptLabel(text string) string {
	first := strings.TrimSpace(strings.Split(text, "\n")[0])
	if first == "" {
		first = strings.TrimSpace(text)
	}
	return textutil.Truncate(first, 52, "\u2026")
}

func historyPromptMeta(text string) string {
	lines := strings.Count(text, "\n") + 1
	chars := len([]rune(text))
	if lines > 1 {
		return fmt.Sprintf("%d lines \u00b7 %d chars", lines, chars)
	}
	return fmt.Sprintf("%d chars", chars)
}

func (s *Shell) filterHistory(query string) {
	if s.historySel == nil {
		return
	}
	q := strings.ToLower(strings.TrimSpace(query))
	s.historyHits = nil
	items := make([]widgets.SelectItem, 0)
	for i := len(s.history) - 1; i >= 0; i-- {
		text := s.history[i]
		if q != "" && !strings.Contains(strings.ToLower(text), q) {
			continue
		}
		s.historyHits = append(s.historyHits, i)
		desc := historyPromptMeta(text)
		if q != "" {
			desc = searchSnippet(text, q, 56)
		}
		items = append(items, widgets.SelectItem{
			ID:          fmt.Sprintf("history-%d", i),
			Label:       historyPromptLabel(text),
			Description: desc,
		})
	}
	s.historySel.SetItems(items)
	if s.historyHint != nil {
		switch {
		case len(s.history) == 0:
			s.historyHint.SetText(s.trUI("No prompt history yet · esc close"))
		case q == "":
			s.historyHint.SetText(fmt.Sprintf("%d %s · %s · %s · %s", len(items), s.trUI("prompts"), s.trUI("↑↓ navigate"), s.trUI("enter recall"), s.trUI("esc close")))
		case len(items) == 0:
			s.historyHint.SetText(s.trUI("No matching prompts · esc close"))
		case len(items) == 1:
			s.historyHint.SetText("1 " + s.trUI("prompt") + " · " + s.trUI("enter recall") + " · " + s.trUI("esc close"))
		default:
			s.historyHint.SetText(fmt.Sprintf("%d %s · %s · %s · %s", len(items), s.trUI("prompts"), s.trUI("↑↓ navigate"), s.trUI("enter recall"), s.trUI("esc close")))
		}
	}
}

// loadSelectedHistory puts the chosen prompt into the composer for editing.
func (s *Shell) loadSelectedHistory() {
	if s.historySel == nil || s.historyDLG == nil || len(s.historyHits) == 0 {
		return
	}
	idx := s.historySel.SelectedIndex()
	if idx < 0 || idx >= len(s.historyHits) {
		return
	}
	text := s.history[s.historyHits[idx]]
	dlg := s.historyDLG
	dlg.Close()
	if s.composer != nil {
		s.composer.SetValue(text)
		s.composer.Node.MarkDirty()
		s.onComposerChange(text)
	}
	s.app.Focus(s.composer.Node)
	s.SetStatus("Recalled prompt \u00b7 edit or enter to send")
}
