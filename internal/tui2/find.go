package tui2

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// OpenFind opens the transcript search modal unless another modal is active.
func (s *Shell) OpenFind() {
	if s.findOpen || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	s.findOpen = true
	th := s.theme
	cleanup := func() {
		s.findOpen = false
		s.findDLG = nil
		s.findIn = nil
		s.findSel = nil
		s.findHint = nil
		s.findHits = nil
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "find",
		Title:       s.trUI("Find in transcript"),
		Width:       68,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Cyan},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	filter := widgets.NewInput("find.filter", widgets.InputOptions{
		Style:       core.Style{Bg: th.Panel, Fg: th.Text},
		FocusStyle:  core.Style{Bg: th.Panel, Fg: th.Text},
		CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg},
		Placeholder: s.trUI("Search messages, thinking and tool output\u2026"),
		OnChange:    s.filterFind,
		OnSubmit:    func(string) { s.jumpToFindSelection() },
		OnCancel:    func() { dlg.Close() },
	})
	sel := widgets.NewSelect("find.list", widgets.SelectOptions{
		Style:         core.Style{Fg: th.Text},
		SelectedStyle: core.Style{Bg: th.AccentSoft, Fg: th.Text, Bold: true},
		HoverStyle:    core.Style{Bg: th.Hover},
		Description:   core.Style{Fg: th.Muted},
		Padding:       core.Symmetric(0, 1),
		MaxVisible:    8,
		OnSelect: func(item widgets.SelectItem, index int) {
			s.jumpToFindSelection()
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
	hint := widgets.NewText("find.hint", widgets.TextOptions{
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	dlg.Footer.AddChild(hint.Node)

	s.findDLG = dlg
	s.findIn = filter
	s.findSel = sel
	s.findHint = hint
	s.filterFind("")
	r := route.Route{Kind: route.Dialog, ID: "find"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: filter.Node, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}

func (s *Shell) entrySearchText(e *Entry) string {
	if e == nil {
		return ""
	}
	switch e.Kind {
	case EntryTool:
		return strings.Join([]string{
			e.Tool.Name,
			toolDisplayLabel(e.Tool.Name, e.Tool.Args),
			e.Tool.Args,
			e.Tool.Result,
		}, " ")
	case EntryShell:
		return strings.Join([]string{e.ShellCommand, e.ShellOutput}, " ")
	case EntrySubagent:
		return strings.Join([]string{
			e.Agent.ID, e.Agent.Name, e.Agent.Kind, e.Agent.Status, e.Agent.CurrentTool,
			e.Agent.Text, e.Agent.Reasoning, e.Agent.Result,
		}, " ")
	default:
		return e.Text
	}
}

func (s *Shell) searchRoleLabel(e *Entry) string {
	switch e.Kind {
	case EntryUser:
		return "YOU"
	case EntryAssistant:
		return "ASSISTANT"
	case EntryReasoning:
		return "THINKING"
	case EntryTool:
		name := e.Tool.Name
		if name == "" {
			name = "tool"
		}
		return "TOOL · " + name
	case EntrySubagent:
		name := e.Agent.Name
		if name == "" {
			name = e.Agent.ID
		}
		if name == "" {
			name = "agent"
		}
		return "AGENT · " + name
	case EntrySystem:
		return "SYSTEM"
	case EntryShell:
		return "SHELL"
	case EntryChat:
		return "CHAT"
	case EntryError:
		return "ERROR"
	default:
		return "ROW"
	}
}

func searchSnippet(text, query string, max int) string {
	text = strings.Join(strings.Fields(text), " ")
	if max < 8 {
		max = 8
	}
	if query == "" {
		return textutil.Truncate(text, max, "\u2026")
	}
	lower := strings.ToLower(text)
	idx := strings.Index(lower, strings.ToLower(query))
	if idx < 0 {
		return textutil.Truncate(text, max, "\u2026")
	}
	runes := []rune(text)
	matchRune := utf8.RuneCountInString(text[:idx])
	start := matchRune - max/3
	if start < 0 {
		start = 0
	}
	end := start + max
	if end > len(runes) {
		end = len(runes)
		start = end - max
		if start < 0 {
			start = 0
		}
	}
	out := string(runes[start:end])
	if start > 0 {
		out = "\u2026" + out
	}
	if end < len(runes) {
		out += "\u2026"
	}
	return out
}

func (s *Shell) filterFind(query string) {
	if s.findSel == nil {
		return
	}
	q := strings.ToLower(strings.TrimSpace(query))
	s.findHits = nil
	items := make([]widgets.SelectItem, 0)
	if q != "" {
		for i := len(s.entries) - 1; i >= 0; i-- {
			e := s.entries[i]
			hay := s.entrySearchText(e)
			if hay == "" || !strings.Contains(strings.ToLower(hay), q) {
				continue
			}
			s.findHits = append(s.findHits, i)
			items = append(items, widgets.SelectItem{
				ID:          fmt.Sprintf("find-%d", i),
				Label:       s.searchRoleLabel(e),
				Description: searchSnippet(hay, q, 64),
			})
		}
		// Tracked agents are not transcript rows; a hit opens the agent's
		// full-screen view instead of scrolling. Encoded as -(index+1)
		// into agentOrder, newest first like the entry hits above.
		for i := len(s.agentOrder) - 1; i >= 0; i-- {
			id := s.agentOrder[i]
			e := s.agentEntries[id]
			if e == nil {
				continue
			}
			hay := s.entrySearchText(e)
			if hay == "" || !strings.Contains(strings.ToLower(hay), q) {
				continue
			}
			s.findHits = append(s.findHits, -1-i)
			items = append(items, widgets.SelectItem{
				ID:          "find-agent-" + id,
				Label:       s.searchRoleLabel(e),
				Description: searchSnippet(hay, q, 64),
			})
		}
	}
	s.findSel.SetItems(items)
	if s.findHint != nil {
		switch {
		case q == "":
			s.findHint.SetText(s.trUI("Type to search · ↑↓ navigate · enter jump · esc close"))
		case len(items) == 0:
			s.findHint.SetText(s.trUI("No matches · esc close"))
		case len(items) == 1:
			s.findHint.SetText("1 " + s.trUI("match") + " · " + s.trUI("enter jump") + " · " + s.trUI("esc close"))
		default:
			s.findHint.SetText(fmt.Sprintf("%d %s · %s · %s · %s", len(items), s.trUI("matches"), s.trUI("↑↓ navigate"), s.trUI("enter jump"), s.trUI("esc close")))
		}
	}
}

// jumpToFindSelection scrolls the transcript to the highlighted match and
// keeps that row highlighted after the modal closes.
func (s *Shell) jumpToFindSelection() {
	if s.findSel == nil || s.findDLG == nil || len(s.findHits) == 0 {
		return
	}
	selIdx := s.findSel.SelectedIndex()
	if selIdx < 0 || selIdx >= len(s.findHits) {
		return
	}
	entryIdx := s.findHits[selIdx]
	if entryIdx < 0 {
		// Agent hit: open its full-screen view once the find dialog is gone.
		if idx := -1 - entryIdx; idx >= 0 && idx < len(s.agentOrder) {
			id := s.agentOrder[idx]
			s.findDLG.Close()
			s.ui(func() { s.OpenAgentView(id) })
		}
		return
	}
	if entryIdx >= len(s.entries) {
		return
	}
	// Clear prior highlight, mark the target, and scroll it into view before
	// closing so the user immediately sees where the match lives.
	for _, e := range s.entries {
		if e.Highlighted {
			e.Highlighted = false
			s.refreshEntry(e)
		}
	}
	target := s.entries[entryIdx]
	target.Highlighted = true
	s.refreshEntry(target)
	s.list.ScrollToIndex(entryIdx)
	total := len(s.findHits)
	pos := selIdx + 1
	s.findDLG.Close()
	s.SetStatus(fmt.Sprintf("Match %d/%d", pos, total))
}
