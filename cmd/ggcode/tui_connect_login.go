package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/auth"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/tui2"
)

// tui2-retirement S5#40 / S5#41: the two vendor logins the legacy provider
// panel had and no tui2 caller ran - GitHub Copilot's device flow (with the
// enterprise URL) and the Claude OAuth login - plus their logins' logouts.
// The /connect page drives them through OnConnectLogin / OnConnectLogout; the
// tokens land in the auth package's store (~/.ggcode/provider_auth.json),
// exactly where config.ResolveEndpoint reads them, so nothing here hands a
// token to the page: the page learns only whether a login is stored.

// The legacy panel's login timeouts.
const (
	connectLoginStartTimeout = 30 * time.Second
	connectLoginWaitTimeout  = 5 * time.Minute
)

// The logins a /connect row offers (tui2.ConnectInfo.Login).
const (
	connectLoginCopilot = "copilot"
	connectLoginClaude  = "claude"
)

// connectLoginProvider names the store record a vendor's login lives in: the
// two vendors whose login the page runs itself. The auth_type check is the
// caller's (connectLoginFor); the login and logout themselves key on the
// vendor alone, so they never read the host's config off the UI goroutine.
func connectLoginProvider(vendor string) (kind, providerID string, ok bool) {
	switch vendor {
	case auth.ProviderGitHubCopilot:
		return connectLoginCopilot, auth.ProviderGitHubCopilot, true
	case auth.ProviderAnthropic:
		return connectLoginClaude, auth.ProviderAnthropic, true
	}
	return "", "", false
}

// connectLoginFor classifies an oauth row: the login it offers, the store
// record its token lives in and whether the login starts with an enterprise
// URL prompt (the built-in "enterprise" endpoint of GitHub Copilot). A key
// row, or another vendor's oauth (OpenCode's device login runs through
// `ggcode login opencode`), offers none.
func connectLoginFor(vendor, endpoint, authType string) (kind, providerID string, askURL bool) {
	if authType != "oauth" {
		return "", "", false
	}
	kind, providerID, ok := connectLoginProvider(vendor)
	if !ok {
		return "", "", false
	}
	return kind, providerID, kind == connectLoginCopilot && endpoint == "enterprise"
}

// connectLoginState reads the stored login of providerID: whether one is
// stored and the enterprise URL it was made with. A record with an access or a
// refresh token counts - an expired Claude access token still refreshes
// (config.refreshClaudeOAuthToken) - and a record without either reads as not
// logged in. A read error is returned to be logged and reads as not logged in.
func connectLoginState(providerID string) (loggedIn bool, enterpriseURL string, err error) {
	info, err := auth.DefaultStore().Load(providerID)
	if err != nil || info == nil {
		return false, "", err
	}
	if strings.TrimSpace(info.AccessToken) == "" && strings.TrimSpace(info.RefreshToken) == "" {
		return false, "", nil
	}
	return true, strings.TrimSpace(info.EnterpriseURL), nil
}

// connectLoginRow fills the login fields of a row from the store: the login
// it offers, the enterprise URL prompt, the stored URL and whether a login is
// stored. A store read failure is logged and reads as not logged in.
func connectLoginRow(row *tui2.ConnectInfo, vendor, endpoint, authType string) {
	kind, providerID, askURL := connectLoginFor(vendor, endpoint, authType)
	if kind == "" {
		return
	}
	loggedIn, loginURL, err := connectLoginState(providerID)
	if err != nil {
		debug.Log("tui2-connect", "login state of %s unavailable: %v", providerID, err)
	}
	row.Login, row.LoginAskURL, row.LoginURL, row.LoggedIn = kind, askURL, loginURL, loggedIn
}

// login is the page's OnConnectLogin (S5#40 / S5#41). It BLOCKS until the user
// is done, ctx ends (esc on the page) or the flow times out, and reports the
// page URL and - for the device flow - the code to enter there through show
// as soon as the flow has them, with the browser error when the page did not
// open by itself (the page prints the URL then). enterpriseURL is the GitHub
// enterprise the Copilot "enterprise" endpoint logs into ("" for GitHub.com;
// any other row's is dropped, as the legacy panel did). The token is stored
// where config.ResolveEndpoint reads it. who stays "": neither login reports
// an account (the auth package keeps none for them).
func (c *tuiConnect) login(ctx context.Context, vendor, endpoint, enterpriseURL string, show func(tui2.ConnectLoginPrompt)) (string, error) {
	kind, _, ok := connectLoginProvider(vendor)
	if !ok {
		return "", fmt.Errorf("vendor %q takes no login", vendor)
	}
	if endpoint != "enterprise" {
		enterpriseURL = ""
	}
	if kind == connectLoginClaude {
		return "", c.loginClaude(ctx, show)
	}
	return "", c.loginCopilot(ctx, enterpriseURL, show)
}

// httpClient / openLoginURL / claudeTokenEndpoint are the seams a test server
// plugs into: the zero tuiConnect runs the shipped defaults (http.DefaultClient
// for the device flow, the desktop's browser opener, the Claude token endpoint
// over http.DefaultClient). The Claude exchange keeps the default client on
// purpose: a test's device-flow client is pointed at its own fake GitHub.
func (c *tuiConnect) httpClient() *http.Client {
	if c != nil && c.loginHTTP != nil {
		return c.loginHTTP
	}
	return http.DefaultClient
}

