package tui2

import (
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// OpenQRDialog shows a scannable QR code in a modal. QR content is intentionally
// kept out of the transcript: a 40-line code in the chat scrollback is both
// unreadable and impossible to scan once it scrolls away.
func (s *Shell) OpenQRDialog(title, url, qr, subtitle string) {
	if s.qrDlg != nil {
		return
	}
	th := s.theme
	cleanup := func() { s.qrDlg = nil }
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "qr",
		Title:       title,
		Width:       88,
		ScrollBody:  true,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	dlg.Body.Style.Gap = 1
	if subtitle = strings.TrimSpace(subtitle); subtitle != "" {
		sub := widgets.NewText("qr.subtitle", widgets.TextOptions{
			Text:  subtitle,
			Style: core.Style{Fg: th.Muted},
			Wrap:  textutil.WrapWord,
		})
		dlg.Body.AddChild(sub.Node)
	}
	if qr = strings.TrimSpace(qr); qr != "" {
		code := widgets.NewText("qr.code", widgets.TextOptions{
			Text:  qr,
			Style: core.Style{Bg: th.Bg, Fg: th.Text},
			Wrap:  textutil.NoWrap,
		})
		code.Node.Style.Width = core.Percent(100)
		dlg.Body.AddChild(code.Node)
	}
	if url = strings.TrimSpace(url); url != "" {
		link := widgets.NewText("qr.url", widgets.TextOptions{
			Text:  url,
			Style: core.Style{Fg: th.Accent},
			Wrap:  textutil.WrapWord,
		})
		link.Node.Style.Width = core.Percent(100)
		dlg.Body.AddChild(link.Node)
	}
	hint := widgets.NewText("qr.hint", widgets.TextOptions{
		Text:  "c copy URL · esc close",
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	dlg.Footer.AddChild(hint.Node)
	if url != "" {
		copyBtn := widgets.NewButton("qr.copy", widgets.ButtonOptions{
			Label:   "Copy URL",
			Style:   core.Style{Fg: th.Bg, Bg: th.Accent, Bold: true},
			Hover:   core.Style{Fg: th.Bg, Bg: th.Accent, Bold: true, Reverse: true},
			Padding: core.Symmetric(0, 1),
			OnClick: func() {
				if s.app.CopyText(url) {
					s.toast("Copied URL", s.theme.Success)
				}
			},
		})
		copyBtn.Node.Style.FlexShrink = 0
		dlg.Footer.AddChild(copyBtn.Node)
	}
	orig := dlg.Root.KeyFunc
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if ev.Key == core.KeyRune && ev.Mods == 0 && (ev.Rune == 'c' || ev.Rune == 'C') && url != "" {
			if s.app.CopyText(url) {
				s.toast("Copied URL", s.theme.Success)
			}
			return true
		}
		if orig != nil {
			return orig(n, ev)
		}
		return false
	}
	bindDialogScrollKeys(dlg)
	s.qrDlg = dlg
	r := route.Route{Kind: route.Dialog, ID: "qr." + title}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: dlg.Root, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}
