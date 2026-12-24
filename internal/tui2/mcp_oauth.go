package tui2

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/security"
)

// MCP OAuth login flow states (Shell.mcpOAuth[name].state).
const (
	mcpOAuthWaiting    = "waiting"    // the host is waiting for the user (its prompt may still be on the way)
	mcpOAuthAuthorized = "authorized" // token stored; the host is reconnecting
	mcpOAuthExpired    = "expired"    // the device code / poll window expired
	mcpOAuthFailed     = "failed"     // denied, or any other host-mapped failure
)

// mcpOAuthFlow is one login the /mcp panel started. The login goroutine's
// callbacks (prompt, result) hop through s.ui; every other access happens on
// the UI goroutine, so the busy guard is a plain map lookup.
type mcpOAuthFlow struct {
	cancel    context.CancelFunc
	state     string
	prompt    MCPOAuthPrompt
	errText   string // host-mapped failure text, redacted for display
	startedAt time.Time
	promptAt  time.Time // when the current prompt arrived; ExpiresIn counts from here
	copied    string    // user code already auto-copied (a repeated prompt must not copy again)
}

// mcpOAuthDur renders a duration for the waiting line: "12s", "4m48s", "1h02m".
func mcpOAuthDur(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	default:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

// mcpOAuthWaitingLine is the "waiting for authorization..." line with the
// elapsed time and, when the host said how long the code stays valid, the
// time left. It is part of the Poll signature so the countdown stays live.
func (s *Shell) mcpOAuthWaitingLine(fl *mcpOAuthFlow) string {
	if fl == nil {
		return ""
	}
	elapsed := mcpOAuthDur(time.Since(fl.startedAt))
	if fl.prompt.ExpiresIn > 0 && !fl.promptAt.IsZero() {
		left := fl.prompt.ExpiresIn - time.Since(fl.promptAt)
		if left < 0 {
			left = 0
		}
		return fmt.Sprintf(s.trUI("waiting for authorization... (%s elapsed, %s left)"), elapsed, mcpOAuthDur(left))
	}
	return fmt.Sprintf(s.trUI("waiting for authorization... (%s elapsed)"), elapsed)
}

// mcpOAuthSignature is what the Poll ticker compares to decide that a flow's
// displayed state changed: state, prompt, failure text and the live waiting
// line, over the servers in a stable order.
func (s *Shell) mcpOAuthSignature() string {
	if len(s.mcpOAuth) == 0 {
		return ""
	}
	names := make([]string, 0, len(s.mcpOAuth))
	for name := range s.mcpOAuth {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		fl := s.mcpOAuth[name]
		openErr := ""
		if fl.prompt.OpenErr != nil {
			openErr = fl.prompt.OpenErr.Error()
		}
		fmt.Fprintf(&b, "%s\x1f%s\x1f%s\x1f%s\x1f%s\x1f%s\x1f%s\x1e", name, fl.state, fl.prompt.VerifyURL, fl.prompt.UserCode, fl.prompt.Note, openErr, fl.errText)
		if fl.state == mcpOAuthWaiting {
			b.WriteString(s.mcpOAuthWaitingLine(fl))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// mcpOAuthPoll reports whether a flow's displayed state changed since the
// last call; the /mcp Poll ticker refreshes the panel then.
func (s *Shell) mcpOAuthPoll() bool {
	sig := s.mcpOAuthSignature()
	if sig == s.mcpOAuthSig {
		return false
	}
	s.mcpOAuthSig = sig
	return true
}

// mcpOAuthCancelAll cancels every login ctx and forgets the flows: the panel
// closed for good (the edit-form round trip keeps them through
// mcpKeepFlowsOnClose). A goroutine still running then finds its flow gone
// when it reports back and does nothing.
func (s *Shell) mcpOAuthCancelAll() {
	for _, fl := range s.mcpOAuth {
		fl.cancel()
	}
	s.mcpOAuth = nil
	s.mcpOAuthSig = ""
}

// mcpOAuthDrop cancels and forgets the flow of one server (reset, uninstall,
// or a retry that replaces it).
func (s *Shell) mcpOAuthDrop(name string) {
	if fl := s.mcpOAuth[name]; fl != nil {
		fl.cancel()
		delete(s.mcpOAuth, name)
	}
}

// mcpOAuthSettled drops authorized flows whose server the host now reports
// connected (not pending, not auth-required), so the success line does not
// outlive the reconnect it announced.
func (s *Shell) mcpOAuthSettled() {
	for name, fl := range s.mcpOAuth {
		if fl.state != mcpOAuthAuthorized {
			continue
		}
		if info := s.mcpInfoByName(name); info != nil && info.Connected && !info.OAuthRequired && !info.Pending {
			delete(s.mcpOAuth, name)
		}
	}
}

// mcpRefetch re-reads the host's server list into the panel's snapshot; the
// Poll ticker would otherwise pick the change up a few seconds later.
func (s *Shell) mcpRefetch() {
	if s.opts.MCPProvider != nil {
		s.mcpInfos = s.opts.MCPProvider()
	}
}

// mcpPanelRefresh re-renders the open /mcp panel in place. Nothing to do when
// it is closed (the edit form may be open on top of where it was).
func (s *Shell) mcpPanelRefresh() {
	if s.mcpPanel != nil {
		s.mcpPanel.refresh(true)
	}
}

// mcpOAuthLoginKey is `l` on the list: start the login for a server the host
// says needs authentication, or retry one whose earlier flow expired / failed.
// A waiting flow is the per-server busy guard; a connected server has nothing
// to log in to. An authorized flow is final once the reconnected server is no
// longer asking for a login; while the host still reports OAuthRequired (the
// post-save reconnect was refused), `l` restarts the login instead of being a
// dead key (#6224 review).
func (s *Shell) mcpOAuthLoginKey(name string) {
	fl := s.mcpOAuth[name]
	if fl != nil && fl.state == mcpOAuthWaiting {
		s.toast(s.trUI("Login already in progress"), s.theme.Warning)
		return
	}
	if fl != nil && fl.state == mcpOAuthAuthorized {
		if info := s.mcpInfoByName(name); info == nil || !info.OAuthRequired {
			return
		}
	}
	if fl == nil {
		info := s.mcpInfoByName(name)
		if info == nil || !info.OAuthRequired {
			s.toast(fmt.Sprintf(s.trUI("No login needed for %s"), name), s.theme.Warning)
			return
		}
	}
	if s.opts.OnMCPOAuthLogin == nil {
		s.toast(s.trUI("MCP login is unavailable in this session"), s.theme.Warning)
		return
	}
	if s.running {
		s.toast(s.trUI("Run in progress · MCP actions are read-only while running"), s.theme.Warning)
		return
	}
	if fl != nil {
		fl.cancel()
	}
	s.mcpOAuthStart(name)
}

// mcpOAuthStart runs the login for name in the background. The flow is
// registered before the goroutine starts so a second `l` sees the busy state;
// the host reports its prompt through s.ui (the first device code is copied
// to the clipboard like the legacy TUI did) and the result lands on the UI
// goroutine with the flow-identity guard. The ctx is the panel's: it is
// cancelled when the panel closes or the server's auth is reset.
func (s *Shell) mcpOAuthStart(name string) {
	ctx, cancel := context.WithCancel(context.Background())
	fl := &mcpOAuthFlow{cancel: cancel, state: mcpOAuthWaiting, startedAt: time.Now()}
	if s.mcpOAuth == nil {
		s.mcpOAuth = map[string]*mcpOAuthFlow{}
	}
	s.mcpOAuth[name] = fl
	s.SetStatus(fmt.Sprintf(s.trUI("Waiting for %s device authorization..."), name))
	debug.Log("tui2-mcp-oauth", "login started server=%s", name)
	s.mcpPanelRefresh()
	safego.Go("tui2-mcp-oauth", func() {
		err := s.opts.OnMCPOAuthLogin(ctx, name, func(p MCPOAuthPrompt) {
			s.ui(func() { s.mcpOAuthPrompted(name, fl, p) })
		})
		s.ui(func() { s.mcpOAuthFinished(name, fl, err) })
	})
}

// mcpOAuthPrompted stores a prompt the host sent while the login waits. The
// first device code is copied automatically; a repeated prompt carrying the
// same code (a later note, say) does not copy again.
func (s *Shell) mcpOAuthPrompted(name string, fl *mcpOAuthFlow, p MCPOAuthPrompt) {
	if s.mcpOAuth[name] != fl {
		return // reset / replaced / dropped on close: the goroutine is winding down
	}
	fl.state = mcpOAuthWaiting
	fl.prompt = p
	fl.promptAt = time.Now()
	debug.Log("tui2-mcp-oauth", "prompt server=%s url=%q hasCode=%t note=%q openErr=%v", name, p.VerifyURL, p.UserCode != "", p.Note, p.OpenErr)
	if code := strings.TrimSpace(p.UserCode); code != "" && code != fl.copied {
		fl.copied = code
		s.mcpCopyCode(code)
	}
	s.mcpPanelRefresh()
}

// mcpOAuthFinished lands the login result on the UI goroutine. The flow is
// only updated while it is still the panel's flow for that server: a close
// (cancel + drop) or a reset in between means the answer is no longer wanted.
// The host already mapped the error to user text (never the provider's 401
// mapping); the shell redacts it as a belt and never routes it through
// userFacingError.
func (s *Shell) mcpOAuthFinished(name string, fl *mcpOAuthFlow, err error) {
	if s.mcpOAuth[name] != fl {
		return
	}
	fl.cancel()
	if err != nil {
		fl.errText = security.RedactForDisplay(s.trUI(strings.TrimSpace(err.Error())))
		fl.state = mcpOAuthFailed
		if errors.Is(err, context.DeadlineExceeded) || strings.Contains(strings.ToLower(err.Error()), "expired") {
			fl.state = mcpOAuthExpired
		}
		debug.Log("tui2-mcp-oauth", "login failed server=%s state=%s", name, fl.state)
		msg := fmt.Sprintf(s.trUI("MCP OAuth failed for %s: %v"), name, fl.errText)
		s.SetStatus(msg)
		s.toast(msg, s.theme.Danger)
		s.mcpPanelRefresh()
		return
	}
	fl.state = mcpOAuthAuthorized
	fl.errText = ""
	debug.Log("tui2-mcp-oauth", "login succeeded server=%s", name)
	msg := fmt.Sprintf(s.trUI("MCP server %s authenticated successfully"), name)
	s.SetStatus(msg)
	s.toast(msg, s.theme.Success)
	s.mcpRefetch()
	s.mcpOAuthSettled()
	s.mcpPanelRefresh()
}

// mcpCopyCode puts a device user code on the clipboard. CopyText only refuses
// an empty string, so the failure toast has no detail to add.
func (s *Shell) mcpCopyCode(code string) {
	if s.app != nil && s.app.CopyText(code) {
		s.toast(s.trUI("Device code copied to clipboard."), s.theme.Success)
		return
	}
	s.toast(s.trUI("Copying the device code failed."), s.theme.Warning)
}

// mcpOAuthCopyKey is `c` on the list: copy the device code of the selected
// server's flow; the browser flow has no code, so its URL is copied instead.
func (s *Shell) mcpOAuthCopyKey(name string) {
	fl := s.mcpOAuth[name]
	if fl == nil {
		s.toast(s.trUI("No device code to copy yet"), s.theme.Warning)
		return
	}
	if code := strings.TrimSpace(fl.prompt.UserCode); code != "" {
		fl.copied = code
		s.mcpCopyCode(code)
		return
	}
	if url := strings.TrimSpace(fl.prompt.VerifyURL); url != "" {
		if s.app != nil && s.app.CopyText(url) {
			s.toast(s.trUI("Copied URL"), s.theme.Success)
			return
		}
		s.toast(s.trUI("Copying the URL failed."), s.theme.Warning)
		return
	}
	s.toast(s.trUI("No device code to copy yet"), s.theme.Warning)
}

// mcpOAuthOpenKey is `o` on the list: open the verification page in the
// browser. A failure leaves the URL in the toast, the same wording the vendor
// login uses.
func (s *Shell) mcpOAuthOpenKey(name string) {
	url := ""
	if fl := s.mcpOAuth[name]; fl != nil {
		url = strings.TrimSpace(fl.prompt.VerifyURL)
	}
	if url == "" {
		s.toast(s.trUI("No verification URL to open yet"), s.theme.Warning)
		return
	}
	s.SetStatus(fmt.Sprintf(s.trUI("Opening browser for MCP server %s authentication..."), name))
	if err := s.openInBrowser(url); err != nil {
		debug.Log("tui2-mcp-oauth", "open browser failed server=%s", name)
		s.toast(fmt.Sprintf(s.trUI("the browser did not open; sign in at %s"), url), s.theme.Danger)
	}
}

// mcpOAuthResetKey is `a` on the list: ask before deleting the server's stored
// credentials; the host callback runs only on the confirm button.
func (s *Shell) mcpOAuthResetKey(name string) {
	if s.mcpConfirmDlg != nil {
		return
	}
	if s.opts.OnMCPOAuthReset == nil {
		s.toast(s.trUI("Resetting MCP auth is unavailable in this session"), s.theme.Warning)
		return
	}
	if s.running {
		s.toast(s.trUI("Run in progress · MCP actions are read-only while running"), s.theme.Warning)
		return
	}
	s.openIMConfirmDialog(&s.mcpConfirmDlg, imConfirmDialog{
		ID: "mcp.reset", Title: s.trUI("Reset auth"), Width: 72,
		Body:         fmt.Sprintf(s.trUI("Delete the stored credentials for \u201c%s\u201d and reconnect? You will need to log in again."), name),
		ConfirmLabel: s.trUI("Reset auth"), ConfirmColor: s.theme.Warning,
		OnConfirm: func() { s.mcpOAuthReset(name) },
	})
}

func (s *Shell) mcpOAuthReset(name string) {
	if err := s.opts.OnMCPOAuthReset(name); err != nil {
		debug.Log("tui2-mcp-oauth", "reset failed server=%s", name)
		s.toast(fmt.Sprintf(s.trUI("Reset auth failed: %s"), security.RedactForDisplay(err.Error())), s.theme.Danger)
		s.SetStatus(s.trUI("Reset auth failed") + " \u00b7 " + name)
		return
	}
	s.mcpOAuthDrop(name)
	s.mcpRefetch()
	msg := fmt.Sprintf(s.trUI("Reset credentials for %s — reconnecting..."), name)
	s.SetStatus(msg)
	s.toast(msg, s.theme.Warning)
	s.mcpPanelRefresh()
}

// mcpOAuthUninstallKey is `x` on the list: ask before removing the server; the
// host callback runs only on the confirm button.
func (s *Shell) mcpOAuthUninstallKey(name string) {
	if s.mcpConfirmDlg != nil {
		return
	}
	if s.opts.OnMCPDelete == nil {
		s.toast(s.trUI("Uninstalling MCP servers is unavailable in this session"), s.theme.Warning)
		return
	}
	if s.running {
		s.toast(s.trUI("Run in progress · MCP actions are read-only while running"), s.theme.Warning)
		return
	}
	s.openIMConfirmDialog(&s.mcpConfirmDlg, imConfirmDialog{
		ID: "mcp.delete", Title: s.trUI("Uninstall server"), Width: 72,
		Body:         fmt.Sprintf(s.trUI("Uninstall MCP server \u201c%s\u201d? Its configuration and stored credentials are removed."), name),
		ConfirmLabel: s.trUI("Uninstall"), ConfirmColor: s.theme.Danger,
		OnConfirm: func() { s.mcpUninstall(name) },
	})
}

func (s *Shell) mcpUninstall(name string) {
	s.SetStatus(fmt.Sprintf(s.trUI("Uninstalling %s..."), name))
	if err := s.opts.OnMCPDelete(name); err != nil {
		debug.Log("tui2-mcp-oauth", "uninstall failed server=%s", name)
		s.toast(fmt.Sprintf(s.trUI("Uninstall failed: %s"), security.RedactForDisplay(err.Error())), s.theme.Danger)
		s.SetStatus(s.trUI("Uninstall failed") + " \u00b7 " + name)
		return
	}
	s.mcpOAuthDrop(name)
	s.mcpRefetch()
	msg := fmt.Sprintf(s.trUI("Uninstalled MCP server %s."), name)
	s.SetStatus(msg)
	s.toast(msg, s.theme.Success)
	s.mcpPanelRefresh()
}

// mcpOAuthHealthText is the stored-token health of a server the panel has no
// flow for: "authorized · expires <time>", "token expired", or - only when
// the server is asking for a login - "no token". "" when the host has no
// provider or the server simply holds no token.
func (s *Shell) mcpOAuthHealthText(name string, asking bool) string {
	if s.opts.MCPOAuthProvider == nil {
		return ""
	}
	h := s.opts.MCPOAuthProvider(name)
	switch {
	case h.Authorized:
		text := s.trUI("authorized")
		if !h.ExpiresAt.IsZero() {
			text += " \u00b7 " + fmt.Sprintf(s.trUI("expires %s"), h.ExpiresAt.Local().Format("2006-01-02 15:04"))
		}
		return text
	case h.Expired:
		return s.trUI("token expired")
	case asking:
		return s.trUI("no token")
	}
	return ""
}

// mcpOAuthBannerLines is the "MCP Device Authorization" block of the detail
// pane, one entry per paragraph: what the user must do for a server that needs
// authentication, or the state of the login the panel started. nil when there
// is nothing to say (a server that merely holds a token gets the health field
// instead). The device code is a Markdown code block (raw code, so it is
// greppable in the transcript) or, in the plain pane, spaced out like the
// legacy TUI did.
func (s *Shell) mcpOAuthBannerLines(info MCPInfo, md bool) []string {
	loginHint := s.trUI("Press `l` to log in")
	fl := s.mcpOAuth[info.Name]
	if fl == nil {
		if !info.OAuthRequired {
			return nil
		}
		lines := []string{fmt.Sprintf(s.trUI("MCP server %s requires authentication"), info.Name)}
		if h := s.mcpOAuthHealthText(info.Name, true); h != "" {
			lines = append(lines, h)
		}
		return append(lines, loginHint)
	}
	switch fl.state {
	case mcpOAuthAuthorized:
		lines := []string{fmt.Sprintf(s.trUI("MCP server %s authenticated successfully"), info.Name)}
		if info.Pending || info.OAuthRequired {
			lines = append(lines, s.trUI("authorized · reconnecting..."))
		}
		return lines
	case mcpOAuthExpired:
		return []string{s.trUI("Device code expired, please try again"), loginHint}
	case mcpOAuthFailed:
		text := fl.errText
		if text == "" {
			text = s.trUI("Login failed")
		}
		return []string{text, loginHint}
	}
	// waiting
	lines := []string{fmt.Sprintf(s.trUI("MCP server %s requires authentication"), info.Name)}
	url := strings.TrimSpace(fl.prompt.VerifyURL)
	if url == "" {
		return append(lines, fmt.Sprintf(s.trUI("Waiting for %s device authorization..."), info.Name))
	}
	if code := strings.TrimSpace(fl.prompt.UserCode); code != "" {
		lines = append(lines, fmt.Sprintf(s.trUI("Visit %s and enter:"), url))
		if md {
			// Inline code, not a fenced block: the renderer prefixes fenced
			// lines with a line-number gutter ("1 UC-1") - the user code must
			// read exactly as typed.
			lines = append(lines, "`"+code+"`")
		} else {
			lines = append(lines, strings.Join(strings.Split(code, ""), "   "))
		}
	} else {
		lines = append(lines, fmt.Sprintf(s.trUI("Visit %s"), url))
	}
	if fl.prompt.OpenErr != nil {
		lines = append(lines, fmt.Sprintf(s.trUI("the browser did not open; sign in at %s"), url))
	}
	if note := strings.TrimSpace(fl.prompt.Note); note != "" {
		lines = append(lines, s.trUI(note))
	}
	return append(lines, s.mcpOAuthWaitingLine(fl))
}

// mcpOAuthBanner is the Markdown form of the banner ("### MCP Device
// Authorization" plus its paragraphs); "" when there is none.
func (s *Shell) mcpOAuthBanner(info MCPInfo) string {
	lines := s.mcpOAuthBannerLines(info, true)
	if len(lines) == 0 {
		return ""
	}
	return "### " + s.trUI("MCP Device Authorization") + "\n\n" + strings.Join(lines, "\n\n") + "\n\n"
}

// mcpOAuthBannerPlain is the text-pane form of the banner; "" when none.
func (s *Shell) mcpOAuthBannerPlain(info MCPInfo) string {
	lines := s.mcpOAuthBannerLines(info, false)
	if len(lines) == 0 {
		return ""
	}
	return s.trUI("MCP Device Authorization") + "\n" + strings.Join(lines, "\n")
}
