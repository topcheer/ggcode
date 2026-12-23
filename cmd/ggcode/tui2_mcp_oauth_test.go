package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/auth"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/mcp"
	"github.com/topcheer/ggcode/internal/plugin"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/go-opentui/opentui"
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

	// Endpoint and device-response overrides, set before the manager connects:
	// noDevice drops device_authorization_endpoint so the login takes the
	// browser fallback; registrationURL / tokenURL replace the advertised
	// endpoints (a closed port for the unreachable-issuer cases); expiresIn /
	// interval shape the device-code response (0 keeps the 120 s / 1 s).
	noDevice        bool
	registrationURL string
	tokenURL        string
	expiresIn       int
	interval        int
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
		if f.noDevice {
			delete(doc, "device_authorization_endpoint")
		}
		if f.registrationURL != "" {
			doc["registration_endpoint"] = f.registrationURL
		}
		if f.tokenURL != "" {
			doc["token_endpoint"] = f.tokenURL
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
		f.mu.Lock()
		expiresIn, interval := f.expiresIn, f.interval
		f.mu.Unlock()
		if expiresIn <= 0 {
			expiresIn = 120
		}
		if interval <= 0 {
			interval = 1
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"device_code": "dev-code-" + fakeOAuthBodyMarker, "user_code": "UC-1",
			"verification_uri": f.srv.URL + "/device", "expires_in": expiresIn, "interval": interval,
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
	// The real login saved the token under the per-server key AND under the
	// shared canonical key the production SaveToken derives from the handler's
	// discovery state: "mcp-shared:<issuer>|<resource>" with the issuer from the
	// authorization-server document and the resource from the protected-resource
	// document (here http://127.0.0.1:PORT and http://127.0.0.1:PORT/mcp). Pinning
	// the reset against the key that really exists (not a made-up id) is what
	// makes "reset deletes the canonical key too" go RED (#6224 review).
	sharedKey := "mcp-shared:" + f.srv.URL + "|" + f.srv.URL + "/mcp"
	shared, err := store.Load(sharedKey)
	if err != nil || shared == nil || shared.AccessToken != f.bearer {
		t.Fatalf("the login must seed the real canonical key %q: present=%v err=%v", sharedKey, shared != nil, err)
	}
	if err := openTUIMCPOAuthReset(mgr, nil, store, "fake-oauth"); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if info, _ := store.Load(mcp.LegacyProviderID("fake-oauth")); info != nil {
		t.Fatal("reset left the server's credential")
	}
	if info, _ := store.Load(sharedKey); info == nil || info.AccessToken != f.bearer {
		t.Fatalf("reset must leave the shared canonical key alone: present=%v", info != nil)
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

// Every handler failure maps to text without the response body; an unknown
// error maps to one fixed generic line (A1, #6224 review).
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
		// A1: the raw *url.Error (what RegisterClient / ExchangeCode return from
		// httpClient.Do) carries the endpoint host and the dial error; the
		// callback's "OAuth error: ..." carries the server's description.
		{&url.Error{Op: "Post", URL: "https://token-host-marker.invalid/token", Err: errors.New("dial tcp 127.0.0.1:1: connect: connection refused")}, "Login failed; see the debug log for details", "token-host-marker.invalid"},
		{errors.New("OAuth error: server_error " + fakeOAuthBodyMarker), "Login failed; see the debug log for details", fakeOAuthBodyMarker},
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
	// A1: nothing of an unmapped error survives into the text - not the marker
	// host, not the scheme, not Go's dial error - and every unmapped error
	// reads the same, so the generic line cannot be fingerprinted either.
	dialErr := &url.Error{Op: "Post", URL: "https://token-host-marker.invalid/token", Err: errors.New("dial tcp 127.0.0.1:1: connect: connection refused")}
	generic := mcpOAuthUserError(dialErr)
	for _, leak := range []string{"token-host-marker.invalid", "://", "dial tcp", "127.0.0.1"} {
		if strings.Contains(generic, leak) {
			t.Fatalf("unmapped %v -> %q leaks %q", dialErr, generic, leak)
		}
	}
	if other := mcpOAuthUserError(errors.New("OAuth error: server_error " + fakeOAuthBodyMarker)); other != generic {
		t.Fatalf("two unmapped errors map differently: %q vs %q", generic, other)
	}
	if other := mcpOAuthUserError(errors.New(strings.Repeat("y", 500))); other != generic {
		t.Fatalf("a long unmapped error maps differently: %q vs %q", generic, other)
	}
	// A cancelled login keeps the context error (the panel treats it as silent).
	if err := mcpOAuthError(nil, context.Canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel -> %v", err)
	}
	if err := mcpOAuthError(nil, errors.New("device token error: access_denied")); err.Error() != "Authorization was denied" {
		t.Fatalf("mapping wrapper -> %v", err)
	}
}

// A2 (#6224 review): a deadline is the device code's expires_in bound on the
// poll or the flow cap running out, and reads as the expired text - never as
// Go's "context deadline exceeded" wrapped around the token endpoint URL. A
// cancel is the panel closing and stays the raw context error: the panel
// treats it as silent, and it must never read as expired either.
func TestMCPOAuthErrorMapsDeadlineExceededToExpiredText(t *testing.T) {
	const expired = "Device code expired, please try again"
	const timedOut = "Login timed out; check the connection and try again"
	wrapped := fmt.Errorf("device token poll failed: %w", &url.Error{Op: "Post", URL: "https://token-host-marker.invalid/token", Err: context.DeadlineExceeded})
	// A client timeout while the ctx still has time: the code may still be
	// valid, so this reads as a timeout, never as expired (#6228 review).
	for _, in := range []error{wrapped, context.DeadlineExceeded} {
		err := mcpOAuthError(context.Background(), in)
		if err == nil || err.Error() != timedOut {
			t.Fatalf("client timeout %v -> %v, want %q", in, err, timedOut)
		}
		if errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "token-host-marker") || strings.Contains(err.Error(), "://") {
			t.Fatalf("client timeout %v -> %v still carries the raw error", in, err)
		}
		if strings.Contains(strings.ToLower(err.Error()), "expired") {
			t.Fatalf("client timeout %v -> %q reads as expired", in, err)
		}
	}
	// The flow's own deadline: the expires_in bound / the 15-min cap firing -
	// the ctx handed in is the one that expired, whether the error wraps it,
	// wraps a bare DeadlineExceeded or is the poll's own wrapped failure.
	capped, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	time.Sleep(5 * time.Millisecond)
	for _, in := range []error{
		fmt.Errorf("device token poll failed: %w", &url.Error{Op: "Post", URL: "https://token-host-marker.invalid/token", Err: capped.Err()}),
		&url.Error{Op: "Post", URL: "https://token-host-marker.invalid/token", Err: context.DeadlineExceeded},
		wrapped,
	} {
		if err := mcpOAuthError(capped, in); err == nil || err.Error() != expired {
			t.Fatalf("flow cap %v -> %v, want %q", in, err, expired)
		}
	}
	// Canceled: bare, wrapped in *url.Error (the HTTP request cut short), and
	// through a cancelled ctx - always the raw context error, never expired.
	cancelled, cancelCtx := context.WithCancel(context.Background())
	cancelCtx()
	for _, in := range []error{
		context.Canceled,
		&url.Error{Op: "Post", URL: "https://token-host-marker.invalid/token", Err: context.Canceled},
		fmt.Errorf("device token poll failed: %w", &url.Error{Op: "Post", URL: "https://token-host-marker.invalid/token", Err: context.Canceled}),
	} {
		err := mcpOAuthError(cancelled, in)
		if err == nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel %v -> %v, want the raw context.Canceled", in, err)
		}
		if strings.Contains(strings.ToLower(err.Error()), "expired") {
			t.Fatalf("cancel %v -> %q reads as expired", in, err)
		}
	}
	if err := mcpOAuthError(nil, context.Canceled); !errors.Is(err, context.Canceled) || err.Error() != "context canceled" {
		t.Fatalf("bare cancel -> %v", err)
	}
}

