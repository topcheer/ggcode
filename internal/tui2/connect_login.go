package tui2

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/security"
)

// tui2-retirement S5#40 / S5#41: the /connect page's vendor logins - GitHub
// Copilot's device flow (the "enterprise" endpoint asks for the enterprise
// URL first) and the Claude OAuth login - the two the legacy provider panel
// ran with `l` / `x` and no tui2 caller did. `o` on a row that offers one
// starts the login, `x` on a row with a stored one logs out. The host runs
// the flow on a goroutine (OnConnectLogin) and reports the code / URL back
// through a prompt while it waits; the page shows them in a dialog over the
// list, and esc (or Cancel) cancels the flow's ctx. Nothing here sees a
// token: the host stores it where it resolves it and the row reports only
// whether a login is stored.

// connectLoginFlow is the page's pending vendor login. The goroutine's
// callbacks (prompt, result) hop through s.ui; everything else runs on the UI
// goroutine, so the busy guard is a plain pointer compare.
type connectLoginFlow struct {
	vendor, endpoint string
	name             string
	cancel           context.CancelFunc
	prompt           ConnectLoginPrompt
	dlg              *widgets.Dialog
	body             *widgets.Text
	copied           string // device code already auto-copied (a repeated prompt must not copy again)
	done             bool   // the flow ended by itself: the dialog's close is not a cancel
}

// connectLoginURLForm is the enterprise URL prompt a Copilot enterprise login
// starts with: one input (prefilled with the stored URL), Log in and Cancel.
type connectLoginURLForm struct {
	dlg     *widgets.Dialog
	input   *widgets.Input
	errText *widgets.Text
}

// connectLoginOffer reports what the row's login offers: the login itself (a
// row that takes one - a re-login of a stored login included) and the logout
// (only with a stored login).
func connectLoginOffer(info ConnectInfo) (login, logout bool) {
	if info.Login == "" {
		return false, false
	}
	return true, info.LoggedIn
}

// connectLoginName is the vendor as the toasts and dialog title name it.
func connectLoginName(info ConnectInfo) string {
	if name := strings.TrimSpace(info.VendorName); name != "" {
		return name
	}
	return info.Vendor
}

// connectLoginDetail is the detail pane's login line of a row that offers a
// login: the stored enterprise URL and the keys; "" for every other row.
func (s *Shell) connectLoginDetail(info ConnectInfo) string {
	login, logout := connectLoginOffer(info)
	if !login && !logout {
		return ""
	}
	var parts []string
	if u := strings.TrimSpace(info.LoginURL); u != "" {
		parts = append(parts, u)
	}
	if login {
		parts = append(parts, s.trUI("`o` log in"))
	}
	if logout {
		parts = append(parts, s.trUI("`x` log out"))
	}
	return strings.Join(parts, " \u00b7 ")
}

// connectLoginKey is `o` on the list: the selected row's vendor login. The
// Copilot enterprise endpoint asks for the enterprise URL first; every other
// login starts at once. A login already running, a session without the host
// hook or a row without a login answers with a toast and does nothing.
func (s *Shell) connectLoginKey(info ConnectInfo) {
	login, _ := connectLoginOffer(info)
	if !login {
		return
	}
	if s.connectLogin != nil {
		s.toast(s.trUI("Login already in progress"), s.theme.Warning)
		return
	}
	if s.opts.OnConnectLogin == nil {
		s.toast(s.trUI("Login is unavailable in this session"), s.theme.Warning)
		return
	}
	if info.LoginAskURL {
		s.connectLoginURLPrompt(info)
		return
	}
	s.connectLoginStart(info, "")
}

