package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/auth"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/mcp"
	"github.com/topcheer/ggcode/internal/plugin"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
)

// fakeOAuthMCPServer is the minimum an http MCP server needs to end up
// "OAuth required" and then log in through the device-code grant: a 401 with
// resource_metadata, the protected-resource and authorization-server documents
// (DCR + device authorization), a registration endpoint, a device-code
// endpoint (1 s interval) and a token endpoint that answers
// authorization_pending until the test approves, then issues a bearer token
// the /mcp endpoint accepts. Every error response carries a body marker the
// UI must never show.
type fakeOAuthMCPServer struct {
	srv  *httptest.Server
	t    *testing.T
	mu   sync.Mutex
	mode string // "", "expired", "denied"

	approved       bool
	bearer         string // the access token /mcp accepts
	polls          int    // token endpoint polls
	bearersSeen    []string
	registrations  int
	noRegister     bool
	refuseRegister bool
}

const fakeOAuthBodyMarker = "body-marker-SERVER-SECRET"

func newFakeOAuthMCPServer(t *testing.T) *fakeOAuthMCPServer {
	t.Helper()
	f := &fakeOAuthMCPServer{srv: nil, t: t, bearer: "tok-issued-" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "-"))}
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		ok := f.approved && r.Header.Get("Authorization") == "Bearer "+f.bearer
		f.bearersSeen = append(f.bearersSeen, r.Header.Get("Authorization"))
		f.mu.Unlock()
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+f.srv.URL+`/.well-known/oauth-protected-resource"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"fake-oauth","version":"1.0.0"}}}`))
		case "notifications/initialized":
			w.WriteHeader(http.StatusNoContent)
		case "tools/list":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"tools":[]}}`))
		default:
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":99,"result":{}}`))
		}
	})
	mux.HandleFunc("/.well-known/oauth-protected-resource", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"resource":              f.srv.URL + "/mcp",
			"authorization_servers": []string{f.srv.URL},
			"scopes_supported":      []string{"mcp"},
		})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		doc := map[string]any{
			"issuer":                        f.srv.URL,
			"authorization_endpoint":        f.srv.URL + "/authorize",
			"token_endpoint":                f.srv.URL + "/token",
			"device_authorization_endpoint": f.srv.URL + "/device/code",
			"registration_endpoint":         f.srv.URL + "/register",
		}
		if f.noRegister {
			delete(doc, "registration_endpoint")
		}
		writeJSON(w, http.StatusOK, doc)
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.registrations++
		refuse := f.refuseRegister
		f.mu.Unlock()
		if refuse {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_redirect_uri", "error_description": fakeOAuthBodyMarker})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"client_id": "fake-client", "client_secret": "dcr-" + fakeOAuthBodyMarker})
	})
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) { // the client_id health probe
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/device/code", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"device_code": "dev-code-" + fakeOAuthBodyMarker, "user_code": "UC-1",
			"verification_uri": f.srv.URL + "/device", "expires_in": 120, "interval": 1,
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.polls++
		switch {
		case f.mode == "expired":
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "expired_token", "error_description": fakeOAuthBodyMarker})
		case f.mode == "denied":
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "access_denied", "error_description": fakeOAuthBodyMarker})
		case !f.approved:
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "authorization_pending", "error_description": fakeOAuthBodyMarker})
		default:
			writeJSON(w, http.StatusOK, map[string]any{
				"access_token": f.bearer, "token_type": "Bearer", "expires_in": 3600,
				"refresh_token": "rt-" + fakeOAuthBodyMarker,
			})
		}
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeOAuthMCPServer) setMode(mode string) {
	f.mu.Lock()
	f.mode = mode
	f.mu.Unlock()
}

func (f *fakeOAuthMCPServer) approve() {
	f.mu.Lock()
	f.approved = true
	f.mu.Unlock()
}

func (f *fakeOAuthMCPServer) pollCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.polls
}

func (f *fakeOAuthMCPServer) lastBearer() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.bearersSeen) == 0 {
		return ""
	}
	return f.bearersSeen[len(f.bearersSeen)-1]
}