// closedPortURL returns an http://127.0.0.1:<port><path> URL nobody listens
// on: the port was bound a moment ago and released, so a dial fails at once
// with "connection refused" instead of a DNS lookup or a connect timeout.
func closedPortURL(t *testing.T, path string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve a port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return fmt.Sprintf("http://127.0.0.1:%d%s", port, path)
}

// callbackParams reads the loopback redirect (scheme://host:port/callback) and
// the state out of the browser flow's authorize URL, the way the provider
// would redirect back.
func callbackParams(t *testing.T, authorizeURL string) (redirect, state string) {
	t.Helper()
	u, err := url.Parse(authorizeURL)
	if err != nil {
		t.Fatalf("authorize url %q: %v", authorizeURL, err)
	}
	q := u.Query()
	redirect, state = q.Get("redirect_uri"), q.Get("state")
	if redirect == "" || state == "" {
		t.Fatalf("authorize url %q carries no redirect_uri / state", authorizeURL)
	}
	return redirect, state
}

// assertNoEndpointLeak fails when a text destined for the panel carries an
// endpoint URL, its host, or Go's dial error (A1, #6224 review).
func assertNoEndpointLeak(t *testing.T, what, text string, hosts ...string) {
	t.Helper()
	leaks := append([]string{"://", "dial tcp"}, hosts...)
	for _, leak := range leaks {
		if strings.Contains(text, leak) {
			t.Fatalf("%s leaks %q: %q", what, leak, text)
		}
	}
}