// connectLoginStart runs the login for info in the background. The flow is
// registered and its dialog opened before the goroutine starts, so a second
// `o` sees the busy state and the prompt always has somewhere to land. The
// ctx is the flow's: esc on the dialog or its Cancel cancels it, which ends
// the host's wait (context cancel).
func (s *Shell) connectLoginStart(info ConnectInfo, enterpriseURL string) {
	ctx, cancel := context.WithCancel(context.Background())
	fl := &connectLoginFlow{vendor: info.Vendor, endpoint: info.Endpoint, name: connectLoginName(info), cancel: cancel}
	s.connectLogin = fl
	if !s.openConnectLoginDialog(fl) {
		cancel()
		s.connectLogin = nil
		return
	}
	s.SetStatus(fl.name + ": " + s.trUI("waiting for the browser login"))
	debug.Log("tui2-connect-login", "login started vendor=%s endpoint=%s enterprise=%t", info.Vendor, info.Endpoint, enterpriseURL != "")
	safego.Go("tui2-connect-login", func() {
		who, err := s.opts.OnConnectLogin(ctx, info.Vendor, info.Endpoint, enterpriseURL, func(p ConnectLoginPrompt) {
			s.ui(func() { s.connectLoginPrompted(fl, p) })
		})
		s.ui(func() { s.connectLoginFinished(fl, who, err) })
	})
}

// connectLoginBody is the dialog's text while the login waits: the starting
// line until the flow has its page, then the verification URL and the device
// code to enter there, and a note when the browser did not open by itself.
func (s *Shell) connectLoginBody(fl *connectLoginFlow) string {
	u := strings.TrimSpace(fl.prompt.URL)
	code := strings.TrimSpace(fl.prompt.UserCode)
	if u == "" {
		return s.trUI("Starting the login...")
	}
	var lines []string
	if code != "" {
		lines = append(lines, fmt.Sprintf(s.trUI("Visit %s and enter:"), u), code)
	} else {
		lines = append(lines, fmt.Sprintf(s.trUI("Visit %s"), u))
	}
	if fl.prompt.OpenErr != nil {
		lines = append(lines, s.trUI("The browser did not open by itself."))
	}
	return strings.Join(lines, "\n")
}

// openConnectLoginDialog shows the login's dialog over the list: the body is
// the prompt (filled in as the flow reports it), the footer offers Open
// browser and Cancel; esc closes it, which cancels the flow. False when the
// dialog could not be pushed (another layer owns the screen).
func (s *Shell) openConnectLoginDialog(fl *connectLoginFlow) bool {
	th := s.theme
	cleanup := func() {
		fl.dlg = nil
		fl.body = nil
		if s.connectLogin == fl && !fl.done {
			// The user backed out: end the flow's wait. The goroutine reports
			// the cancellation afterwards and finds the flow gone.
			fl.cancel()
			s.connectLogin = nil
			s.toast(s.trUI("Login cancelled"), s.theme.Warning)
			s.SetStatus(fl.name + ": " + s.trUI("Login cancelled"))
			debug.Log("tui2-connect-login", "login cancelled vendor=%s", fl.vendor)
		}
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "connect.login",
		Title:       fmt.Sprintf(s.trUI("Log in to %s"), fl.name),
		Width:       76,
		ScrollBody:  true,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	body := widgets.NewText("connect.login.body", widgets.TextOptions{
		Text:  s.connectLoginBody(fl),
		Style: core.Style{Fg: th.Text},
		Wrap:  textutil.WrapWord,
	})
	dlg.Body.AddChild(body.Node)
	fl.body = body
	hint := widgets.NewText("connect.login.hint", widgets.TextOptions{
		Text: s.trUI("esc to cancel"), Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap,
	})
	hint.Node.Style.FlexGrow = 1
	dlg.Footer.AddChild(hint.Node)
	openBtn := widgets.NewButton("connect.login.open", widgets.ButtonOptions{
		Label: s.trUI("Open browser"), Style: core.Style{Fg: th.Accent, Bold: true}, Padding: core.Symmetric(0, 1),
		OnClick: func() { s.connectLoginOpenBrowser(fl) },
	})
	cancelBtn := widgets.NewButton("connect.login.cancel", widgets.ButtonOptions{
		Label: s.trUI("Cancel"), Style: core.Style{Fg: th.Muted}, Padding: core.Symmetric(0, 1), OnClick: dlg.Close,
	})
	openBtn.Node.Style.FlexShrink = 0
	cancelBtn.Node.Style.FlexShrink = 0
	dlg.Footer.AddChild(openBtn.Node)
	dlg.Footer.AddChild(cancelBtn.Node)
	// A small terminal clamps the card; the body then scrolls (a Claude
	// authorize URL is long) instead of being cut off.
	bindDialogScrollKeys(dlg)
	fl.dlg = dlg
	s.connectLoginResize(fl)
	r := route.Route{Kind: route.Dialog, ID: "connect.login"}
	s.nav.Bind(r, opentui.ViewBinding{Node: dlg.Root, Focus: openBtn.Node, Modal: true, Close: dlg.Close, OnClose: dlg.Close})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
		return false
	}
	return true
}

