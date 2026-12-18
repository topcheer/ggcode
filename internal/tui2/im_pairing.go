package tui2

import (
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// imPairingState is the modal that renders an inbound IM pairing code. It is
// also used as a "waiting for pairing" surface after the user presses Bind or
// Rebind, so the flow has immediate feedback instead of a dead click.
type imPairingState struct {
	dlg      *widgets.Dialog
	title    *widgets.Text
	body     *widgets.Text
	code     *widgets.Text
	hint     *widgets.Text
	cancel   *widgets.Button
	adapter  string
	platform string
	rebind   bool
	info     *IMPairingInfo
	resolved bool
}

// OpenIMPairingWait shows the pairing instructions immediately after Bind or
// Rebind. When the matching PairingChallenge arrives, ShowIMPairing upgrades the
// same dialog to display the 4-digit code.
func (s *Shell) OpenIMPairingWait(adapter, platform string, rebind bool) {
	if s.imPairing != nil {
		s.imPairing.adapter = adapter
		s.imPairing.platform = platform
		s.imPairing.rebind = rebind
		s.imPairing.apply()
		return
	}
	th := s.theme
	st := &imPairingState{adapter: adapter, platform: platform, rebind: rebind}
	title := widgets.NewText("im.pairing.title", widgets.TextOptions{
		Style: core.Style{Fg: th.Accent, Bold: true}, Wrap: textutil.WrapWord,
	})
	body := widgets.NewText("im.pairing.body", widgets.TextOptions{
		Style: core.Style{Fg: th.Text}, Wrap: textutil.WrapWord,
	})
	code := widgets.NewText("im.pairing.code", widgets.TextOptions{
		Text: "Waiting for pairing request…", Style: core.Style{Fg: th.Text, Bold: true}, Wrap: textutil.WrapWord,
	})
	hint := widgets.NewText("im.pairing.hint", widgets.TextOptions{
		Style: core.Style{Fg: th.Muted}, Wrap: textutil.WrapWord,
	})
	title.Node.Style.Width = core.Percent(100)
	body.Node.Style.Width = core.Percent(100)
	code.Node.Style.Width = core.Percent(100)
	hint.Node.Style.Width = core.Percent(100)
	st.title, st.body, st.code, st.hint = title, body, code, hint
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID: "im.pairing", Title: "IM pairing", Width: 66,
		Style: core.Style{Bg: th.Surface, Fg: th.Text}, BorderStyle: core.Style{Fg: th.Accent},
		OnClose: func() {
			s.imPairing = nil
			if st.info != nil && !st.resolved && s.opts.OnIMPairingReject != nil {
				_ = s.opts.OnIMPairingReject()
			}
		},
	})
	st.dlg = dlg
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) { ctx.Fill(n.Bounds, core.Style{Bg: th.Bg}) }
	dlg.Card.Style.Height = core.Px(12)
	dlg.Body.Style.Gap = 1
	dlg.Body.AddChild(title.Node)
	body.Node.Style.Height = core.Px(2)
	dlg.Body.AddChild(body.Node)
	code.Node.Style.Height = core.Px(1)
	dlg.Body.AddChild(code.Node)
	hint.Node.Style.Height = core.Px(2)
	dlg.Body.AddChild(hint.Node)
	cancel := widgets.NewButton("im.pairing.cancel", widgets.ButtonOptions{
		Label: "Cancel", Style: core.Style{Fg: th.Muted}, Padding: core.Symmetric(0, 1), OnClick: dlg.Close,
	})
	cancel.Node.Style.FlexShrink = 0
	dlg.Footer.AddChild(cancel.Node)
	st.cancel = cancel
	s.imPairing = st
	st.apply()
	r := route.Route{Kind: route.Dialog, ID: "im.pairing"}
	s.nav.Bind(r, opentui.ViewBinding{Node: dlg.Root, Focus: cancel.Node, Modal: true, Close: dlg.Close, OnClose: dlg.Close})
	if !s.nav.Push(r) {
		s.imPairing = nil
		dlg.Close()
	}
}

// ShowIMPairing renders an inbound pairing challenge. It is safe to call from
// any goroutine; it marshals onto the UI thread.
func (s *Shell) ShowIMPairing(info IMPairingInfo) {
	s.ui(func() { s.ShowIMPairingUI(&info) })
}

// ShowIMPairingUI is the UI-thread variant used by the runtime callback.
func (s *Shell) ShowIMPairingUI(info *IMPairingInfo) {
	if info == nil {
		return
	}
	if s.imPairing == nil {
		s.OpenIMPairingWait(info.Adapter, info.Platform, strings.EqualFold(info.Kind, "rebind"))
	}
	if s.imPairing == nil {
		return
	}
	s.imPairing.info = info
	s.imPairing.apply()
}

// HandleIMPairing is called by the IM runtime on every snapshot. A non-nil
// challenge opens/updates the pairing modal; nil closes a resolved challenge
// automatically and returns the user to the IM panel.
func (s *Shell) HandleIMPairing(info *IMPairingInfo) {
	s.ui(func() {
		if info != nil {
			s.ShowIMPairingUI(info)
			return
		}
		if s.imPairing == nil || s.imPairing.info == nil {
			return
		}
		s.imPairing.resolved = true
		s.imPairing.dlg.Close()
		s.toast("IM bound", s.theme.Success)
		s.SetStatus("IM bound")
		if s.imPanel != nil {
			s.imInfos = s.imWorkspaceInfos()
			s.imPanel.refresh(true)
		}
	})
}

func (st *imPairingState) apply() {
	if st == nil {
		return
	}
	platform := strings.TrimSpace(st.platform)
	if platform == "" {
		platform = "IM"
	}
	if st.info != nil {
		st.title.SetText(platform + " pairing")
		if st.rebind {
			st.body.SetText("This bot is already bound to another channel. Enter the 4-digit code below in " + platform + " to switch this workspace to the new channel.")
		} else {
			st.body.SetText("A " + platform + " channel is requesting to bind this workspace. Enter the 4-digit code below in " + platform + " to complete binding.")
		}
		st.code.SetText("    " + strings.Join(strings.Split(st.info.Code, ""), "   ") + "    ")
		st.hint.SetText("Correct code completes binding automatically · Esc rejects")
		if st.cancel != nil {
			st.cancel.SetLabel("Reject")
		}
		return
	}
	st.title.SetText(platform + " pairing")
	if st.rebind {
		st.body.SetText("Send \"bind\" in the new " + platform + " channel. The 4-digit pairing code will appear here.")
	} else {
		st.body.SetText("Send \"bind\" in the " + platform + " channel. The 4-digit pairing code will appear here.")
	}
	st.code.SetText("Waiting for pairing request…")
	st.hint.SetText("The code appears here · Esc cancels")
	if st.cancel != nil {
		st.cancel.SetLabel("Cancel")
	}
}