// A1 (#6224 review): an issuer endpoint that cannot be reached makes the
// handler return a *url.Error with no marker. It used to reach the panel as
// the redacted raw error - the registration URL and "dial tcp" as the prompt
// note, the token URL as the login failure - and the callback's "OAuth error:
// <error> <description>" carried the server's description the same way. All
// three now end in the generic text.
func TestMCPOAuthLoginUnreachableIssuerNeverShowsURL(t *testing.T) {
	const generic = "Login failed; see the debug log for details"
	t.Run("registration endpoint unreachable is a generic note", func(t *testing.T) {
		f := newFakeOAuthMCPServer(t)
		f.registrationURL = closedPortURL(t, "/register")
		// A configured client_id carries the device flow past the failed
		// registration, so the failure is shown as the prompt's note.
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
				select {
				case prompted <- struct{}{}:
				default:
				}
			})
		}()
		select {
		case <-prompted:
		case <-time.After(15 * time.Second):
			t.Fatal("the device flow never prompted")
		}
		if got.Note != generic {
			t.Fatalf("note = %q, want the generic text", got.Note)
		}
		assertNoEndpointLeak(t, "note", got.Note, f.registrationURL)
		f.approve()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("login with a static client after the registration note: %v", err)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("login did not finish after the approval")
		}
	})
	for _, tc := range []struct {
		name, query, path string
	}{
		{"token endpoint unreachable fails generically", "code=the-code&state=", "/token"},
		{"callback error page fails generically", "error=server_error&error_description=" + url.QueryEscape(fakeOAuthBodyMarker) + "&state=", "/token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeOAuthMCPServer(t)
			f.noDevice = true // the browser flow: the test answers the loopback callback
			f.tokenURL = closedPortURL(t, tc.path)
			mgr, store := newMCPOAuthTestEnv(t, f, "fake-oauth")
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			prompted := make(chan tui2.MCPOAuthPrompt, 1)
			done := make(chan error, 1)
			go func() {
				done <- openTUIMCPOAuthLogin(ctx, mgr, "fake-oauth", func(p tui2.MCPOAuthPrompt) {
					select {
					case prompted <- p:
					default:
					}
				})
			}()
			var p tui2.MCPOAuthPrompt
			select {
			case p = <-prompted:
			case <-time.After(15 * time.Second):
				t.Fatal("the browser flow never prompted")
			}
			redirect, state := callbackParams(t, p.VerifyURL)
			resp, err := http.Get(redirect + "?" + tc.query + url.QueryEscape(state))
			if err != nil {
				t.Fatalf("callback: %v", err)
			}
			resp.Body.Close()
			var loginErr error
			select {
			case loginErr = <-done:
			case <-time.After(15 * time.Second):
				t.Fatal("the login did not return after the callback")
			}
			if loginErr == nil || loginErr.Error() != generic {
				t.Fatalf("login error = %v, want %q", loginErr, generic)
			}
			assertNoEndpointLeak(t, "login error", loginErr.Error(), f.tokenURL, f.srv.URL, fakeOAuthBodyMarker)
			if info, _ := store.Load(mcp.LegacyProviderID("fake-oauth")); info != nil {
				t.Fatal("a failed login must not store a token")
			}
		})
	}
}

