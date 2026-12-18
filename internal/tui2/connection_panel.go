package tui2

import (
	"strings"
	"sync"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// connectionPanelState is the small status/control modal shared by /share and
// /et. It deliberately exposes status plus a few explicit actions. The /et
// panel can switch to an inline QR view so the pairing code stays in the same
// overlay instead of stacking a second modal on top of it.
type connectionPanelState struct {
	id      string
	title   string
	width   int
	dlg     *widgets.Dialog
	body    *widgets.Text
	render  func(*connectionPanelState) string
	actions map[rune]*connectionPanelAction
	noteMu  sync.Mutex
	note    string

	baseBody   []*core.Node
	baseFooter []*core.Node
	qrActive   bool
	qrURL      string
}

func (st *connectionPanelState) setNote(text string) {
	if st == nil {
		return
	}
	st.noteMu.Lock()
	st.note = text
	st.noteMu.Unlock()
}

func (st *connectionPanelState) noteText() string {
	if st == nil {
		return ""
	}
	st.noteMu.Lock()
	defer st.noteMu.Unlock()
	return st.note
}

type connectionPanelAction struct {
	key   rune
	label string
	desc  string
	run   func(*connectionPanelState)
}

func (s *Shell) openConnectionPanel(id, title string, width int, render func(*connectionPanelState) string, actions []connectionPanelAction) *connectionPanelState {
	th := s.theme
	st := &connectionPanelState{id: id, title: title, width: width, render: render, actions: make(map[rune]*connectionPanelAction, len(actions))}
	cleanup := func() {
		switch id {
		case "share.panel":
			s.sharePanel = nil
		case "et.panel":
			s.etPanel = nil
		case "webui.panel":
			s.webuiPanel = nil
		}
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          id,
		Title:       title,
		Width:       width,
		ScrollBody:  true,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	dlg.Body.Style.Gap = 1
	body := widgets.NewText(id+".body", widgets.TextOptions{
		Style: core.Style{Fg: th.Text},
		Wrap:  textutil.WrapWord,
	})
	body.Node.Style.Width = core.Percent(100)
	dlg.Body.AddChild(body.Node)
	st.dlg = dlg
	st.body = body
	st.body.SetText(render(st))

	// Actions are a vertical list in the body, not a cramped footer row.
	// Each row shows the full button label plus a plain-language description,
	// so the panel never degrades into cryptic "S..." buttons.
	if len(actions) > 0 {
		dialogActions := make([]dialogAction, 0, len(actions))
		for i := range actions {
			a := actions[i]
			st.actions[a.key] = &actions[i]
			dialogActions = append(dialogActions, dialogAction{
				Label: a.label,
				Desc:  a.desc,
				Style: core.Style{Fg: th.Text, Bg: th.Panel},
				Hover: core.Style{Fg: th.Bg, Bg: th.Accent},
				OnClick: func() {
					a.run(st)
					s.refreshConnectionPanel(st, render)
				},
			})
		}
		addDialogActionList(dlg.Body, id, dialogActions, th)
	}
	hint := widgets.NewText(id+".hint", widgets.TextOptions{
		Text:  "esc close",
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	dlg.Footer.AddChild(hint.Node)
	st.baseBody = append([]*core.Node(nil), dlg.Body.ChildNodes...)
	st.baseFooter = append([]*core.Node(nil), dlg.Footer.ChildNodes...)
	orig := dlg.Root.KeyFunc
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if ev.Key == core.KeyEsc && st.qrActive {
			s.hideConnectionPanelQR(st)
			return true
		}
		if ev.Key == core.KeyRune && ev.Mods == 0 {
			if st.qrActive {
				if (ev.Rune == 'c' || ev.Rune == 'C') && st.qrURL != "" {
					if s.app.CopyText(st.qrURL) {
						s.toast("Copied URL", s.theme.Success)
					}
					return true
				}
				return false
			}
			if a, ok := st.actions[ev.Rune]; ok {
				a.run(st)
				s.refreshConnectionPanel(st, render)
				return true
			}
		}
		if orig != nil {
			return orig(n, ev)
		}
		return false
	}
	bindDialogScrollKeys(dlg)
	r := route.Route{Kind: route.Dialog, ID: id}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: dlg.Root, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
		return nil
	}
	return st
}

func (s *Shell) refreshConnectionPanel(st *connectionPanelState, render func(*connectionPanelState) string) {
	if st == nil || st.body == nil {
		return
	}
	s.ui(func() {
		if st.body != nil {
			st.body.SetText(render(st))
		}
	})
}

// showConnectionPanelQR switches the existing connection overlay to an inline
// QR view. Esc returns to the original panel; a second Esc closes the overlay.
func (s *Shell) showConnectionPanelQR(st *connectionPanelState, url, qr, subtitle string) {
	if st == nil || st.dlg == nil || st.body == nil {
		return
	}
	th := s.theme
	st.qrActive = true
	st.qrURL = strings.TrimSpace(url)
	dlg := st.dlg
	dlg.Body.ClearChildren()
	if subtitle = strings.TrimSpace(subtitle); subtitle != "" {
		sub := widgets.NewText(st.id+".qr.subtitle", widgets.TextOptions{
			Text:  subtitle,
			Style: core.Style{Fg: th.Muted},
			Wrap:  textutil.WrapWord,
		})
		sub.Node.Style.Width = core.Percent(100)
		dlg.Body.AddChild(sub.Node)
	}
	if qr = strings.TrimSpace(qr); qr != "" {
		code := widgets.NewText(st.id+".qr.code", widgets.TextOptions{
			Text:  qr,
			Style: core.Style{Bg: th.Bg, Fg: th.Text},
			Wrap:  textutil.NoWrap,
		})
		code.Node.Style.Width = core.Percent(100)
		dlg.Body.AddChild(code.Node)
	}
	if st.qrURL != "" {
		link := widgets.NewText(st.id+".qr.url", widgets.TextOptions{
			Text:  st.qrURL,
			Style: core.Style{Fg: th.Accent},
			Wrap:  textutil.WrapWord,
		})
		link.Node.Style.Width = core.Percent(100)
		dlg.Body.AddChild(link.Node)
	}
	dlg.Footer.ClearChildren()
	hintText := "esc back"
	if st.qrURL != "" {
		hintText = "esc back · c copy URL"
	}
	hint := widgets.NewText(st.id+".qr.hint", widgets.TextOptions{
		Text:  hintText,
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	dlg.Footer.AddChild(hint.Node)
	if st.qrURL != "" {
		copyBtn := widgets.NewButton(st.id+".qr.copy", widgets.ButtonOptions{
			Label:   "Copy URL",
			Style:   core.Style{Fg: th.Bg, Bg: th.Accent, Bold: true},
			Hover:   core.Style{Fg: th.Bg, Bg: th.Accent, Bold: true, Reverse: true},
			Padding: core.Symmetric(0, 1),
			OnClick: func() {
				if s.app.CopyText(st.qrURL) {
					s.toast("Copied URL", s.theme.Success)
				}
			},
		})
		copyBtn.Node.Style.FlexShrink = 0
		dlg.Footer.AddChild(copyBtn.Node)
	}
	qrWidth := 88
	if st.width > qrWidth {
		qrWidth = st.width
	}
	dlg.Card.Style.Width = core.Px(qrWidth)
	dlg.Card.MarkDirty()
	if dlg.Scroll != nil {
		dlg.Scroll.ScrollToTop()
	}
}

// hideConnectionPanelQR restores the panel's initial status/actions view.
func (s *Shell) hideConnectionPanelQR(st *connectionPanelState) {
	if st == nil || st.dlg == nil || !st.qrActive {
		return
	}
	st.qrActive = false
	st.qrURL = ""
	if st.body != nil && st.render != nil {
		st.body.SetText(st.render(st))
	}
	dlg := st.dlg
	dlg.Body.ClearChildren()
	for _, n := range st.baseBody {
		dlg.Body.AddChild(n)
	}
	dlg.Footer.ClearChildren()
	for _, n := range st.baseFooter {
		dlg.Footer.AddChild(n)
	}
	if st.width > 0 {
		dlg.Card.Style.Width = core.Px(st.width)
		dlg.Card.MarkDirty()
	}
	if dlg.Scroll != nil {
		dlg.Scroll.ScrollToTop()
	}
}

// OpenWebUIPanel shows the local WebUI URL with a copy action. The sidebar
// exposes it as a status row; the panel is the detail surface.
func (s *Shell) OpenWebUIPanel() {
	if s.webuiPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	url := ""
	if s.opts.OnWebUIURL != nil {
		url = strings.TrimSpace(s.opts.OnWebUIURL())
	}
	if url == "" {
		s.appendEntry(&Entry{Kind: EntryError, Text: "WebUI server is not running."}, true)
		s.SetStatus("WebUI not running")
		return
	}
	render := func(st *connectionPanelState) string {
		var b strings.Builder
		b.WriteString("Local WebUI is running.\n\n")
		b.WriteString("URL: " + url + "\n")
		if st.noteText() != "" {
			b.WriteString("\n" + st.noteText() + "\n")
		}
		return b.String()
	}
	actions := []connectionPanelAction{
		{key: 'c', label: "Copy URL [c]", desc: "Copy the local WebUI address to the clipboard.", run: func(st *connectionPanelState) {
			if s.app.CopyText(url) {
				st.setNote("Copied WebUI URL.")
			}
		}},
		{key: 'r', label: "Refresh status [r]", desc: "Reload this status panel.", run: func(st *connectionPanelState) { st.setNote("") }},
	}
	s.webuiPanel = s.openConnectionPanel("webui.panel", "WebUI", 72, render, actions)
}

// OpenSharePanel shows mobile-share status and controls. The QR code is a
// separate modal so it stays square and scannable.
func (s *Shell) OpenSharePanel() {
	if s.sharePanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	if s.opts.OnShareStart == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Sharing is not available in this session."}, true)
		s.SetStatus("Sharing unavailable")
		return
	}
	render := func(st *connectionPanelState) string {
		status := strings.TrimSpace(s.opts.OnShareStatus())
		var b strings.Builder
		b.WriteString("Mobile share pairs this session with the GGCode mobile app.\n\n")
		if status == "" {
			b.WriteString("Status: not active\n")
			b.WriteString("Start the tunnel, then scan the QR code with GGCode Mobile.\n")
		} else {
			b.WriteString("Status: active\n")
			b.WriteString("URL: " + status + "\n")
			b.WriteString("Use Show QR to display the pairing code.\n")
		}
		if st.noteText() != "" {
			b.WriteString("\n" + st.noteText() + "\n")
		}
		return b.String()
	}
	actions := []connectionPanelAction{
		{key: 's', label: "Start sharing [s]", desc: "Start the mobile pairing tunnel.", run: func(st *connectionPanelState) {
			if strings.TrimSpace(s.opts.OnShareStatus()) != "" {
				st.setNote("Share is already active.")
				return
			}
			st.setNote("Starting share tunnel…")
			s.startShareAsync(func(invite ShareInvite, err error) {
				if err != nil {
					st.setNote("Share failed: " + err.Error())
				} else {
					st.setNote("Share active.")
				}
			})
		}},
		{key: 'x', label: "Stop sharing [x]", desc: "Stop the active mobile pairing tunnel.", run: func(st *connectionPanelState) {
			if err := s.stopShare(); err != nil {
				st.setNote("Stop failed: " + err.Error())
				return
			}
			st.setNote("Share stopped.")
		}},
		{key: 'q', label: "Show QR code [q]", desc: "Open the pairing QR code in a scannable dialog.", run: func(st *connectionPanelState) {
			if strings.TrimSpace(s.lastShareInvite.URL) == "" {
				st.setNote("Start the share first.")
				return
			}
			s.OpenQRDialog("Mobile share QR", s.lastShareInvite.URL, s.lastShareInvite.QRCode, "Scan with GGCode Mobile")
		}},
		{key: 'r', label: "Refresh status [r]", desc: "Reload this status panel.", run: func(st *connectionPanelState) { st.setNote("") }},
	}
	s.sharePanel = s.openConnectionPanel("share.panel", "Mobile share", 72, render, actions)
}

// OpenETPanel shows etunnel (public WebUI) status and controls. It is a
// different surface from /share: /share is the mobile pairing tunnel, /et is
// the public WebUI tunnel.
func (s *Shell) OpenETPanel() {
	if s.etPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	if s.opts.OnETunnelStatus == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "etunnel is not available in this session."}, true)
		s.SetStatus("etunnel unavailable")
		return
	}
	render := func(st *connectionPanelState) string {
		status := s.opts.OnETunnelStatus()
		var b strings.Builder
		b.WriteString("etunnel exposes this session's WebUI through a public HTTPS URL.\n\n")
		if status.Active {
			b.WriteString("Status: active\n")
			if status.URL != "" {
				b.WriteString("URL: " + status.URL + "\n")
			}
		} else {
			b.WriteString("Status: inactive\n")
			b.WriteString("Start the tunnel to create a public WebUI URL.\n")
		}
		if status.Plan != "" {
			b.WriteString("Plan: " + status.Plan + "\n")
		}
		if status.Subdomain != "" {
			b.WriteString("Subdomain: " + status.Subdomain + "\n")
		}
		if status.TokenMasked != "" {
			b.WriteString("Token: " + status.TokenMasked + "\n")
		}
		if st.noteText() != "" {
			b.WriteString("\n" + st.noteText() + "\n")
		}
		return b.String()
	}
	actions := []connectionPanelAction{
		{key: 's', label: "Start tunnel [s]", desc: "Start the public WebUI tunnel.", run: func(st *connectionPanelState) {
			st.setNote("Starting etunnel…")
			s.startETunnelAsync(func(invite ETunnelInvite, err error) {
				if err != nil {
					st.setNote("etunnel failed: " + err.Error())
					s.refreshConnectionPanel(st, render)
					return
				}
				st.setNote("etunnel active.")
				if invite.URL != "" {
					if s.etPanel == st {
						s.showConnectionPanelQR(st, invite.URL, invite.QRCode, "Scan to open the public WebUI")
						return
					}
					s.OpenQRDialog("etunnel QR", invite.URL, invite.QRCode, "Scan to open the public WebUI")
				}
			})
		}},
		{key: 'x', label: "Stop tunnel [x]", desc: "Stop the active public WebUI tunnel.", run: func(st *connectionPanelState) {
			if s.opts.OnETunnelStop == nil {
				st.setNote("etunnel stop is unavailable.")
				return
			}
			if err := s.opts.OnETunnelStop(); err != nil {
				st.setNote("Stop failed: " + err.Error())
				return
			}
			st.setNote("etunnel stopped.")
		}},
		{key: 'q', label: "Show QR code [q]", desc: "Show the public WebUI QR code in this panel.", run: func(st *connectionPanelState) {
			status := s.opts.OnETunnelStatus()
			if !status.Active || status.URL == "" {
				st.setNote("Start etunnel first.")
				return
			}
			qr := s.lastETInvite.QRCode
			if qr == "" && s.opts.OnETunnelStart != nil {
				st.setNote("Refresh the tunnel to generate the QR code.")
				return
			}
			s.showConnectionPanelQR(st, status.URL, qr, "Scan to open the public WebUI")
		}},
		{key: 'l', label: "Log in [l]", desc: "Open the etunnel authorization page in your browser.", run: func(st *connectionPanelState) {
			if s.opts.OnETunnelLogin == nil {
				st.setNote("etunnel login is unavailable.")
				return
			}
			st.setNote("Waiting for browser authorization…")
			ch, err := s.opts.OnETunnelLogin(func(authURL string) {
				s.ui(func() {
					st.setNote("Open this URL to authorize:\n" + authURL)
					s.refreshConnectionPanel(st, render)
				})
			})
			if err != nil {
				st.setNote("Login failed: " + err.Error())
				return
			}
			go func() {
				res, ok := <-ch
				if !ok {
					return
				}
				s.ui(func() {
					if res.Err != nil {
						st.setNote("Login failed: " + res.Err.Error())
					} else {
						st.setNote("Login complete. Start the tunnel to use the new plan.")
					}
					s.refreshConnectionPanel(st, render)
				})
			}()
		}},
		{key: 'e', label: "Configure [e]", desc: "Configure the etunnel subdomain and API token.", run: func(st *connectionPanelState) {
			s.openETunnelSetupDialog(st, render)
		}},
		{key: 'r', label: "Refresh status [r]", desc: "Reload this status panel.", run: func(st *connectionPanelState) { st.setNote("") }},
	}
	s.etPanel = s.openConnectionPanel("et.panel", "etunnel", 76, render, actions)
}

