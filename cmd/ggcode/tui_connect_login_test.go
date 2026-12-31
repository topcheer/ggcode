package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/auth"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tui2"
)

// tui2-retirement S5#40 / S5#41: the /connect vendor logins. The GitHub
// Copilot device flow and the Claude OAuth login run against httptest servers
// through the auth package's seams, store their tokens in the auth package's
// own store, and the rows report the stored login; esc's context cancel ends
// a waiting flow.

// connectRewriteTransport points every request at a test server whatever host
// the flow dialed (github.com or an enterprise host), over the server's TLS.
type connectRewriteTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (rt *connectRewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = rt.target.Scheme
	clone.URL.Host = rt.target.Host
	clone.Host = rt.target.Host
	return rt.base.RoundTrip(clone)
}

// connectFakeGitHub is GitHub's device-flow endpoints on one TLS server. When
// pend is set the token poll answers authorization_pending forever (the cancel
// test); otherwise it hands the token on the first poll.
type connectFakeGitHub struct {
	server   *httptest.Server
	pend     bool
	mu       sync.Mutex
	requests []string
}

func newConnectFakeGitHub(t *testing.T, pend bool) *connectFakeGitHub {
	t.Helper()
	gh := &connectFakeGitHub{pend: pend}
	gh.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gh.mu.Lock()
		gh.requests = append(gh.requests, r.Method+" "+r.URL.Path+" client_id="+bodyString(body, "client_id")+" device_code="+bodyString(body, "device_code"))
		gh.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/login/device/code":
			_, _ = w.Write([]byte(`{"verification_uri":"https://github.com/login/device","user_code":"ABCD-EFGH","device_code":"dev-1","interval":0}`))
		case "/login/oauth/access_token":
			if gh.pend {
				_, _ = w.Write([]byte(`{"error":"authorization_pending"}`))
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"gho_test-TOKEN"}`))
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	t.Cleanup(gh.server.Close)
	return gh
}

func bodyString(body map[string]any, key string) string {
	v, _ := body[key].(string)
	return v
}

// connectLoginHost is a tuiConnect whose logins reach the fake servers: every
// request goes to the fake GitHub (the Copilot flow dials github.com or the
// enterprise host), the Claude exchange to its own fake, and the browser
// opener records the URL instead of opening anything.
func connectLoginHost(t *testing.T, gh *connectFakeGitHub, claudeToken *httptest.Server) (*tuiConnect, *connectLoginRecorder) {
	t.Helper()
	cfg, _ := nativeOnboardTestConfig(t)
	target, err := url.Parse(gh.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	rec := &connectLoginRecorder{}
	c := &tuiConnect{
		cfg:            cfg,
		curSession:     func() *session.Session { return nil },
		modelsChanged:  func() {},
		loginHTTP:      &http.Client{Transport: &connectRewriteTransport{target: target, base: gh.server.Client().Transport}},
		loginOpenURL:   func(u string) error { rec.opened = append(rec.opened, u); return nil },
		claudeTokenURL: claudeToken.URL,
	}
	return c, rec
}

type connectLoginRecorder struct {
	opened []string
	mu     sync.Mutex
	prompt tui2.ConnectLoginPrompt
}

func (r *connectLoginRecorder) show(p tui2.ConnectLoginPrompt) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prompt = p
}

func (r *connectLoginRecorder) shown() tui2.ConnectLoginPrompt {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.prompt
}

// The classification: the two oauth vendors by name, the enterprise prompt on
// the Copilot "enterprise" endpoint only, and another vendor's oauth untouched.
func TestConnectLoginForClassifiesTheOauthRows(t *testing.T) {
	for _, tc := range []struct {
		vendor, endpoint, authType, kind, provider string
		askURL                                     bool
	}{
		{"github-copilot", "github.com", "oauth", connectLoginCopilot, auth.ProviderGitHubCopilot, false},
		{"github-copilot", "enterprise", "oauth", connectLoginCopilot, auth.ProviderGitHubCopilot, true},
		{"github-copilot", "github.com", "api_key", "", "", false},
		{"github-copilot", "", "", "", "", false},
		{"anthropic", "oauth", "oauth", connectLoginClaude, auth.ProviderAnthropic, false},
		{"anthropic", "api", "oauth", connectLoginClaude, auth.ProviderAnthropic, false},
		{"anthropic", "oauth", "", "", "", false},
		{"opencode", "api", "oauth", "", "", false},
		{"deveco", "cn", "oauth", "", "", false},
	} {
		kind, provider, askURL := connectLoginFor(tc.vendor, tc.endpoint, tc.authType)
		if kind != tc.kind || provider != tc.provider || askURL != tc.askURL {
			t.Errorf("connectLoginFor(%q, %q, %q) = (%q, %q, %v), want (%q, %q, %v)", tc.vendor, tc.endpoint, tc.authType,
				kind, provider, askURL, tc.kind, tc.provider, tc.askURL)
		}
	}
}

// The GitHub Copilot device flow end to end: the page is handed the code and
// the verification URL (the browser opener gets the URL), the poll's token is
// stored in the auth package's store - the file under HOME that
// config.ResolveEndpoint reads - and the /connect rows report the login; the
// enterprise endpoint's URL travels with the token. Logout drops the record.
func TestConnectLoginCopilotDeviceFlowStoresTokenAndReportsIt(t *testing.T) {
	gh := newConnectFakeGitHub(t, false)
	c, rec := connectLoginHost(t, gh, httptest.NewServer(http.NotFoundHandler()))
	// GitHub.com: the enterprise URL of the call is dropped, as the legacy panel did.
	if who, err := c.login(context.Background(), auth.ProviderGitHubCopilot, "github.com", "https://ignored.example", rec.show); err != nil || who != "" {
		t.Fatalf("login github.com = (%q, %v)", who, err)
	}
	p := rec.shown()
	if p.UserCode != "ABCD-EFGH" || p.URL != "https://github.com/login/device" || p.OpenErr != nil {
		t.Fatalf("prompt = %+v, want the code, the URL and no browser error", p)
	}
	if len(rec.opened) != 1 || rec.opened[0] != "https://github.com/login/device" {
		t.Fatalf("browser opener = %q, want the verification URL", rec.opened)
	}
	// Stored exactly where the auth package expects: its default path, under
	// the temp HOME, and what the resolver hands the provider.
	path := auth.DefaultPath()
	if home := os.Getenv("HOME"); !strings.HasPrefix(path, home+string(os.PathSeparator)) {
		t.Fatalf("auth store %q is not under HOME %q", path, home)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("auth store: %v", err)
	}
	if !strings.Contains(string(raw), `"provider_id": "github-copilot"`) || !strings.Contains(string(raw), "gho_test-TOKEN") {
		t.Fatalf("auth store = %s, want the Copilot token", raw)
	}
	info, err := auth.DefaultStore().Load(auth.ProviderGitHubCopilot)
	if err != nil || info == nil || info.AccessToken != "gho_test-TOKEN" || info.EnterpriseURL != "" {
		t.Fatalf("stored login = %+v, %v", info, err)
	}
	resolved, err := c.cfg.ResolveEndpoint(auth.ProviderGitHubCopilot, "github.com")
	if err != nil {
		t.Fatalf("ResolveEndpoint: %v", err)
	}
	if resolved.APIKey != "gho_test-TOKEN" {
		t.Fatalf("resolved APIKey = %q, want the stored token", resolved.APIKey)
	}
	// The rows: the copilot ones read logged in and offer the logout, the
	// enterprise one still asks for its URL, the Claude one is not logged in.
	rows := c.infos()
	var sawGitHub, sawEnterprise, sawClaude bool
	for _, row := range rows {
		switch {
		case row.Vendor == auth.ProviderGitHubCopilot && row.Endpoint == "github.com":
			sawGitHub = true
			if row.KeyStatus != connectLoggedIn || row.Login != connectLoginCopilot || !row.LoggedIn || row.LoginAskURL || row.LoginURL != "" {
				t.Fatalf("github.com row = %+v", row)
			}
		case row.Vendor == auth.ProviderGitHubCopilot && row.Endpoint == "enterprise":
			sawEnterprise = true
			if row.KeyStatus != connectLoggedIn || row.Login != connectLoginCopilot || !row.LoggedIn || !row.LoginAskURL {
				t.Fatalf("enterprise row = %+v", row)
			}
		case row.Vendor == auth.ProviderAnthropic && row.AuthType == "oauth":
			sawClaude = true
			if row.KeyStatus != connectNotLoggedIn || row.Login != connectLoginClaude || row.LoggedIn || row.LoginAskURL {
				t.Fatalf("claude row = %+v", row)
			}
		}
	}
	if !sawGitHub || !sawEnterprise || !sawClaude {
		t.Fatalf("rows missing a login row: github=%v enterprise=%v claude=%v", sawGitHub, sawEnterprise, sawClaude)
	}
	// No row carries the token.
	for _, row := range rows {
		for _, s := range connectStringFields(reflect.ValueOf(row)) {
			if strings.Contains(s, "gho_test-TOKEN") {
				t.Fatalf("row %s/%s leaks the token: %q", row.Vendor, row.Endpoint, s)
			}
		}
	}
	// Logout drops the record; the rows go back to the login hint.
	if err := c.logout(auth.ProviderGitHubCopilot, "enterprise"); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if info, err := auth.DefaultStore().Load(auth.ProviderGitHubCopilot); err != nil || info != nil {
		t.Fatalf("store after logout = %+v, %v", info, err)
	}
	for _, row := range c.infos() {
		if row.Vendor == auth.ProviderGitHubCopilot && (row.KeyStatus != connectNotLoggedIn || row.LoggedIn) {
			t.Fatalf("row after logout = %+v", row)
		}
	}
	// The enterprise endpoint: the typed URL reaches the flow and the token
	// carries it, which is how the resolver finds the enterprise API base.
	if _, err := c.login(context.Background(), auth.ProviderGitHubCopilot, "enterprise", "https://github.example.com/", rec.show); err != nil {
		t.Fatalf("login enterprise: %v", err)
	}
	info, err = auth.DefaultStore().Load(auth.ProviderGitHubCopilot)
	if err != nil || info == nil || info.EnterpriseURL != "github.example.com" {
		t.Fatalf("enterprise login = %+v, %v", info, err)
	}
	resolved, err = c.cfg.ResolveEndpoint(auth.ProviderGitHubCopilot, "enterprise")
	if err != nil {
		t.Fatalf("ResolveEndpoint enterprise: %v", err)
	}
	if resolved.APIKey != "gho_test-TOKEN" || resolved.BaseURL != "https://copilot-api.github.example.com" {
		t.Fatalf("enterprise resolved = key %q base %q", resolved.APIKey, resolved.BaseURL)
	}
	for _, row := range c.infos() {
		if row.Vendor == auth.ProviderGitHubCopilot && row.Endpoint == "enterprise" && row.LoginURL != "github.example.com" {
			t.Fatalf("enterprise row after login = %+v", row)
		}
	}
	// A vendor without a login of its own is refused, before any network.
	if _, err := c.login(context.Background(), "openai", "api", "", rec.show); err == nil || !strings.Contains(err.Error(), "takes no login") {
		t.Fatalf("openai login err = %v, want a refusal", err)
	}
	if err := c.logout("openai", "api"); err == nil {
		t.Fatal("openai logout must be refused")
	}
}

// A login the user backs out of (esc: the ctx ends) stops waiting at once and
// reports the cancel; nothing is stored.
func TestConnectLoginCopilotCancelEndsThePollAndStoresNothing(t *testing.T) {
	gh := newConnectFakeGitHub(t, true)
	c, rec := connectLoginHost(t, gh, httptest.NewServer(http.NotFoundHandler()))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	shown := make(chan struct{}, 1)
	errCh := make(chan error, 1)
	go func() {
		_, err := c.login(ctx, auth.ProviderGitHubCopilot, "github.com", "", func(p tui2.ConnectLoginPrompt) {
			rec.show(p)
			select {
			case shown <- struct{}{}:
			default:
			}
		})
		errCh <- err
	}()
	select {
	case <-shown:
	case <-time.After(5 * time.Second):
		t.Fatal("the device flow never showed its code")
	}
	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled login err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the poll kept running after the cancel")
	}
	if info, err := auth.DefaultStore().Load(auth.ProviderGitHubCopilot); err != nil || info != nil {
		t.Fatalf("a cancelled login stored %+v, %v", info, err)
	}
}

// The Claude OAuth login end to end: the flow's local callback receives the
// browser's redirect, the exchange posts to the token endpoint, and the tokens
// land in the auth store with an expiry; a cancel while waiting for the
// browser ends the wait and stores nothing.
func TestConnectLoginClaudeOAuthStoresTokenFromTheLocalCallback(t *testing.T) {
	var exchanged map[string]any
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&exchanged); err != nil {
			t.Errorf("decode exchange: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"sk-ant-oat-TEST","refresh_token":"rt-TEST","expires_in":3600,"scope":"s"}`))
	}))
	t.Cleanup(tokenSrv.Close)
	c, rec := connectLoginHost(t, newConnectFakeGitHub(t, false), tokenSrv)
	errCh := make(chan error, 1)
	go func() {
		_, err := c.login(context.Background(), auth.ProviderAnthropic, "oauth", "", rec.show)
		errCh <- err
	}()
	// The page URL carries the local redirect and the state; the browser's
	// redirect is replayed against the listener.
	var auto string
	deadline := time.Now().Add(5 * time.Second)
	for auto == "" && time.Now().Before(deadline) {
		if p := rec.shown(); p.URL != "" {
			auto = p.URL
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if auto == "" {
		t.Fatal("the Claude flow never showed its URL")
	}
	u, err := url.Parse(auto)
	if err != nil {
		t.Fatalf("authorize URL: %v", err)
	}
	redirect := u.Query().Get("redirect_uri")
	if !strings.HasPrefix(redirect, "http://localhost:") || !strings.HasSuffix(redirect, "/callback") {
		t.Fatalf("redirect_uri = %q, want the local callback", redirect)
	}
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noRedirect.Get(redirect + "?code=code-1&state=" + u.Query().Get("state"))
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("callback status = %d, want the success redirect", resp.StatusCode)
	}
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("claude login: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the Claude login did not finish after the callback")
	}
	if exchanged["code"] != "code-1" || exchanged["grant_type"] != "authorization_code" || exchanged["redirect_uri"] != redirect || exchanged["code_verifier"] == "" {
		t.Fatalf("exchange body = %v", exchanged)
	}
	info, err := auth.DefaultStore().Load(auth.ProviderAnthropic)
	if err != nil || info == nil || info.AccessToken != "sk-ant-oat-TEST" || info.RefreshToken != "rt-TEST" || info.Type != "oauth" {
		t.Fatalf("stored claude login = %+v, %v", info, err)
	}
	if info.ExpiresAt.Before(time.Now().Add(50*time.Minute)) || info.ExpiresAt.After(time.Now().Add(70*time.Minute)) {
		t.Fatalf("expires at %s, want about an hour", info.ExpiresAt)
	}
	if _, err := os.Stat(auth.DefaultPath()); err != nil {
		t.Fatalf("auth store: %v", err)
	}
	resolved, err := c.cfg.ResolveEndpoint(auth.ProviderAnthropic, "oauth")
	if err != nil {
		t.Fatalf("ResolveEndpoint: %v", err)
	}
	if resolved.APIKey != "sk-ant-oat-TEST" {
		t.Fatalf("resolved APIKey = %q, want the stored access token", resolved.APIKey)
	}
	var claudeRow *tui2.ConnectInfo
	rows := c.infos()
	for i := range rows {
		if rows[i].Vendor == auth.ProviderAnthropic && rows[i].AuthType == "oauth" {
			claudeRow = &rows[i]
		}
	}
	if claudeRow == nil || claudeRow.KeyStatus != connectLoggedIn || claudeRow.Login != connectLoginClaude || !claudeRow.LoggedIn {
		t.Fatalf("claude row = %+v", claudeRow)
	}
	if err := c.logout(auth.ProviderAnthropic, "oauth"); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if info, err := auth.DefaultStore().Load(auth.ProviderAnthropic); err != nil || info != nil {
		t.Fatalf("store after logout = %+v, %v", info, err)
	}
	// A record with a refresh token but no access token still counts as
	// logged in (the refresh path handles it); an empty one does not.
	if err := auth.DefaultStore().Save(&auth.Info{ProviderID: auth.ProviderAnthropic, Type: "oauth", RefreshToken: "rt-ONLY"}); err != nil {
		t.Fatalf("save: %v", err)
	}
	if loggedIn, _, _ := connectLoginState(auth.ProviderAnthropic); !loggedIn {
		t.Fatal("a refresh-only record must read as logged in")
	}
	if err := auth.DefaultStore().Save(&auth.Info{ProviderID: auth.ProviderAnthropic, Type: "oauth"}); err != nil {
		t.Fatalf("save: %v", err)
	}
	if loggedIn, _, _ := connectLoginState(auth.ProviderAnthropic); loggedIn {
		t.Fatal("an empty record must read as not logged in")
	}
}