// A9b (#6224 review): the host bounds the poll by the device code's
// expires_in; the handler's loop alone only ends on its ctx, so without the
// bound a never-approved login runs to the outer cap.
func TestMCPOAuthLoginPollStopsAtExpiresIn(t *testing.T) {
	f := newFakeOAuthMCPServer(t)
	f.expiresIn, f.interval = 2, 1 // never approved: authorization_pending for good
	mgr, _ := newMCPOAuthTestEnv(t, f, "fake-oauth")
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	started := time.Now()
	err := openTUIMCPOAuthLogin(ctx, mgr, "fake-oauth", func(tui2.MCPOAuthPrompt) {})
	if err == nil {
		t.Fatal("an unapproved device code must not log in")
	}
	if took := time.Since(started); took >= 4*time.Second {
		t.Fatalf("the poll ran %v: expires_in (2 s) must bound it, not the 6 s outer ctx (error: %v)", took, err)
	}
	if err.Error() != "Device code expired, please try again" {
		t.Fatalf("error = %q, want the expired text", err.Error())
	}
	if f.pollCount() == 0 {
		t.Fatal("the token endpoint was never polled")
	}
}

// A9c (#6224 review): the host's deferred ShutdownCallbackServer releases the
// loopback listener on every exit path. Pinned on the panel-close cancel, the
// one path the handler never closes itself (WaitForCallback just returns
// ctx.Err()).
func TestMCPOAuthLoginReleasesCallbackPortOnCancel(t *testing.T) {
	f := newFakeOAuthMCPServer(t)
	f.noDevice = true // the browser flow, so the callback listener is in use
	mgr, _ := newMCPOAuthTestEnv(t, f, "fake-oauth")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	prompted := make(chan tui2.MCPOAuthPrompt, 1)
	done := make(chan error, 1)
	go func() {
		done <- openTUIMCPOAuthLogin(ctx, mgr, "fake-oauth", func(p tui2.MCPOAuthPrompt) {
			select {
			case prompted <- p:
			default:
			}
		})
	}()
	var p tui2.MCPOAuthPrompt
	select {
	case p = <-prompted:
	case <-time.After(15 * time.Second):
		t.Fatal("the browser flow never prompted")
	}
	redirect, _ := callbackParams(t, p.VerifyURL)
	u, err := url.Parse(redirect)
	if err != nil {
		t.Fatalf("redirect %q: %v", redirect, err)
	}
	cancel() // the panel closed
	select {
	case err = <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("login error = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the login did not return after the cancel")
	}
	// The listener bound 127.0.0.1:<port>; binding the same address again
	// only works once the deferred shutdown closed it.
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", u.Port()))
	if err != nil {
		t.Fatalf("callback port still held after the login ended: %v", err)
	}
	ln.Close()
}