func (s *Shell) openETunnelSetupDialog(parent *connectionPanelState, render func(*connectionPanelState) string) {
	if s.opts.OnETunnelSetup == nil {
		if parent != nil {
			parent.setNote("etunnel setup is unavailable.")
		}
		return
	}
	th := s.theme
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID: "et.setup", Title: "etunnel setup", Width: 74,
		Style: core.Style{Bg: th.Surface, Fg: th.Text}, BorderStyle: core.Style{Fg: th.Accent},
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) { ctx.Fill(n.Bounds, core.Style{Bg: th.Bg}) }
	dlg.Body.Style.Gap = 1
	sub := widgets.NewInput("et.setup.subdomain", widgets.InputOptions{
		Style: core.Style{Bg: th.Panel, Fg: th.Text}, FocusStyle: core.Style{Bg: th.Panel, Fg: th.Text},
		CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg}, Placeholder: "subdomain",
	})
	token := widgets.NewInput("et.setup.token", widgets.InputOptions{
		Style: core.Style{Bg: th.Panel, Fg: th.Text}, FocusStyle: core.Style{Bg: th.Panel, Fg: th.Text},
		CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg}, Placeholder: "token", Mask: '•',
	})
	errText := widgets.NewText("et.setup.error", widgets.TextOptions{Style: core.Style{Fg: th.Danger}, Wrap: textutil.WrapWord})
	dlg.Body.AddChild(sub.Node)
	dlg.Body.AddChild(token.Node)
	dlg.Body.AddChild(errText.Node)
	save := widgets.NewButton("et.setup.save", widgets.ButtonOptions{
		Label: "Save", Style: core.Style{Fg: th.Bg, Bg: th.Success, Bold: true}, Padding: core.Symmetric(0, 1),
		OnClick: func() {
			if err := s.opts.OnETunnelSetup(strings.TrimSpace(sub.Value()), strings.TrimSpace(token.Value())); err != nil {
				errText.SetText(err.Error())
				return
			}
			if parent != nil {
				parent.setNote("Setup saved. Start the tunnel (s) to use it.")
				s.refreshConnectionPanel(parent, render)
			}
			dlg.Close()
		},
	})
	cancel := widgets.NewButton("et.setup.cancel", widgets.ButtonOptions{
		Label: "Cancel", Style: core.Style{Fg: th.Muted}, Padding: core.Symmetric(0, 1), OnClick: dlg.Close,
	})
	dlg.Footer.AddChild(save.Node)
	dlg.Footer.AddChild(cancel.Node)
	s.nav.Bind(route.Route{Kind: route.Dialog, ID: "et.setup"}, opentui.ViewBinding{
		Node: dlg.Root, Focus: sub.Node, Modal: true, Close: dlg.Close, OnClose: dlg.Close,
	})
	if !s.nav.Push(route.Route{Kind: route.Dialog, ID: "et.setup"}) {
		dlg.Close()
	}
}
