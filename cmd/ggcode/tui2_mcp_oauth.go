package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/auth"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/mcp"
	"github.com/topcheer/ggcode/internal/plugin"
	"github.com/topcheer/ggcode/internal/security"
	"github.com/topcheer/ggcode/internal/tui2"
)

// Host side of MCP OAuth in the tui2 /mcp panel. internal/mcp has no "run the
// whole login" API - every host orchestrates the handler (desktop/wailskit
// chat.go StartMCPOAuth/CompleteMCPOAuth, daemon.go): dynamic client
// registration, the device-code grant (or the browser auth-code flow), saving
// the token, releasing the loopback listener and reconnecting. The panel runs
// openTUIMCPOAuthLogin on its own goroutine with a context it cancels on
// close; nothing here touches the UI thread. Tokens never leave the auth
// store: the panel gets the verification URL, the user code, a health view and
// mapped error text only.

// mcpOAuthFlowTimeout caps a login the panel did not cancel (the device code
// itself expires earlier; the auth-code callback flow has no server-side cap).
const mcpOAuthFlowTimeout = 15 * time.Minute

// openTUIMCPOAuthLogin runs one login for a server the manager parked as
// OAuth-required. prompt is called once the user has something to do (enter
// the code / open the URL); it is invoked on the caller's goroutine.
func openTUIMCPOAuthLogin(ctx context.Context, mgr *plugin.MCPManager, server string, prompt func(tui2.MCPOAuthPrompt)) error {
	if mgr == nil {
		return fmt.Errorf("MCP runtime unavailable")
	}
	oauthErr := mgr.PendingOAuthByName(server)
	if oauthErr == nil || oauthErr.Handler == nil {
		return errors.New("This server is not waiting for a login")
	}
	handler := oauthErr.Handler
	// RegisterClient starts the loopback callback listener even when the
	// device-code grant ends up running; release it on every exit path.
	defer handler.ShutdownCallbackServer()

	ctx, cancel := context.WithTimeout(ctx, mcpOAuthFlowTimeout)
	defer cancel()

	// Registration is best effort: a configured oauth_client_id carries the
	// flow when the server has no registration endpoint. The failure is
	// shown as a note instead of being swallowed like the other hosts do.
	note := ""
	if handler.SupportsDCR() {
		if err := handler.RegisterClient(ctx); err != nil {
			note = mcpOAuthUserError(err)
		}
	}

	var loginErr error
	if handler.SupportsDeviceFlow() {
		if dev, err := handler.StartDeviceFlow(ctx, handler.GetScopes()); err == nil {
			loginErr = mcpOAuthDeviceLogin(ctx, handler, dev, note, prompt)
		} else if note == "" {
			note = mcpOAuthUserError(err)
		}
	}
	if loginErr == nil && !handler.HasPendingDeviceFlow() {
		loginErr = mcpOAuthAuthCodeLogin(ctx, handler, note, prompt)
	}
	if loginErr != nil {
		return loginErr
	}
	return openTUIMCPOAuthReconnect(mgr, server)
}

// mcpOAuthDeviceLogin shows the user code, polls until the server issues a
// token (or the device code expires / the panel cancels) and saves it.
func mcpOAuthDeviceLogin(ctx context.Context, handler *mcp.OAuthHandler, dev *mcp.DeviceFlowResponse, note string, prompt func(tui2.MCPOAuthPrompt)) error {
	prompt(tui2.MCPOAuthPrompt{VerifyURL: dev.VerificationURI, UserCode: dev.UserCode, Note: note, ExpiresIn: time.Duration(dev.ExpiresIn) * time.Second})
	pollCtx := ctx
	if dev.ExpiresIn > 0 {
		var cancel context.CancelFunc
		pollCtx, cancel = context.WithTimeout(ctx, time.Duration(dev.ExpiresIn)*time.Second)
		defer cancel()
	}
	tok, err := handler.PollDeviceToken(pollCtx)
	if err != nil {
		// pollCtx carries the expires_in bound: its deadline is the device
		// code running out; a DeadlineExceeded that is not pollCtx's is the
		// handler's http.Client timing out while the code may still be valid.
		return mcpOAuthError(pollCtx, err)
	}
	if err := handler.SaveToken(tok); err != nil {
		return mcpOAuthError(ctx, err)
	}
	return nil
}

// mcpOAuthAuthCodeLogin is the browser flow for servers without a device
// authorization endpoint: PKCE URL, loopback callback, code exchange.
func mcpOAuthAuthCodeLogin(ctx context.Context, handler *mcp.OAuthHandler, note string, prompt func(tui2.MCPOAuthPrompt)) error {
	authorizeURL, err := handler.StartAuthFlow(ctx)
	if err != nil {
		return mcpOAuthError(ctx, err)
	}
	prompt(tui2.MCPOAuthPrompt{VerifyURL: authorizeURL, Note: note, ExpiresIn: mcpOAuthFlowTimeout})
	code, err := handler.WaitForCallback(ctx)
	if err != nil {
		return mcpOAuthError(ctx, err)
	}
	tok, err := handler.ExchangeCode(ctx, code)
	if err != nil {
		return mcpOAuthError(ctx, err)
	}
	if err := handler.SaveToken(tok); err != nil {
		return mcpOAuthError(ctx, err)
	}
	return nil
}

func openTUIMCPOAuthReconnect(mgr *plugin.MCPManager, server string) error {
	mgr.ClearPendingOAuth(server)
	if !mgr.Retry(server) {
		return errors.New("MCP server not found for reconnect")
	}
	return nil
}