// newMCPOAuthTestEnv points HOME (hence the default auth store) at a temp
// dir, parks a manager on the fake server as OAuth-required and returns it.
func newMCPOAuthTestEnv(t *testing.T, f *fakeOAuthMCPServer, name string) (*plugin.MCPManager, *auth.Store) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	os.MkdirAll(filepath.Join(home, ".ggcode"), 0o700)
	store := auth.NewStore(filepath.Join(home, ".ggcode", "provider_auth.json"))
	mgr := plugin.NewMCPManager([]config.MCPServerConfig{{Name: name, Type: "http", URL: f.srv.URL + "/mcp"}}, tool.NewRegistry(), "")
	mgr.ConnectAll(context.Background())
	waitFor(t, 15*time.Second, func() bool { return mgr.PendingOAuthByName(name) != nil },
		"the fake server must park the client as OAuth-required")
	return mgr, store
}

func waitFor(t *testing.T, d time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal(msg)
}

func snapshotByName(mgr *plugin.MCPManager, name string) (plugin.MCPServerInfo, bool) {
	for _, info := range mgr.Snapshot() {
		if info.Name == name {
			return info, true
		}
	}
	return plugin.MCPServerInfo{}, false
}

// The device-code grant end to end: the prompt carries the code and URL, the
// approved poll stores a token, the manager reconnects and the next MCP
// request carries the new bearer - which is what the panel shows as
// "authenticated successfully".
func TestMCPOAuthLoginDeviceCodeGrantSavesTokenAndReconnects(t *testing.T) {
	f := newFakeOAuthMCPServer(t)
	mgr, store := newMCPOAuthTestEnv(t, f, "fake-oauth")
	if before, ok := snapshotByName(mgr, "fake-oauth"); !ok || !before.OAuthRequired || before.Status == plugin.MCPStatusConnected {
		t.Fatalf("precondition: OAuthRequired before the login, got %+v", before)
	}

	var got tui2.MCPOAuthPrompt
	prompted := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- openTUIMCPOAuthLogin(context.Background(), mgr, "fake-oauth", func(p tui2.MCPOAuthPrompt) {
			got = p
			prompted <- struct{}{}
		})
	}()
	// The user approves in the browser while the host keeps polling: the
	// token endpoint answers authorization_pending twice, then issues.
	<-prompted
	waitFor(t, 10*time.Second, func() bool { return f.pollCount() >= 2 }, "the poll must keep going while the server says authorization_pending")
	f.approve()
	var err error
	select {
	case err = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("login did not finish after the approval")
	}
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if got.UserCode != "UC-1" || got.VerifyURL != f.srv.URL+"/device" {
		t.Fatalf("prompt = %+v, want user code UC-1 and the verification URL", got)
	}
	if got.Note != "" {
		t.Fatalf("a healthy DCR must not leave a note, got %q", got.Note)
	}
	if got.ExpiresIn != 120*time.Second {
		t.Fatalf("ExpiresIn = %v, want the device code's 120 s", got.ExpiresIn)
	}
	info, err := store.Load(mcp.LegacyProviderID("fake-oauth"))
	if err != nil || info == nil || info.AccessToken != f.bearer {
		t.Fatalf("token not stored under the server key: present=%v err=%v", info != nil, err)
	}
	waitFor(t, 15*time.Second, func() bool {
		s, _ := snapshotByName(mgr, "fake-oauth")
		return s.Status == plugin.MCPStatusConnected && !s.OAuthRequired
	}, "the server must connect with the new token after the login")
	if b := f.lastBearer(); b != "Bearer "+f.bearer {
		t.Fatalf("the reconnected client did not send the new bearer: %q", b)
	}
	if f.pollCount() < 3 {
		t.Fatalf("expected two pending polls before the approval and one after, got %d polls", f.pollCount())
	}
	if health := openTUIMCPOAuthHealth(store, "fake-oauth"); !health.Authorized || health.Expired || !health.HasRefresh {
		t.Fatalf("health after the login = %+v", health)
	}
}