// connectLoginResize refits the dialog to its body: as many rows as the text
// wraps to at the dialog width, so the code and the URL are shown in full
// where the terminal has the rows (a Claude authorize URL is long); a
// smaller terminal clamps the card and the body scrolls instead.
func (s *Shell) connectLoginResize(fl *connectLoginFlow) {
	if fl == nil || fl.dlg == nil || fl.body == nil {
		return
	}
	lines := imConfirmBodyLines(fl.body.Value, 76)
	if lines < 1 {
		lines = 1
	}
	fl.body.Node.Style.Height = core.Px(lines)
	fl.body.Node.MarkDirty()
	fl.dlg.Card.Style.Height = core.Px(6 + lines)
	fl.dlg.Card.MarkDirty()
}

// connectLoginPrompted stores a prompt the host sent while the login waits:
// the dialog shows the code and the URL (the first device code is copied to
// the clipboard, like the /mcp login and the legacy panel did), and when the
// browser did not open by itself the page URL also lands in the transcript -
// the way in from a remote terminal.
func (s *Shell) connectLoginPrompted(fl *connectLoginFlow, p ConnectLoginPrompt) {
	if s.connectLogin != fl {
		return // cancelled or replaced: the goroutine is winding down
	}
	fl.prompt = p
	debug.Log("tui2-connect-login", "prompt vendor=%s url=%q hasCode=%t openErr=%v", fl.vendor, p.URL, p.UserCode != "", p.OpenErr)
	if code := strings.TrimSpace(p.UserCode); code != "" && code != fl.copied {
		fl.copied = code
		if s.app != nil && s.app.CopyText(code) {
			s.toast(s.trUI("Device code copied to clipboard."), s.theme.Success)
		} else {
			s.toast(s.trUI("Copying the device code failed."), s.theme.Warning)
		}
	}
	if p.OpenErr != nil && strings.TrimSpace(p.URL) != "" {
		// The DevEco login's shape: the URL on its own row under the reason,
		// or the one-line "visit and enter" with the code for a device flow.
		text := fl.name + ": " + s.trUI("the browser did not open; sign in at") + "\n" + strings.TrimSpace(p.URL)
		if code := strings.TrimSpace(p.UserCode); code != "" {
			text = fl.name + ": " + fmt.Sprintf(s.trUI("Visit %s and enter:"), strings.TrimSpace(p.URL)) + " " + code
		}
		s.appendEntry(&Entry{Kind: EntrySystem, Text: text}, true)
	}
	if fl.body != nil {
		fl.body.SetText(s.connectLoginBody(fl))
		s.connectLoginResize(fl)
	}
	if s.connectPanel != nil {
		s.connectPanel.refresh(true)
	}
}

// connectLoginOpenBrowser is the dialog's Open browser button: it opens the
// prompt's page when there is one; a failure leaves the URL on screen.
func (s *Shell) connectLoginOpenBrowser(fl *connectLoginFlow) {
	u := strings.TrimSpace(fl.prompt.URL)
	if u == "" {
		s.toast(s.trUI("No verification URL to open yet"), s.theme.Warning)
		return
	}
	if err := s.openInBrowser(u); err != nil {
		debug.Log("tui2-connect-login", "open browser failed vendor=%s", fl.vendor)
		s.toast(fmt.Sprintf(s.trUI("the browser did not open; sign in at %s"), u), s.theme.Danger)
	}
}

