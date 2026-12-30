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

// OpenInitPrompt shows the native "create AGENTS.md?" dialog for a project
// workspace that has project files but no project-memory file. Choosing create
// runs the same repo-analysis /init flow as the slash command.
func (s *Shell) OpenInitPrompt(target string) {
	if s == nil || strings.TrimSpace(target) == "" {
		return
	}
	if s.opts.OnInitProject == nil || s.backend == nil {
		return
	}
	if s.initPromptDLG != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	th := s.theme
	cleanup := func() { s.initPromptDLG = nil }
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "init-prompt",
		Title:       s.trUI("Create AGENTS.md?"),
		Width:       68,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Warning},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	// [y] / [n] are keys, not just row labels: y creates the file, n skips
	// (hint audit 2026-12-28). Keys bubble from the list to the root.
	origRootKey := dlg.Root.KeyFunc
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if ev.Key == core.KeyRune && ev.Mods == 0 && (ev.Rune == 'y' || ev.Rune == 'n') {
			create := ev.Rune == 'y'
			dlg.Close()
			if create {
				s.handleInitSlash()
			}
			return true
		}
		return origRootKey(n, ev)
	}
	msg := widgets.NewText("init-prompt.message", widgets.TextOptions{
		Text:  fmt.Sprintf(s.trUI("No AGENTS.md found in this project.\n\nCreate %s with repository-specific guidance for coding agents?"), target),
		Style: core.Style{Fg: th.Text},
		Wrap:  textutil.WrapWord,
	})
	dlg.Body.Style.Gap = 1
	dlg.Body.AddChild(msg.Node)
	sel := widgets.NewSelect("init-prompt.options", widgets.SelectOptions{
		Items: []widgets.SelectItem{
			{ID: "create", Label: s.trUI("[y] Create AGENTS.md")},
			{ID: "skip", Label: s.trUI("[n] Skip for now")},
		},
		Style:         core.Style{Fg: th.Text},
		SelectedStyle: core.Style{Fg: th.Success, Bold: true},
		Padding:       core.Symmetric(0, 1),
		OnSelect: func(item widgets.SelectItem, _ int) {
			dlg.Close()
			if item.ID == "create" {
				s.handleInitSlash()
			}
		},
	})
	dlg.Body.AddChild(sel.Node)
	hint := widgets.NewText("init-prompt.hint", widgets.TextOptions{
		Text:  s.trUI("\u2191\u2193 select \u00b7 enter confirm \u00b7 esc skip"),
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	dlg.Footer.AddChild(hint.Node)

	s.initPromptDLG = dlg
	r := route.Route{Kind: route.Dialog, ID: "init-prompt"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: sel.Node, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}
