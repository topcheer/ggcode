package tui2

import (
	"fmt"
	"strings"
	"sync"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"

	"github.com/topcheer/ggcode/internal/safego"
)

// connectionPanelState is the small status/control modal shared by /share and
// the unified WebUI panel (local WebUI + public etunnel). It deliberately
// exposes status plus a few explicit actions. The etunnel view can switch to an
// inline QR view so the pairing code stays in the same overlay instead of
// stacking a second modal on top of it.
type connectionPanelState struct {
	id      string
	title   string
	width   int
	dlg     *widgets.Dialog
	body    *widgets.Text
	caption *widgets.Text // the footer "esc close" line, trUI'd
	render  func(*connectionPanelState) string
	actions map[rune]*connectionPanelAction
	noteMu  sync.Mutex
	note    string

	baseBody   []*core.Node
	baseFooter []*core.Node
	qrActive   bool
	qrURL      string
	closed     bool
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
		st.closed = true
		switch id {
		case "share.panel":
			s.sharePanel = nil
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
		addDialogActionList(dlg.Body, id, s.trUI("Actions"), dialogActions, th)
	}
	hint := widgets.NewText(id+".hint", widgets.TextOptions{
		Text:  s.trUI("esc close"),
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	st.caption = hint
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
						s.toast(s.trUI("Copied URL"), s.theme.Success)
					}
					return true
				}
				if (ev.Rune == 'o' || ev.Rune == 'O') && st.qrURL != "" {
					if err := s.openInBrowser(st.qrURL); err != nil {
						s.toast("Could not open browser", s.theme.Danger)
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
	if st == nil || st.body == nil || st.closed {
		return
	}
	if render == nil {
		render = st.render
	}
	if render == nil {
		return
	}
	s.ui(func() {
		if st.body != nil && !st.closed {
			st.body.SetText(render(st))
		}
	})
}

// showConnectionPanelQR switches the existing connection overlay to an inline
// QR view. Esc returns to the original panel; a second Esc closes the overlay.
func (s *Shell) showConnectionPanelQR(st *connectionPanelState, url, qr, subtitle string) {
	if st == nil || st.dlg == nil || st.body == nil || st.closed {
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
		hintText = "esc back · c copy URL · o open in browser"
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
			Label:   s.trUI("Copy URL"),
			Style:   core.Style{Fg: th.Bg, Bg: th.Accent, Bold: true},
			Hover:   core.Style{Fg: th.Bg, Bg: th.Accent, Bold: true, Reverse: true},
			Padding: core.Symmetric(0, 1),
			OnClick: func() {
				if s.app.CopyText(st.qrURL) {
					s.toast(s.trUI("Copied URL"), s.theme.Success)
				}
			},
		})
		copyBtn.Node.Style.FlexShrink = 0
		dlg.Footer.AddChild(copyBtn.Node)
		openBtn := widgets.NewButton(st.id+".qr.open", widgets.ButtonOptions{
			Label:   "Open in browser",
			Style:   core.Style{Fg: th.Bg, Bg: th.Success, Bold: true},
			Hover:   core.Style{Fg: th.Bg, Bg: th.Success, Bold: true, Reverse: true},
			Padding: core.Symmetric(0, 1),
			OnClick: func() {
				if err := s.openInBrowser(st.qrURL); err != nil {
					s.toast("Could not open browser", s.theme.Danger)
				}
			},
		})
		openBtn.Node.Style.FlexShrink = 0
		dlg.Footer.AddChild(openBtn.Node)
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
	// The action button that opened the QR view may still own focus. Move
	// focus to the panel root so Esc is handled here (back) instead of
	// bubbling to the app and closing the entire overlay.
	s.app.Focus(dlg.Root)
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
	s.app.Focus(dlg.Root)
}

// OpenWebUIPanel shows the local WebUI and the public etunnel controls in one
// detail surface. The sidebar exposes it as a single "WebUI" row; /et opens
// the same panel so the two related surfaces stay together.
func (s *Shell) OpenWebUIPanel() {
	if s.webuiPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	hasLocal := s.opts.OnWebUIURL != nil
	hasET := s.opts.OnETunnelStatus != nil || s.opts.OnETunnelStart != nil || s.opts.OnETunnelStop != nil || s.opts.OnETunnelLogin != nil || s.opts.OnETunnelSetup != nil
	if !hasLocal && !hasET {
		s.appendEntry(&Entry{Kind: EntryError, Text: "WebUI and etunnel are not available in this session."}, true)
		s.SetStatus("WebUI unavailable")
		return
	}
	localURL := func() string {
		if s.opts.OnWebUIURL == nil {
			return ""
		}
		return strings.TrimSpace(s.opts.OnWebUIURL())
	}
	etStatus := func() ETunnelStatus {
		if s.opts.OnETunnelStatus == nil {
			return ETunnelStatus{}
		}
		return s.opts.OnETunnelStatus()
	}
	render := func(st *connectionPanelState) string {
		var b strings.Builder
		b.WriteString("Local WebUI: ")
		if u := localURL(); u != "" {
			b.WriteString("running\n")
			b.WriteString("URL: " + u + "\n")
		} else {
			b.WriteString("not running\n")
			b.WriteString("Start ggcode without --no-webui to use the local WebUI.\n")
		}
		b.WriteString("Public etunnel: ")
		if hasET {
			status := etStatus()
			if status.Active {
				b.WriteString("active")
				if status.Plan != "" {
					b.WriteString(" (plan: " + status.Plan + ")")
				}
				b.WriteString("\n")
				if status.URL != "" {
					b.WriteString("URL: " + status.URL + "\n")
				}
			} else {
				b.WriteString("inactive")
				if status.Plan != "" {
					b.WriteString(" (plan: " + status.Plan + ")")
				}
				b.WriteString("\n")
				b.WriteString("Start the tunnel to create a public HTTPS URL.\n")
			}
			if status.Subdomain != "" {
				b.WriteString("Subdomain: " + status.Subdomain + "\n")
			}
			if status.TokenMasked != "" {
				b.WriteString("Token: " + status.TokenMasked + "\n")
			}
		} else {
			b.WriteString("unavailable\n")
		}
		if st.noteText() != "" {
			b.WriteString("\n" + st.noteText() + "\n")
		}
		return b.String()
	}
	actions := make([]connectionPanelAction, 0, 9)
	if hasLocal {
		actions = append(actions, connectionPanelAction{key: 'o', label: "Open local in browser [o]", desc: "Open the local WebUI URL in your default browser.", run: func(st *connectionPanelState) {
			u := localURL()
			if u == "" {
				st.setNote("Local WebUI is not running.")
				return
			}
			if err := s.openInBrowser(u); err != nil {
				st.setNote("Could not open browser: " + err.Error())
				return
			}
			st.setNote("Opened local WebUI in browser.")
		}})
	}
	if hasET {
		actions = append(actions, connectionPanelAction{key: 'p', label: "Open public in browser [p]", desc: "Open the public etunnel URL in your default browser.", run: func(st *connectionPanelState) {
			status := etStatus()
			if !status.Active || strings.TrimSpace(status.URL) == "" {
				st.setNote("Start etunnel first.")
				return
			}
			if err := s.openInBrowser(status.URL); err != nil {
				st.setNote("Could not open browser: " + err.Error())
				return
			}
			st.setNote("Opened public WebUI in browser.")
		}})
	}
	if s.opts.OnETunnelStart != nil {
		actions = append(actions, connectionPanelAction{key: 's', label: "Start tunnel [s]", desc: "Start the public WebUI tunnel.", run: func(st *connectionPanelState) {
			st.setNote("Starting etunnel…")
			s.startETunnelAsync(func(invite ETunnelInvite, err error) {
				if err != nil {
					st.setNote("etunnel failed: " + err.Error())
					s.refreshConnectionPanel(st, render)
					return
				}
				st.setNote("etunnel active.")
				if invite.URL != "" {
					if s.webuiPanel == st {
						s.showConnectionPanelQR(st, invite.URL, invite.QRCode, "Scan to open the public WebUI")
						return
					}
					s.OpenQRDialog("etunnel QR", invite.URL, invite.QRCode, "Scan to open the public WebUI")
				}
			})
		}})
	}
	if hasLocal {
		actions = append(actions, connectionPanelAction{key: 'c', label: "Copy local URL [c]", desc: "Copy the local WebUI address to the clipboard.", run: func(st *connectionPanelState) {
			u := localURL()
			if u == "" {
				st.setNote("Local WebUI is not running.")
				return
			}
			if s.app.CopyText(u) {
				st.setNote("Copied local WebUI URL.")
			}
		}})
	}
	if hasET {
		if s.opts.OnETunnelStop != nil {
			actions = append(actions, connectionPanelAction{key: 'x', label: "Stop tunnel [x]", desc: "Stop the active public WebUI tunnel.", run: func(st *connectionPanelState) {
				if err := s.opts.OnETunnelStop(); err != nil {
					st.setNote(fmt.Sprintf(s.trUI("Stop failed: %s"), err.Error()))
					return
				}
				st.setNote("etunnel stopped.")
			}})
		}
		if s.opts.OnETunnelStatus != nil {
			actions = append(actions, connectionPanelAction{key: 'q', label: "Show QR code [q]", desc: "Show the public WebUI QR code in this panel.", run: func(st *connectionPanelState) {
				status := etStatus()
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
			}})
		}
		if s.opts.OnETunnelLogin != nil {
			actions = append(actions, connectionPanelAction{key: 'l', label: "Log in [l]", desc: "Open the etunnel authorization page in your browser.", run: func(st *connectionPanelState) {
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
				safego.Go("tui2-etunnel-login-result", func() {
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
				})
			}})
		}
		if s.opts.OnETunnelSetup != nil {
			actions = append(actions, connectionPanelAction{key: 'e', label: "Configure [e]", desc: "Configure the etunnel subdomain and API token.", run: func(st *connectionPanelState) {
				s.openETunnelSetupDialog(st, render)
			}})
		}
	}
	actions = append(actions, connectionPanelAction{key: 'r', label: "Refresh status [r]", desc: "Reload this status panel.", run: func(st *connectionPanelState) { st.setNote("") }})
	s.webuiPanel = s.openConnectionPanel("webui.panel", "WebUI", 80, render, actions)
}

// OpenETPanel is kept for /et commands; it opens the same unified WebUI
// panel that contains the public etunnel controls.
func (s *Shell) OpenETPanel() {
	s.OpenWebUIPanel()
}

func (s *Shell) openInBrowser(target string) error {
	target = strings.TrimSpace(target)
	if target == "" {
		return fmt.Errorf("URL is empty")
	}
	if s.opts.OnOpenURL == nil {
		return fmt.Errorf("opening a browser is not available in this session")
	}
	if err := s.opts.OnOpenURL(target); err != nil {
		return err
	}
	s.toast(s.trUI("Opened in browser"), s.theme.Success)
	return nil
}

// OpenSharePanel shows mobile-share status and controls. The QR code is a
// separate modal so it stays square and scannable.
func (s *Shell) OpenSharePanel() {
	if s.sharePanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	if s.opts.OnShareStart == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: s.trUI("Sharing is not available in this session.")}, true)
		s.SetStatus("Sharing unavailable")
		return
	}
	render := func(st *connectionPanelState) string {
		status := ""
		if s.opts.OnShareStatus != nil {
			status = strings.TrimSpace(s.opts.OnShareStatus())
		}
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
			if s.opts.OnShareStatus != nil && strings.TrimSpace(s.opts.OnShareStatus()) != "" {
				st.setNote(s.trUI("Share is already active."))
				return
			}
			st.setNote(s.trUI("Starting share tunnel…"))
			s.startShareAsync(func(invite ShareInvite, err error) {
				if err != nil {
					st.setNote(fmt.Sprintf(s.trUI("Share failed: %s"), err.Error()))
				} else {
					st.setNote(s.trUI("Share active."))
				}
			})
		}},
		{key: 'x', label: "Stop sharing [x]", desc: "Stop the active mobile pairing tunnel.", run: func(st *connectionPanelState) {
			if err := s.stopShare(); err != nil {
				st.setNote(fmt.Sprintf(s.trUI("Stop failed: %s"), err.Error()))
				return
			}
			st.setNote(s.trUI("Share stopped."))
		}},
		{key: 'q', label: "Show QR code [q]", desc: "Open the pairing QR code in a scannable dialog.", run: func(st *connectionPanelState) {
			if strings.TrimSpace(s.lastShareInvite.URL) == "" {
				st.setNote(s.trUI("Start the share first."))
				return
			}
			s.OpenQRDialog("Mobile share QR", s.lastShareInvite.URL, s.lastShareInvite.QRCode, "Scan with GGCode Mobile")
		}},
		{key: 'r', label: "Refresh status [r]", desc: "Reload this status panel.", run: func(st *connectionPanelState) { st.setNote("") }},
	}
	s.sharePanel = s.openConnectionPanel("share.panel", "Mobile share", 72, render, actions)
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