// openTUIMCPOAuthReset forgets the server's own credential (mcp:<name>; the
// shared issuer|resource key is left alone, see docs/guide/mcp.md "Reset
// Auth") and reconnects, which re-parks the server as OAuth-required.
func openTUIMCPOAuthReset(mgr *plugin.MCPManager, cfg *config.Config, store *auth.Store, server string) error {
	if store == nil {
		return fmt.Errorf("credential store unavailable")
	}
	// Synchronous delete: ForceReauth alone defers it to the next connect.
	if err := mcp.NewOAuthHandler(server, mcpServerURL(cfg, server), store).DeleteServerToken(); err != nil {
		return fmt.Errorf("deleting the stored credential: %w", err)
	}
	if mgr != nil {
		mgr.ForceReauth(server)
	}
	return nil
}

// openTUIMCPDelete removes a server entry with its own credential. The panel
// confirmed already.
func openTUIMCPDelete(ctx context.Context, mgr *plugin.MCPManager, cfg *config.Config, store *auth.Store, server string) error {
	if cfg == nil {
		return fmt.Errorf("config unavailable")
	}
	if !cfg.RemoveMCPServer(server) {
		return fmt.Errorf("MCP server %q not found", server)
	}
	if err := cfg.SaveMCPServers(); err != nil {
		return err
	}
	if mgr != nil {
		mgr.Reload(ctx, cfg.MCPServers) // uninstalls the removed entry
	}
	if store != nil {
		// Legacy parity: the per-server token goes with the entry.
		if err := mcp.NewOAuthHandler(server, "", store).DeleteServerToken(); err != nil {
			debug.Log("tui2", "mcp delete %q: token delete failed: %v", server, err)
		}
	}
	return nil
}

// openTUIMCPOAuthHealth is the panel's view of a server's stored token:
// whether one exists, whether it is expired, when it expires - never the token.
func openTUIMCPOAuthHealth(store *auth.Store, server string) tui2.MCPOAuthHealth {
	if store == nil {
		return tui2.MCPOAuthHealth{}
	}
	info, err := store.Load(mcp.LegacyProviderID(server))
	if err != nil || info == nil {
		return tui2.MCPOAuthHealth{}
	}
	return tui2.MCPOAuthHealth{
		Authorized: true,
		Expired:    info.IsExpired(),
		ExpiresAt:  info.ExpiresAt,
		HasRefresh: info.RefreshToken != "",
	}
}

func mcpServerURL(cfg *config.Config, server string) string {
	if cfg == nil {
		return ""
	}
	for _, c := range cfg.MCPServers {
		if c.Name == server {
			return c.URL
		}
	}
	return ""
}

// mcpOAuthError keeps a cancelled login silent (the panel closed) and maps
// every other failure to text that carries neither a server body nor a token.
// A deadline is never shown raw: the device code's expires_in bound on the
// poll (or the flow cap) running out is "expired" to the user, not Go's
// "context deadline exceeded" wrapped around the token endpoint URL (#6224
// review). The text keeps the "expired" marker so the panel lands in its
// expired state and offers the `l` retry.
func mcpOAuthError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctx != nil && ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		err = ctx.Err()
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		// The flow's own deadline (the expires_in bound or the 15-min cap)
		// means the device code is gone. A *url.Error also wraps
		// DeadlineExceeded when the handler's http.Client timed out while the
		// ctx still has time: a slow authorization server, not an expired code
		// (#6228 review).
		if ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return errors.New("Device code expired, please try again")
		}
		return errors.New("Login timed out; check the connection and try again")
	}
	return errors.New(mcpOAuthUserError(err))
}

// mcpOAuthUserError maps handler failures to user text by their stable
// markers. Handler errors embed response bodies and URLs
// ("client registration failed: 400 {..."); those stay out of the UI. An
// error that matches no marker becomes one fixed generic line: the redacted
// raw text still carried the endpoint URL and Go's dial error (#6224 review).
func mcpOAuthUserError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "device code expired"), strings.Contains(msg, "expired_token"):
		return "Device code expired, please try again"
	case strings.Contains(msg, "access_denied"):
		return "Authorization was denied"
	case strings.Contains(msg, "no client_id"):
		return "This server does not support dynamic client registration and no client_id is configured; set oauth_client_id in your MCP server config"
	case strings.Contains(msg, "no device code endpoint"):
		return "This server does not advertise a device authorization endpoint"
	case strings.Contains(msg, "no registration endpoint"):
		return "This server does not support dynamic client registration"
	case strings.Contains(msg, "no authorization servers found"):
		return "No OAuth authorization server was found for this MCP server"
	case strings.Contains(msg, "client registration failed"):
		return "Dynamic client registration was refused by the authorization server"
	case strings.Contains(msg, "oauth state not initialized"):
		return "OAuth discovery is incomplete; reconnect and try again"
	case strings.Contains(msg, "no callback channel"), strings.Contains(msg, "starting callback"):
		return "Could not start the local OAuth callback listener"
	case strings.Contains(msg, "token exchange failed"), strings.Contains(msg, "device flow failed"),
		strings.Contains(msg, "device token poll failed"), strings.Contains(msg, "device token error"),
		strings.Contains(msg, "token exchange error"), strings.Contains(msg, "device flow request failed"):
		return "The authorization server rejected the request"
	case strings.Contains(msg, "context deadline exceeded"):
		return "Timed out waiting for authorization"
	}
	// No marker matched: the raw text is Go's *url.Error (the token /
	// registration endpoint URL plus the dial error) or the callback's
	// "OAuth error: <error> <error_description>" - neither belongs in a
	// status line, a toast or the prompt note (#6224 review). The redacted
	// detail goes to the debug log for diagnosis; the panel gets the generic
	// text, translated by the shell's exact-key zh table.
	debug.Log("tui2-mcp-oauth", "unmapped login error: %s", security.RedactForDisplay(msg))
	return "Login failed; see the debug log for details"
}