func (c *tuiConnect) openLoginURL(target string) error {
	if c != nil && c.loginOpenURL != nil {
		return c.loginOpenURL(target)
	}
	return openTUI2Browser(target)
}

func (c *tuiConnect) claudeTokenEndpoint() auth.ClaudeTokenEndpoint {
	if c == nil {
		return auth.ClaudeTokenEndpoint{}
	}
	return auth.ClaudeTokenEndpoint{URL: c.claudeTokenURL}
}

// loginCopilot runs GitHub's device flow: the start call hands back the
// verification URL and the user code (shown at once), the poll runs until the
// user authorizes, denies, or the window closes. Only the enterprise endpoint
// passes an enterprise URL; the stored token carries it, which is how
// config.ResolveEndpoint finds the enterprise API base later.
func (c *tuiConnect) loginCopilot(ctx context.Context, enterpriseURL string, show func(tui2.ConnectLoginPrompt)) error {
	startCtx, cancelStart := context.WithTimeout(ctx, connectLoginStartTimeout)
	flow, err := auth.StartCopilotDeviceFlowWithClient(startCtx, c.httpClient(), enterpriseURL)
	cancelStart()
	if err != nil {
		return fmt.Errorf("starting the GitHub Copilot login: %w", err)
	}
	debug.Log("tui2-connect", "copilot device flow started domain=%s enterprise=%t", flow.Domain, flow.EnterpriseURL != "")
	if show != nil {
		show(tui2.ConnectLoginPrompt{URL: flow.VerificationURI, UserCode: flow.UserCode, OpenErr: c.openLoginURL(flow.VerificationURI)})
	}
	waitCtx, cancelWait := context.WithTimeout(ctx, connectLoginWaitTimeout)
	defer cancelWait()
	info, err := auth.PollCopilotDeviceFlowWithClient(waitCtx, c.httpClient(), flow)
	if err != nil {
		return fmt.Errorf("GitHub Copilot login: %w", err)
	}
	if err := auth.DefaultStore().Save(info); err != nil {
		return fmt.Errorf("storing the GitHub Copilot login: %w", err)
	}
	debug.Log("tui2-connect", "copilot login stored enterprise=%t", info.EnterpriseURL != "")
	return nil
}

// loginClaude runs the Claude OAuth login the way the desktop and the legacy
// panel did: the flow starts the local callback listener and hands back the
// authorize URL (opened in the browser), the browser's redirect delivers the
// code to the listener, and the exchange turns it into the tokens
// config.ResolveEndpoint refreshes later.
func (c *tuiConnect) loginClaude(ctx context.Context, show func(tui2.ConnectLoginPrompt)) error {
	flow, err := auth.StartClaudeOAuthFlow(ctx)
	if err != nil {
		return fmt.Errorf("starting the Claude login: %w", err)
	}
	defer flow.Close()
	debug.Log("tui2-connect", "claude oauth started port=%d", flow.Port)
	if show != nil {
		show(tui2.ConnectLoginPrompt{URL: flow.AutoURL, OpenErr: c.openLoginURL(flow.AutoURL)})
	}
	waitCtx, cancelWait := context.WithTimeout(ctx, connectLoginWaitTimeout)
	defer cancelWait()
	code, isAutomatic, err := auth.WaitForClaudeAuthCode(waitCtx, flow)
	if err != nil {
		return fmt.Errorf("Claude login: %w", err)
	}
	exchangeCtx, cancelExchange := context.WithTimeout(ctx, connectLoginStartTimeout)
	defer cancelExchange()
	tokens, err := auth.ExchangeClaudeCodeForTokensAt(exchangeCtx, c.claudeTokenEndpoint(), code, flow.CodeVerifier, !isAutomatic, flow.Port)
	if err != nil {
		return fmt.Errorf("Claude login: %w", err)
	}
	expiresIn := tokens.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 3600
	}
	info := &auth.Info{
		ProviderID:   auth.ProviderAnthropic,
		Type:         "oauth",
		AccessToken:  tokens.AccessToken,
		RefreshToken: tokens.RefreshToken,
		ExpiresAt:    time.Now().Add(time.Duration(expiresIn) * time.Second),
	}
	if err := auth.DefaultStore().Save(info); err != nil {
		return fmt.Errorf("storing the Claude login: %w", err)
	}
	debug.Log("tui2-connect", "claude login stored expires=%s", info.ExpiresAt.Format(time.RFC3339))
	return nil
}

// logout is the page's OnConnectLogout: it drops the vendor's stored login -
// the same record `ggcode login <vendor> --logout` removes for the other
// oauth vendors. The live provider is left alone, as the legacy panel and the
// picker's DevEco logout left it: a running session keeps its token until the
// next resolve, and the Claude refresh reads the store first, so a refresh
// cannot undo the logout.
func (c *tuiConnect) logout(vendor, endpoint string) error {
	_, providerID, ok := connectLoginProvider(vendor)
	if !ok {
		return fmt.Errorf("vendor %q takes no login", vendor)
	}
	if err := auth.DefaultStore().Delete(providerID); err != nil {
		return fmt.Errorf("dropping the %s login: %w", vendor, err)
	}
	debug.Log("tui2-connect", "logout vendor=%s endpoint=%s", vendor, endpoint)
	return nil
}