// tui2SimText renders the simulated screen like the shell's own tests do.
func tui2SimText(sim tcell.SimulationScreen) string {
	w, h := sim.Size()
	var b strings.Builder
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, _, _, _ := sim.GetContent(x, y)
			if r == 0 {
				r = ' '
			}
			b.WriteRune(r)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// A1 on the real panel: the shell's `l` runs the real host login against a
// token endpoint nobody listens on; the failure lands in the status line, the
// toast and the banner. None of them may carry the endpoint, its host or Go's
// dial error - before the fix the status line read "MCP OAuth failed for
// fake-oauth: Post \"http://127.0.0.1:PORT/token\": dial tcp ..." (#6224
// review).
func TestMCPOAuthPanelFailureNeverShowsEndpointURL(t *testing.T) {
	f := newFakeOAuthMCPServer(t)
	f.noDevice = true
	f.tokenURL = closedPortURL(t, "/token")
	mgr, _ := newMCPOAuthTestEnv(t, f, "fake-oauth")
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	sim.SetSize(110, 32)
	t.Cleanup(sim.Fini)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	prompts := make(chan tui2.MCPOAuthPrompt, 1)
	sh := tui2.New(tui2.Options{
		App: app, SessionName: "mcp-oauth-url", OnSubmit: func(string) {}, OnUserPrompt: func(string, string) {},
		MCPProvider: func() []tui2.MCPInfo {
			return []tui2.MCPInfo{{Name: "fake-oauth", Transport: "http", OAuthRequired: true, Status: "auth required"}}
		},
		OnMCPOAuthLogin: func(ctx context.Context, server string, prompt func(tui2.MCPOAuthPrompt)) error {
			return openTUIMCPOAuthLogin(ctx, mgr, server, func(p tui2.MCPOAuthPrompt) {
				select {
				case prompts <- p:
				default:
				}
				prompt(p)
			})
		},
	})
	startTUI2App(t, app)
	if got := postString(t, app, func() string { sh.OpenMCP(); return "ok" }); got != "ok" {
		t.Fatal("the /mcp panel did not open")
	}
	waitPost(t, app, "/mcp panel on screen", func() bool { return strings.Contains(tui2SimText(sim), "MCP servers") })
	// The panel opens with the filter focused; Tab moves to the list, where
	// the single-key actions fire (the pty harness sends the same pair).
	sim.InjectKey(tcell.KeyTab, 0, 0)
	time.Sleep(200 * time.Millisecond)
	sim.InjectKey(tcell.KeyRune, 'l', tcell.ModNone)
	var p tui2.MCPOAuthPrompt
	select {
	case p = <-prompts:
	case <-time.After(15 * time.Second):
		t.Fatal("`l` did not start the login (no prompt)")
	}
	redirect, state := callbackParams(t, p.VerifyURL)
	resp, err := http.Get(redirect + "?code=the-code&state=" + url.QueryEscape(state))
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	resp.Body.Close()
	waitPost(t, app, "failure on screen", func() bool { return strings.Contains(tui2SimText(sim), "Login failed") })
	frame := postString(t, app, func() string { return tui2SimText(sim) })
	// With the panel open the failure shows as the toast box (wrapped inside
	// its border) and as the banner text; the status bar is under the modal.
	flat := flattenFrame(frame)
	for _, want := range []string{
		"MCP OAuth failed for fake-oauth: Login failed; see the debug log for details", // the toast
		"Login failed; see the debug log for details",                                  // the banner
		"Press l to log in", // the failed state keeps the retry hint
	} {
		if !strings.Contains(flat, want) {
			t.Fatalf("the finished panel does not show %q:\n%s", want, frame)
		}
	}
	// Nothing on the finished panel carries the endpoints either (the
	// waiting banner's authorize URL is gone with the failed state).
	assertNoEndpointLeak(t, "panel frame", flat, f.tokenURL, f.srv.URL, "token-host-marker.invalid")
	// Esc closes the panel: the status line (the same message, truncated by
	// the mode indicators on its row) becomes visible.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitPost(t, app, "status line after Esc", func() bool {
		for _, line := range strings.Split(tui2SimText(sim), "\n") {
			if strings.Contains(line, "MCP OAuth failed for fake-oauth: Login failed") {
				return true
			}
		}
		return false
	})
	status := postString(t, app, func() string {
		for _, line := range strings.Split(tui2SimText(sim), "\n") {
			if strings.Contains(line, "MCP OAuth failed for fake-oauth: Login failed") {
				return strings.TrimSpace(line)
			}
		}
		return ""
	})
	if !strings.Contains(status, "Login failed") {
		t.Fatalf("status line = %q, want the failure text", status)
	}
	assertNoEndpointLeak(t, "status line", status, f.tokenURL, f.srv.URL)
}

// flattenFrame drops box-drawing characters and collapses whitespace so a
// message wrapped inside a bordered toast or a pane can be matched as one line.
func flattenFrame(frame string) string {
	clean := strings.Map(func(r rune) rune {
		switch r {
		case '│', '╭', '╮', '╰', '╯', '─', '█', '…':
			return ' '
		}
		return r
	}, frame)
	return strings.Join(strings.Fields(clean), " ")
}