// connectLoginFinished lands the login result on the UI goroutine. The flow
// is only settled while it is still the page's: a cancel in between dropped
// it and the answer is no longer wanted. A success closes the dialog and the
// row reads logged in on the refresh; a cancel is silent here (the dialog's
// close already said so), a timeout and every other failure is a toast with
// the host's text, redacted.
func (s *Shell) connectLoginFinished(fl *connectLoginFlow, who string, err error) {
	if s.connectLogin != fl {
		return
	}
	fl.done = true
	if fl.dlg != nil {
		fl.dlg.Close()
	}
	fl.cancel()
	s.connectLogin = nil
	name := fl.name
	switch {
	case err == nil:
		debug.Log("tui2-connect-login", "login succeeded vendor=%s", fl.vendor)
		msg := fmt.Sprintf(s.trUI("Logged in to %s"), name)
		if who = strings.TrimSpace(who); who != "" {
			msg += " (" + fmt.Sprintf(s.trUI("logged in as %s"), who) + ")"
		}
		s.toast(msg, s.theme.Success)
		s.SetStatus(name + ": " + s.trUI("logged in"))
	case errors.Is(err, context.Canceled):
		// Said by the dialog's close already; nothing ran on past it.
		s.SetStatus(name + ": " + s.trUI("Login cancelled"))
	case errors.Is(err, context.DeadlineExceeded):
		debug.Log("tui2-connect-login", "login timed out vendor=%s", fl.vendor)
		s.toast(s.trUI("Login timed out; check the connection and try again"), s.theme.Danger)
		s.SetStatus(name + ": " + s.trUI("login failed"))
	default:
		debug.Log("tui2-connect-login", "login failed vendor=%s", fl.vendor)
		text := security.RedactForDisplay(strings.TrimSpace(err.Error()))
		s.toast(fmt.Sprintf(s.trUI("Login failed: %s"), text), s.theme.Danger)
		s.SetStatus(name + ": " + s.trUI("login failed"))
	}
	if s.connectPanel != nil {
		s.connectPanel.refresh(true)
	}
}

// connectLogoutKey is `x` on the list: drop the selected row's stored login
// through the host; the row reads not logged in on the refresh. A failed
// logout is a toast and changes nothing.
func (s *Shell) connectLogoutKey(info ConnectInfo) {
	_, logout := connectLoginOffer(info)
	if !logout {
		return
	}
	if s.connectLogin != nil {
		s.toast(s.trUI("Login already in progress"), s.theme.Warning)
		return
	}
	if s.opts.OnConnectLogout == nil {
		s.toast(s.trUI("Logout is unavailable in this session"), s.theme.Warning)
		return
	}
	name := connectLoginName(info)
	if err := s.opts.OnConnectLogout(info.Vendor, info.Endpoint); err != nil {
		s.toast(fmt.Sprintf(s.trUI("Logout failed: %s"), s.connectSafeError("logout", info.Vendor, info.Endpoint, err)), s.theme.Danger)
		return
	}
	s.toast(fmt.Sprintf(s.trUI("Logged out of %s"), name), s.theme.Success)
	s.SetStatus(fmt.Sprintf(s.trUI("Logged out of %s"), name))
	if s.connectPanel != nil {
		s.connectPanel.refresh(true)
	}
}

