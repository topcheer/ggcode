package tui2

import (
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// OpenDebug opens a scrollable viewer for the in-memory debug log ring.
func (s *Shell) OpenDebug() {
	if s.debugOpen || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	entries := debug.RingHistoryMax(200, "")
	var b strings.Builder
	b.WriteString("# Debug log\n\n")
	if path := debug.MainLogPath(); path != "" {
		b.WriteString("- log file: `" + path + "`\n")
	}
	if len(entries) == 0 {
		b.WriteString("\n_No in-memory debug entries yet. Enable GGCODE_DEBUG=1 for file logging._\n")
	} else {
		b.WriteString(fmt.Sprintf("- showing %d recent entries (newest first)\n\n", len(entries)))
		for i := len(entries) - 1; i >= 0; i-- {
			e := entries[i]
			line := fmt.Sprintf("%s [%s] %s", e.Time, e.Category, e.Message)
			if e.Category == "" {
				line = fmt.Sprintf("%s %s", e.Time, e.Message)
			}
			if len([]rune(line)) > 400 {
				line = string([]rune(line)[:400]) + "\u2026"
			}
			b.WriteString(line + "\n\n")
		}
	}
	s.debugOpen = true
	th := s.theme
	cleanup := func() {
		s.debugOpen = false
		s.debugDLG = nil
		s.debugText = nil
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "debug.log",
		Title:       "Debug log",
		Width:       96,
		ScrollBody:  true,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	body := widgets.NewText("debug.body", widgets.TextOptions{
		Text:  b.String(),
		Style: core.Style{Fg: th.Text},
		Wrap:  textutil.WrapWord,
	})
	body.Node.Style.Width = core.Percent(100)
	dlg.Body.AddChild(body.Node)
	bindDialogScrollKeys(dlg)
	hint := widgets.NewText("debug.hint", widgets.TextOptions{
		Text:  "\u2191\u2193 pgup/pgdn scroll \u00b7 esc close",
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	dlg.Footer.AddChild(hint.Node)
	s.debugDLG = dlg
	s.debugText = body
	r := route.Route{Kind: route.Dialog, ID: "debug.log"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: dlg.Root, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}