// esc while the Claude flow waits for the browser: the ctx ends the wait at
// once and nothing is stored.
func TestConnectLoginClaudeCancelEndsTheWait(t *testing.T) {
	c, rec := connectLoginHost(t, newConnectFakeGitHub(t, false), httptest.NewServer(http.NotFoundHandler()))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		_, err := c.login(ctx, auth.ProviderAnthropic, "oauth", "", rec.show)
		errCh <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for rec.shown().URL == "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if rec.shown().URL == "" {
		t.Fatal("the Claude flow never showed its URL")
	}
	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled login err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the Claude flow kept waiting after the cancel")
	}
	if info, err := auth.DefaultStore().Load(auth.ProviderAnthropic); err != nil || info != nil {
		t.Fatalf("a cancelled login stored %+v, %v", info, err)
	}
}

// Source pin (the tui2_connect_wiring_test.go style): the panel reaches the
// logins only through the shell options.
func TestOpenTUIWiresConnectLoginHooks(t *testing.T) {
	body := runOpenTUISource(t)
	for _, line := range []string{`OnConnectLogin:\s+connect\.login,`, `OnConnectLogout:\s+connect\.logout,`} {
		if !regexp.MustCompile(line).MatchString(body) {
			t.Fatalf("runOpenTUI's shell options must wire %s; without it the page's Log in / Log out do nothing", line)
		}
	}
}
