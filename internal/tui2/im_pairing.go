package tui2

import (
	"fmt"
	"strings"
	"time"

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
		s.imPairing.apply(s)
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
		Text: s.trUI("Waiting for pairing request…"), Style: core.Style{Fg: th.Text, Bold: true}, Wrap: textutil.WrapWord,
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
		ID: "im.pairing", Title: s.trUI("IM pairing"), Width: 66,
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
		Label: s.trUI("Cancel"), Style: core.Style{Fg: th.Muted}, Padding: core.Symmetric(0, 1), OnClick: dlg.Close,
	})
	cancel.Node.Style.FlexShrink = 0
	dlg.Footer.AddChild(cancel.Node)
	st.cancel = cancel
	s.imPairing = st
	st.apply(s)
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
	if code := strings.TrimSpace(info.Code); code != "" {
		// Remembered so a code typed after the dialog was dismissed (Esc
		// rejects the challenge) is still recognised as a pairing attempt.
		s.imPairLastCode = code
		s.imPairLastAt = time.Now()
	}
	s.imPairing.info = info
	s.imPairing.apply(s)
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
		s.toast(s.trUI("IM bound"), s.theme.Success)
		s.SetStatus(s.trUI("IM bound"))
		if s.imPanel != nil {
			s.imInfos = s.imWorkspaceInfos()
			s.imPanel.refresh(true)
		}
	})
}

// apply refreshes the dialog copy for the current platform / challenge state.
// It takes the Shell for trUI (S3#57): every line is a catalog key.
func (st *imPairingState) apply(s *Shell) {
	if st == nil {
		return
	}
	platform := strings.TrimSpace(st.platform)
	if platform == "" {
		platform = "IM"
	}
	if st.info != nil {
		st.title.SetText(fmt.Sprintf(s.trUI("%s pairing"), platform))
		if st.rebind {
			st.body.SetText(fmt.Sprintf(s.trUI("This bot is already bound to another channel. Enter the 4-digit code below in %s to switch this workspace to the new channel."), platform))
		} else {
			st.body.SetText(fmt.Sprintf(s.trUI("A %s channel is requesting to bind this workspace. Enter the 4-digit code below in %s to complete binding."), platform, platform))
		}
		st.code.SetText("    " + strings.Join(strings.Split(st.info.Code, ""), "   ") + "    ")
		st.hint.SetText(s.trUI("Correct code completes binding automatically · Esc rejects"))
		if st.cancel != nil {
			st.cancel.SetLabel(s.trUI("Reject"))
		}
		return
	}
	st.title.SetText(fmt.Sprintf(s.trUI("%s pairing"), platform))
	if st.rebind {
		st.body.SetText(fmt.Sprintf(s.trUI("Send \"bind\" in the new %s channel. The 4-digit pairing code will appear here."), platform))
	} else {
		st.body.SetText(fmt.Sprintf(s.trUI("Send \"bind\" in the %s channel. The 4-digit pairing code will appear here."), platform))
	}
	st.code.SetText(s.trUI("Waiting for pairing request…"))
	st.hint.SetText(s.trUI("The code appears here · Esc cancels"))
	if st.cancel != nil {
		st.cancel.SetLabel(s.trUI("Cancel"))
	}
}

// imLastPairingTTL is how long a dismissed pairing code is still recognised
// when typed into the composer: the challenge itself lives 5 minutes, so
// 10 covers a code shown right before the dialog was closed.
const imLastPairingTTL = 10 * time.Minute

// interceptIMPairingCode keeps the IM pairing code out of the model. The
// pairing dialog tells the user to send the code in the IM chat, but a user
// who types it into the composer would otherwise spend a model turn on four
// digits, and on a failing provider sit through the whole retry ladder
// (#6168). Only a submission equal to the pending challenge's code (or to a
// code shown recently) is intercepted; anything else goes to the model.
func (s *Shell) interceptIMPairingCode(text string) bool {
	typed := strings.TrimSpace(text)
	if typed == "" {
		return false
	}
	platform := ""
	code := ""
	if pending := s.pendingIMPairingFor(""); pending != nil {
		platform, code = strings.TrimSpace(pending.Platform), strings.TrimSpace(pending.Code)
	}
	if code == "" {
		// No live challenge: the dialog was dismissed (Esc rejects it), but
		// the digits on screen a moment ago are still what the user typed.
		if s.imPairLastCode != typed || time.Since(s.imPairLastAt) > imLastPairingTTL {
			return false
		}
		s.composer.Clear()
		s.clearDraftForSession(s.activeSess)
		s.hideSlashSuggestions()
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("That looks like the last IM pairing code, but that request is no longer pending (Esc in the dialog rejects it). Send \"bind\" in the chat again and enter the new code there; it is not a prompt.")}, true)
		s.toast(s.trUI("Pairing request closed - send bind again"), s.theme.Warning)
		return true
	}
	if typed != code {
		return false
	}
	if platform == "" {
		platform = "IM"
	}
	info := *s.pendingIMPairingFor("")
	s.composer.Clear()
	s.clearDraftForSession(s.activeSess)
	s.hideSlashSuggestions()
	message := strings.Replace(strings.Replace(
		s.trUI("That is the %s pairing code. Send it in the %s chat to confirm binding (Esc in the pairing dialog rejects); it is not a prompt."),
		"%s", platform, 1), "%s", platform, 1)
	s.appendEntry(&Entry{Kind: EntrySystem, Text: message}, true)
	toast := strings.Replace(strings.Replace(s.trUI("Pairing code %s - send it in %s"), "%s", code, 1), "%s", platform, 1)
	s.toast(toast, s.theme.Warning)
	// The dialog may have been dismissed while the challenge is still
	// pending (5-minute TTL): bring it back so the code stays on screen.
	s.ShowIMPairingUI(&info)
	return true
}
