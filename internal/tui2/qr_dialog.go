package tui2

import (
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// shareQRTitle is the dialog title of the mobile share invite (the /share
// flow and the connection panel both open it): the title is what tells
// CloseShareQR which QR dialog belongs to the share.
const shareQRTitle = "Mobile share QR"

// OpenQRDialog shows a scannable QR code in a modal. QR content is intentionally
// kept out of the transcript: a 40-line code in the chat scrollback is both
// unreadable and impossible to scan once it scrolls away. It reports whether
// the dialog opened: false when another QR is already up or the navigator
// refused the route (the WeChat login ends instead of polling against
// nothing, S4#12).
func (s *Shell) OpenQRDialog(title, url, qr, subtitle string) bool {
	if s.qrDlg != nil {
		return false
	}
	th := s.theme
	var sub *widgets.Text
	cleanup := func() {
		s.qrDlg = nil
		s.qrSubtitle = nil
		s.qrCopyBtn = nil
		s.qrShare = false
		// The WeChat login polls while its QR dialog is up; closing the dialog
		// ends the login instead of leaving polls running against nothing (S4#12).
		if st := s.imWechatLogin; st != nil {
			s.endIMWechatLogin(st)
		}
	}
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
		sub = widgets.NewText("qr.subtitle", widgets.TextOptions{
			Text:  subtitle,
			Style: core.Style{Fg: th.Muted},
			Wrap:  textutil.WrapWord,
		})
		dlg.Body.AddChild(sub.Node)
		s.qrSubtitle = sub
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
			Label:   s.trUI("Copy URL"),
			Style:   core.Style{Fg: th.Bg, Bg: th.Accent, Bold: true},
			Hover:   core.Style{Fg: th.Bg, Bg: th.Accent, Bold: true, Reverse: true},
			Padding: core.Symmetric(0, 1),
			OnClick: func() {
				if s.app.CopyText(url) {
					s.toast(s.trUI("Copied URL"), s.theme.Success)
				}
			},
		})
		copyBtn.Node.Style.FlexShrink = 0
		dlg.Footer.AddChild(copyBtn.Node)
		s.qrCopyBtn = copyBtn
	}
	orig := dlg.Root.KeyFunc
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if ev.Key == core.KeyRune && ev.Mods == 0 && (ev.Rune == 'c' || ev.Rune == 'C') && url != "" {
			if s.app.CopyText(url) {
				s.toast(s.trUI("Copied URL"), s.theme.Success)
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
		return false
	}
	s.qrShare = title == shareQRTitle
	return true
}

// CloseShareQR closes the mobile share QR dialog from code: the host's
// ShareConfig.OnConnected calls it when the phone has joined (tui2 retirement
// S4#41 - the legacy TUI dismissed the code once it was scanned; the tui2
// dialog stayed up and kept showing a code that was no longer needed). Safe off
// the UI thread (the relay read goroutine): the close is marshalled like every
// other shell mutation. A QR dialog of another kind (IM login, etunnel) or no
// dialog at all is left alone.
func (s *Shell) CloseShareQR() {
	if s == nil {
		return
	}
	s.ui(func() {
		if s.qrDlg == nil || !s.qrShare {
			return
		}
		s.closeQRDialog()
	})
}

// setQRDialogSubtitle updates the status line of the open QR dialog in place.
// The dialog is otherwise static; the WeChat login uses it to show the poll
// status (S4#12). A dialog opened without a subtitle has no line to update.
func (s *Shell) setQRDialogSubtitle(text string) {
	if s.qrSubtitle != nil {
		s.qrSubtitle.SetText(text)
	}
}

// closeQRDialog closes the QR dialog from code. The navigator owns its route,
// so it is popped first (which closes the dialog); the direct close is the
// fallback when the route is already gone.
func (s *Shell) closeQRDialog() {
	if s.qrDlg == nil {
		return
	}
	// Pop only when the QR dialog is the top route: a questionnaire or IM
	// pairing pushed above it during a login must not be closed in its place
	// (closing it auto-denies), so otherwise the dialog is closed directly.
	if top, ok := s.nav.Top(); ok && top.Kind == route.Dialog && strings.HasPrefix(top.ID, "qr.") {
		if s.nav.Pop() {
			return
		}
	}
	s.qrDlg.Close()
}