// connectLoginURLPrompt opens the enterprise URL form for a Copilot
// enterprise login: the input starts from the stored URL, Enter or Log in
// starts the login with it (blank signs in to GitHub.com), esc cancels.
func (s *Shell) connectLoginURLPrompt(info ConnectInfo) {
	if s.connectLoginURL != nil || s.approval != nil {
		return
	}
	th := s.theme
	st := &connectLoginURLForm{}
	cleanup := func() {
		if st.input != nil {
			st.input.SetValue("")
		}
		s.connectLoginURL = nil
		st.dlg = nil
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "connect.login.url",
		Title:       fmt.Sprintf(s.trUI("Log in to %s"), connectLoginName(info)),
		Width:       76,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	// A compact card that fits a small terminal's modal budget: the label (with
	// the format hint), the input and the error line, over the dialog's four
	// rows of chrome (title, footer, border).
	dlg.Card.Style.Height = core.Px(9)
	dlg.Body.Style.Gap = 1
	label := widgets.NewText("connect.login.url.label", widgets.TextOptions{
		Text: s.trUI("Enterprise URL (https://github.<enterprise>/ - blank = GitHub.com)"), Style: core.Style{Fg: th.Muted},
		Wrap: textutil.NoWrap, Truncate: true,
	})
	label.Node.Style.Height = core.Px(1)
	dlg.Body.AddChild(label.Node)
	input := widgets.NewInput("connect.login.url.input", widgets.InputOptions{
		Style: core.Style{Bg: th.Panel, Fg: th.Text}, FocusStyle: core.Style{Bg: th.Panel, Fg: th.Text},
		CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg}, Placeholder: "https://github.example.com/",
		Value:    strings.TrimSpace(info.LoginURL),
		OnSubmit: func(string) { s.submitConnectLoginURL(st, info) }, OnCancel: dlg.Close,
	})
	input.Node.Style.Width = core.Percent(100)
	dlg.Body.AddChild(input.Node)
	st.input = input
	// The error line sits under the input, empty until a bad URL is typed.
	errText := widgets.NewText("connect.login.url.error", widgets.TextOptions{Style: core.Style{Fg: th.Danger}, Wrap: textutil.NoWrap, Truncate: true})
	errText.Node.Style.Height = core.Px(1)
	dlg.Body.AddChild(errText.Node)
	st.errText = errText
	hint := widgets.NewText("connect.login.url.foot", widgets.TextOptions{Text: s.trUI("enter continue \u00b7 esc cancel"), Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap})
	hint.Node.Style.FlexGrow = 1
	dlg.Footer.AddChild(hint.Node)
	okBtn := widgets.NewButton("connect.login.url.ok", widgets.ButtonOptions{
		Label: s.trUI("Log in"), Style: core.Style{Fg: th.Success, Bold: true}, Padding: core.Symmetric(0, 1),
		OnClick: func() { s.submitConnectLoginURL(st, info) },
	})
	cancelBtn := widgets.NewButton("connect.login.url.cancel", widgets.ButtonOptions{
		Label: s.trUI("Cancel"), Style: core.Style{Fg: th.Muted}, Padding: core.Symmetric(0, 1), OnClick: dlg.Close,
	})
	okBtn.Node.Style.FlexShrink = 0
	cancelBtn.Node.Style.FlexShrink = 0
	dlg.Footer.AddChild(okBtn.Node)
	dlg.Footer.AddChild(cancelBtn.Node)
	st.dlg = dlg
	s.connectLoginURL = st
	r := route.Route{Kind: route.Dialog, ID: "connect.login.url"}
	s.nav.Bind(r, opentui.ViewBinding{Node: dlg.Root, Focus: input.Node, Modal: true, Close: dlg.Close, OnClose: cleanup})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}

// connectValidEnterpriseURL accepts a GitHub enterprise host, with or without
// the scheme (the auth package normalizes it the same way); blank is valid
// and means GitHub.com.
func connectValidEnterpriseURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return true
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	return err == nil && strings.TrimSpace(u.Hostname()) != ""
}

// submitConnectLoginURL validates the typed enterprise URL and starts the
// login with it; a bad URL is explained in the form's error line.
func (s *Shell) submitConnectLoginURL(st *connectLoginURLForm, info ConnectInfo) {
	if st == nil || s.connectLoginURL != st {
		return
	}
	raw := strings.TrimSpace(st.input.Value())
	if !connectValidEnterpriseURL(raw) {
		st.errText.SetText(s.trUI("Enter a GitHub enterprise URL such as https://github.example.com/, or leave it blank."))
		s.app.Focus(st.input.Node)
		return
	}
	st.errText.SetText("")
	st.input.SetValue("")
	st.dlg.Close()
	s.connectLoginStart(info, raw)
}