// An expired device code and a denied authorization map to their texts; the
// server's response body never reaches the UI and no token is stored.
func TestMCPOAuthLoginMapsTerminalFailures(t *testing.T) {
	cases := []struct {
		mode, want string
	}{
		{"expired", "Device code expired, please try again"},
		{"denied", "Authorization was denied"},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			f := newFakeOAuthMCPServer(t)
			f.setMode(tc.mode)
			mgr, store := newMCPOAuthTestEnv(t, f, "fake-oauth")
			err := openTUIMCPOAuthLogin(context.Background(), mgr, "fake-oauth", func(tui2.MCPOAuthPrompt) {})
			if err == nil || err.Error() != tc.want {
				t.Fatalf("login error = %v, want %q", err, tc.want)
			}
			if strings.Contains(err.Error(), fakeOAuthBodyMarker) || strings.Contains(err.Error(), "access_denied") {
				t.Fatalf("the server's body leaked into the UI text: %v", err)
			}
			if info, _ := store.Load(mcp.LegacyProviderID("fake-oauth")); info != nil {
				t.Fatal("a failed login must not store a token")
			}
			if f.pollCount() != 1 {
				t.Fatalf("a terminal answer must end the poll after one request, got %d", f.pollCount())
			}
		})
	}
}

// Closing the panel cancels the login: the poll returns the context error
// promptly instead of waiting for the device code to expire.
func TestMCPOAuthLoginCancelStopsThePoll(t *testing.T) {
	f := newFakeOAuthMCPServer(t)
	mgr, _ := newMCPOAuthTestEnv(t, f, "fake-oauth")
	ctx, cancel := context.WithCancel(context.Background())
	started := time.Now()
	prompted := make(chan struct{}, 1)
	err := openTUIMCPOAuthLogin(ctx, mgr, "fake-oauth", func(tui2.MCPOAuthPrompt) {
		prompted <- struct{}{}
		go func() {
			<-prompted
			cancel()
		}()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("login error = %v, want context.Canceled", err)
	}
	if took := time.Since(started); took > 5*time.Second {
		t.Fatalf("cancel took %v", took)
	}
	if _, ok := snapshotByName(mgr, "fake-oauth"); !ok {
		t.Fatal("the server must still be listed")
	}
}

// A refused dynamic client registration is surfaced as a note, not swallowed;
// with no client_id the login then fails with the actionable text.
func TestMCPOAuthLoginSurfacesRegistrationFailure(t *testing.T) {
	f := newFakeOAuthMCPServer(t)
	f.refuseRegister = true
	mgr, _ := newMCPOAuthTestEnv(t, f, "fake-oauth")
	var got []tui2.MCPOAuthPrompt
	err := openTUIMCPOAuthLogin(context.Background(), mgr, "fake-oauth", func(p tui2.MCPOAuthPrompt) { got = append(got, p) })
	if err == nil || !strings.Contains(err.Error(), "set oauth_client_id in your MCP server config") {
		t.Fatalf("login error = %v, want the no-client_id guidance", err)
	}
	if strings.Contains(err.Error(), fakeOAuthBodyMarker) {
		t.Fatalf("registration body leaked: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("no prompt may be shown without a client, got %+v", got)
	}
	// The registration failure itself is what the panel would show as the
	// note on a server that still has a usable client: pin the mapping.
	if note := mcpOAuthUserError(errors.New("client registration failed: 400 " + fakeOAuthBodyMarker)); note != "Dynamic client registration was refused by the authorization server" {
		t.Fatalf("mapping = %q", note)
	}
}

// With a configured oauth_client_id the login survives a refused dynamic
// client registration and shows the refusal as the prompt's note.
func TestMCPOAuthLoginKeepsDCRFailureAsNoteWithStaticClient(t *testing.T) {
	f := newFakeOAuthMCPServer(t)
	f.refuseRegister = true
	home := t.TempDir()
	t.Setenv("HOME", home)
	mgr := plugin.NewMCPManager([]config.MCPServerConfig{{Name: "fake-oauth", Type: "http", URL: f.srv.URL + "/mcp", OAuthClientID: "static-client"}}, tool.NewRegistry(), "")
	mgr.ConnectAll(context.Background())
	waitFor(t, 15*time.Second, func() bool { return mgr.PendingOAuthByName("fake-oauth") != nil }, "the fake server must park the client as OAuth-required")

	var got tui2.MCPOAuthPrompt
	prompted := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- openTUIMCPOAuthLogin(context.Background(), mgr, "fake-oauth", func(p tui2.MCPOAuthPrompt) {
			got = p
			prompted <- struct{}{}
		})
	}()
	<-prompted
	f.approve()
	var err error
	select {
	case err = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("login did not finish after the approval")
	}
	if err != nil {
		t.Fatalf("login with a static client_id: %v", err)
	}
	if got.UserCode != "UC-1" {
		t.Fatalf("prompt = %+v, want the device code", got)
	}
	if got.Note != "Dynamic client registration was refused by the authorization server" {
		t.Fatalf("note = %q, want the registration refusal", got.Note)
	}
	if strings.Contains(got.Note, fakeOAuthBodyMarker) {
		t.Fatal("the registration body leaked into the note")
	}
}

// Reset forgets the server's own credential synchronously and the server is
// parked as OAuth-required again; the shared canonical key is untouched.
func TestMCPOAuthResetDeletesTokenAndReparks(t *testing.T) {
	f := newFakeOAuthMCPServer(t)
	mgr, store := newMCPOAuthTestEnv(t, f, "fake-oauth")
	if err := openTUIMCPOAuthLogin(context.Background(), mgr, "fake-oauth", func(tui2.MCPOAuthPrompt) { f.approve() }); err != nil {
		t.Fatalf("login: %v", err)
	}
	// Reset from the settled state (connected): a reset issued while the
	// post-login reconnect is still in flight races two connectOne runs.
	waitFor(t, 15*time.Second, func() bool {
		s, _ := snapshotByName(mgr, "fake-oauth")
		return s.Status == plugin.MCPStatusConnected && !s.OAuthRequired
	}, "the server must connect before the reset")
	shared := &auth.Info{ProviderID: "mcp-shared:issuer|resource", Type: "oauth", AccessToken: "shared-" + fakeOAuthBodyMarker, ExpiresAt: time.Now().Add(time.Hour)}
	if err := store.Save(shared); err != nil {
		t.Fatalf("seed shared key: %v", err)
	}
	if err := openTUIMCPOAuthReset(mgr, nil, store, "fake-oauth"); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if info, _ := store.Load(mcp.LegacyProviderID("fake-oauth")); info != nil {
		t.Fatal("reset left the server's credential")
	}
	if info, _ := store.Load(shared.ProviderID); info == nil {
		t.Fatal("reset must leave the shared canonical key alone")
	}
	waitFor(t, 15*time.Second, func() bool {
		s, _ := snapshotByName(mgr, "fake-oauth")
		return s.OAuthRequired && s.Status != plugin.MCPStatusConnected
	}, "the server must be OAuth-required again after a reset")
}

// Uninstall removes the entry from the config and the manager and deletes
// the server's own credential.
func TestMCPOAuthDeleteRemovesEntryAndToken(t *testing.T) {
	f := newFakeOAuthMCPServer(t)
	mgr, store := newMCPOAuthTestEnv(t, f, "fake-oauth")
	if err := store.Save(&auth.Info{ProviderID: mcp.LegacyProviderID("fake-oauth"), Type: "oauth", AccessToken: "stale-" + fakeOAuthBodyMarker, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatalf("seed token: %v", err)
	}
	cfg := &config.Config{MCPServers: []config.MCPServerConfig{{Name: "fake-oauth", Type: "http", URL: f.srv.URL + "/mcp"}}}
	if err := openTUIMCPDelete(context.Background(), mgr, cfg, store, "fake-oauth"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if len(cfg.MCPServers) != 0 {
		t.Fatalf("entry still configured: %+v", cfg.MCPServers)
	}
	waitFor(t, 10*time.Second, func() bool { _, ok := snapshotByName(mgr, "fake-oauth"); return !ok },
		"the manager must uninstall the removed entry")
	if info, _ := store.Load(mcp.LegacyProviderID("fake-oauth")); info != nil {
		t.Fatal("uninstall left the server's credential")
	}
	if err := openTUIMCPDelete(context.Background(), mgr, cfg, store, "fake-oauth"); err == nil {
		t.Fatal("deleting an unknown server must fail")
	}
}

// Health reports presence/expiry of the stored token - and the type has no
// field a token could ride in.
func TestMCPOAuthHealthFromStore(t *testing.T) {
	f := newFakeOAuthMCPServer(t)
	_, store := newMCPOAuthTestEnv(t, f, "fake-oauth")
	if h := openTUIMCPOAuthHealth(nil, "fake-oauth"); h.Authorized {
		t.Fatalf("no store, no health: %+v", h)
	}
	if h := openTUIMCPOAuthHealth(store, "fake-oauth"); h.Authorized {
		t.Fatalf("no token, no health: %+v", h)
	}
	exp := time.Now().Add(2 * time.Hour)
	if err := store.Save(&auth.Info{ProviderID: mcp.LegacyProviderID("fake-oauth"), Type: "oauth", AccessToken: "a", RefreshToken: "r", ExpiresAt: exp}); err != nil {
		t.Fatalf("save: %v", err)
	}
	h := openTUIMCPOAuthHealth(store, "fake-oauth")
	if !h.Authorized || h.Expired || !h.HasRefresh || !h.ExpiresAt.Equal(exp) {
		t.Fatalf("health = %+v", h)
	}
	if err := store.Save(&auth.Info{ProviderID: mcp.LegacyProviderID("fake-oauth"), Type: "oauth", AccessToken: "a", ExpiresAt: time.Now().Add(-time.Minute)}); err != nil {
		t.Fatalf("save expired: %v", err)
	}
	if h := openTUIMCPOAuthHealth(store, "fake-oauth"); !h.Authorized || !h.Expired || h.HasRefresh {
		t.Fatalf("expired health = %+v", h)
	}
}

// Every handler failure maps to text without the response body; unknown
// errors are redacted and truncated.
func TestMCPOAuthUserErrorMapping(t *testing.T) {
	cases := []struct {
		in           error
		want, absent string
	}{
		{errors.New("device token error: expired_token " + fakeOAuthBodyMarker), "Device code expired, please try again", fakeOAuthBodyMarker},
		{errors.New("device token error: access_denied " + fakeOAuthBodyMarker), "Authorization was denied", fakeOAuthBodyMarker},
		{errors.New("no OAuth client_id: server does not support dynamic client registration and no client_id was configured; set oauth_client_id in your MCP server config"), "This server does not support dynamic client registration and no client_id is configured; set oauth_client_id in your MCP server config", ""},
		{errors.New("no device code endpoint for issuer https://as.example " + fakeOAuthBodyMarker), "This server does not advertise a device authorization endpoint", fakeOAuthBodyMarker},
		{errors.New("no registration endpoint"), "This server does not support dynamic client registration", ""},
		{errors.New("no authorization servers found"), "No OAuth authorization server was found for this MCP server", ""},
		{errors.New("client registration failed: 400 " + fakeOAuthBodyMarker), "Dynamic client registration was refused by the authorization server", fakeOAuthBodyMarker},
		{errors.New("oauth state not initialized (discovery incomplete)"), "OAuth discovery is incomplete; reconnect and try again", ""},
		{errors.New("starting callback server: boom"), "Could not start the local OAuth callback listener", "boom"},
		{errors.New("token exchange failed: 400 " + fakeOAuthBodyMarker), "The authorization server rejected the request", fakeOAuthBodyMarker},
		{errors.New("device flow failed: 500 " + fakeOAuthBodyMarker), "The authorization server rejected the request", fakeOAuthBodyMarker},
		{errors.New("Post \"https://as.example/token\": context deadline exceeded"), "Timed out waiting for authorization", ""},
		{errors.New("something else sk-abcdefghijklmnopqrstuvwxyz0123456789 " + strings.Repeat("x", 300)), "", "sk-abcdefghij"},
	}
	for _, tc := range cases {
		got := mcpOAuthUserError(tc.in)
		if tc.want != "" && got != tc.want {
			t.Fatalf("%q -> %q, want %q", tc.in, got, tc.want)
		}
		if tc.absent != "" && strings.Contains(got, tc.absent) {
			t.Fatalf("%q -> %q keeps %q", tc.in, got, tc.absent)
		}
	}
	if got := mcpOAuthUserError(nil); got != "" {
		t.Fatalf("nil -> %q", got)
	}
	if len(mcpOAuthUserError(errors.New(strings.Repeat("y", 500)))) > 204 {
		t.Fatal("long unknown errors must be truncated")
	}
	// A cancelled login keeps the context error (the panel treats it as silent).
	if err := mcpOAuthError(nil, context.Canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel -> %v", err)
	}
	if err := mcpOAuthError(nil, errors.New("device token error: access_denied")); err.Error() != "Authorization was denied" {
		t.Fatalf("mapping wrapper -> %v", err)
	}
}
