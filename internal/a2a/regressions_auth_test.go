// auth regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package a2a

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

// ---- from zz_issue1107_test.go ----

func TestIssue1107_AuthRequiredNotTerminal(t *testing.T) {
	if TaskStateAuthRequired.IsTerminal() {
		t.Fatal("auth-required must not be terminal (#1107): tasks in this state must stay resumable")
	}
	if TaskStateInputRequired.IsTerminal() {
		t.Fatal("input-required must not be terminal")
	}
	for _, s := range []TaskState{TaskStateCompleted, TaskStateFailed, TaskStateCanceled, TaskStateRejected} {
		if !s.IsTerminal() {
			t.Fatalf("state %s must remain terminal", s)
		}
	}
}

// ---- from zz_issue125_auth_taxonomy_test.go ----

// #125/G2: auth reason taxonomy - first failing arm is classified, and a
// presented-but-invalid credential is rejected outright (no silent
// fall-through to another arm).
func TestIssue125_AuthReasonTaxonomy(t *testing.T) {
	// keylessA2A models an mTLS-only server: HasAuth() is true, no API key is
	// set, so EffectiveAPIKey() is "" and cmd/ggcode/root.go's
	// ServerConfig{APIKey: a2aAPIKey(cfg)} yields a server with zero keys.
	keylessA2A := config.A2AConfig{Auth: config.A2AAuthConfig{MTLS: &config.A2AMTLSConfig{}}}
	keylessSrv := NewServer(ServerConfig{APIKey: keylessA2A.EffectiveAPIKey(), APIKeys: keylessA2A.Auth.APIKeys}, NewTaskHandler(t.TempDir(), nil, nil))
	cases := []struct {
		name   string
		srv    *Server
		header func(*http.Request)
		wantOK bool
		want   string
	}{
		{"api_key_valid", &Server{apiKeys: []string{"k1"}}, func(r *http.Request) {
			r.Header.Set("X-API-Key", "k1")
		}, true, ""},
		{"api_key_invalid", &Server{apiKeys: []string{"k1"}}, func(r *http.Request) {
			r.Header.Set("X-API-Key", "wrong")
		}, false, "api_key_invalid"},
		{"api_key_missing", &Server{apiKeys: []string{"k1"}}, func(r *http.Request) {}, false, "api_key_missing"},
		{"bearer_validator_absent", &Server{}, func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer tok")
		}, false, "bearer_validator_absent"},
		{"mtls_missing", &Server{mtlsEnabled: true}, func(r *http.Request) {}, false, "mtls_client_cert_missing"},
		{"open_arm_allowed", &Server{}, func(r *http.Request) {}, true, ""},
		{"open_arm_refused", &Server{requireAuth: true}, func(r *http.Request) {}, false, "unauthenticated_denied"},
		// Sharp edge (#6288 review finding 1): a keyless server (OAuth2/OIDC/
		// mTLS-only, zero configured keys) that is PRESENTED the default key -
		// what a default-configured peer sends via NewRemoteTool(reg, "") -
		// answers api_key_invalid, not a clearer "API keys not accepted
		// here". Pinned as the current intended precedence; see
		// TestIssue125_KeylessServerDefaultKeyIsInvalid for the wire form.
		{"keyless_server_default_key", keylessSrv, func(r *http.Request) {
			r.Header.Set("X-API-Key", config.DefaultA2AAPIKey)
		}, false, "api_key_invalid"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			tc.header(r)
			ok, reason := tc.srv.authenticateRequest(r)
			if ok != tc.wantOK || reason != tc.want {
				t.Fatalf("got ok=%v reason=%q, want ok=%v reason=%q", ok, reason, tc.wantOK, tc.want)
			}
		})
	}
}

// #125/G2 sharp edge on the wire (#6288 review finding 1): an OAuth2/OIDC/
// mTLS-only server has EffectiveAPIKey()=="" and therefore zero configured
// keys, while a default-configured peer (NewRemoteTool(reg, "") substitutes
// config.DefaultA2AAPIKey) always presents the default key. The server answers
// 401 api_key_invalid - "a presented credential that matches nothing is
// invalid" - rather than "API keys are not accepted here". Pinned as the
// CURRENT intended behaviour: a presented credential is classified before
// any other arm, so a channel mismatch never silently falls through to the
// open arm. Changing it is a product decision about #125 precedence, not a
// test fix.
func TestIssue125_KeylessServerDefaultKeyIsInvalid(t *testing.T) {
	cfg := config.A2AConfig{Auth: config.A2AAuthConfig{MTLS: &config.A2AMTLSConfig{}}}
	if !cfg.HasAuth() || cfg.EffectiveAPIKey() != "" {
		t.Fatalf("precondition: mTLS-only config must be keyless, got HasAuth=%v key=%q", cfg.HasAuth(), cfg.EffectiveAPIKey())
	}
	// Wired the way cmd/ggcode/root.go builds the server: ServerConfig{APIKey:
	// a2aAPIKey(cfg), APIKeys: cfg.A2A.Auth.APIKeys}, then the mTLS arm on.
	srv := NewServer(ServerConfig{APIKey: cfg.EffectiveAPIKey(), APIKeys: cfg.Auth.APIKeys}, NewTaskHandler(t.TempDir(), nil, nil))
	srv.SetMTLSEnabled(true)
	if len(srv.apiKeys) != 0 {
		t.Fatalf("precondition: server must have zero keys, got %d", len(srv.apiKeys))
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", srv.handleRPC)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	req, _ := http.NewRequest(http.MethodPost, ts.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"x"}`))
	req.Header.Set("X-API-Key", config.DefaultA2AAPIKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 for the default key on a keyless server", resp.StatusCode)
	}
	if reason := resp.Header.Get("X-Auth-Reason"); reason != "api_key_invalid" {
		t.Fatalf("reason = %q, want api_key_invalid", reason)
	}
}

// #125/G1: 401 carries WWW-Authenticate + X-Auth-Reason; body stays
// "unauthorized" for wire compatibility.
func TestIssue125_ChallengeHeadersOn401(t *testing.T) {
	s := &Server{apiKeys: []string{"k1"}}
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleRPC)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	resp, err := http.Post(ts.URL, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"x"}`))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if ch := resp.Header.Get("WWW-Authenticate"); !strings.Contains(ch, "X-API-Key") {
		t.Fatalf("challenge = %q", ch)
	}
	if reason := resp.Header.Get("X-Auth-Reason"); reason != "api_key_missing" {
		t.Fatalf("reason = %q", reason)
	}
	buf := make([]byte, 128)
	n, _ := resp.Body.Read(buf)
	if !strings.Contains(string(buf[:n]), "unauthorized") {
		t.Fatalf("body = %q", string(buf[:n]))
	}
}

// #125/G4: the CLI surfaces an actionable 401 diagnosis instead of a
// JSON decode error.
func TestIssue125_CLI401Diagnosis(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Auth-Reason", "api_key_invalid")
		w.Header().Set("WWW-Authenticate", `X-API-Key realm="ggcode-a2a"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer ts.Close()

	_, err := IntrospectPeerV3(context.Background(), ts.URL, "bad", "", nil, SnapshotRequest{Depth: DepthFull})
	if err == nil {
		t.Fatal("want error")
	}
	msg := err.Error()
	for _, want := range []string{"HTTP 401", "unauthorized", "reason=api_key_invalid", "remediation", "X-API-Key"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error missing %q: %s", want, msg)
		}
	}
}

// ---- from zz_issue715_test.go ----

func issue715Server(t *testing.T, mutate func(*ServerConfig)) *Server {
	t.Helper()
	handler := NewTaskHandler(".", nil, nil)
	cfg := ServerConfig{
		Host:                  "127.0.0.1",
		Port:                  0,
		APIKey:                "issue715-real-key",
		PushCallbackAllowlist: []string{"push-ok.invalid"},
	}
	if mutate != nil {
		mutate(&cfg)
	}
	srv := NewServer(cfg, handler)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	return srv
}

func issue715SetPush(t *testing.T, srv *Server, apiKey string, cfg PushNotificationConfig) JSONRPCResponse {
	t.Helper()
	params, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	reqBody, _ := json.Marshal(JSONRPCRequest{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`1`),
		Method:  "tasks/pushNotificationConfig/set",
		Params:  params,
	})
	httpReq, err := http.NewRequest("POST", srv.Endpoint()+"/", bytes.NewReader(reqBody))
	if err != nil {
		t.Fatal(err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		httpReq.Header.Set("X-API-Key", apiKey)
	}
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("HTTP status %d", resp.StatusCode)
	}
	var out JSONRPCResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestIssue715_PushDisabledWithoutRealAuth(t *testing.T) {
	handler := NewTaskHandler(".", nil, nil)

	srvNoAuth := NewServer(ServerConfig{Host: "127.0.0.1", Port: 0}, handler)
	if err := srvNoAuth.Start(); err != nil {
		t.Fatal(err)
	}
	defer srvNoAuth.Stop()
	if got := srvNoAuth.pushRegistrationDisabled(); got == "" {
		t.Fatal("expected push disabled with no auth configured")
	}
	resp := issue715SetPush(t, srvNoAuth, "", PushNotificationConfig{TaskID: "t1", URL: "https://push-ok.invalid/cb"})
	if resp.Error == nil || resp.Error.Code != ErrPushAuthNotConfigured.Code {
		t.Fatalf("expected ErrPushAuthNotConfigured, got %+v", resp.Error)
	}

	srvDefault := NewServer(ServerConfig{Host: "127.0.0.1", Port: 0, APIKey: config.DefaultA2AAPIKey}, handler)
	if err := srvDefault.Start(); err != nil {
		t.Fatal(err)
	}
	defer srvDefault.Stop()
	if got := srvDefault.pushRegistrationDisabled(); got == "" {
		t.Fatal("expected push disabled with only the default public key")
	}
	resp = issue715SetPush(t, srvDefault, config.DefaultA2AAPIKey, PushNotificationConfig{TaskID: "t1", URL: "https://push-ok.invalid/cb"})
	if resp.Error == nil || resp.Error.Code != ErrPushAuthNotConfigured.Code {
		t.Fatalf("expected ErrPushAuthNotConfigured, got %+v", resp.Error)
	}

	srvReal := NewServer(ServerConfig{Host: "127.0.0.1", Port: 0, APIKey: "real-secret"}, handler)
	if err := srvReal.Start(); err != nil {
		t.Fatal(err)
	}
	defer srvReal.Stop()
	if got := srvReal.pushRegistrationDisabled(); got != "" {
		t.Fatalf("expected push enabled with real key, got reason %q", got)
	}
}

func TestIssue715_RejectsInternalAndUnsafeURLs(t *testing.T) {
	srv := issue715Server(t, nil)
	bad := []string{
		"http://127.0.0.1:8080/cb",
		"http://169.254.169.254/latest/meta-data/",
		"https://169.254.169.254/latest/meta-data/",
		"https://10.1.2.3/cb",
		"https://192.168.1.1/cb",
		"https://172.16.0.5/cb",
		"https://[fd00::1]/cb",
		"https://[::1]/cb",
		"ftp://example.invalid/cb",
		"not-a-url",
		"file:///etc/passwd",
		"https:///nohost/cb",
	}
	for _, u := range bad {
		resp := issue715SetPush(t, srv, "issue715-real-key", PushNotificationConfig{TaskID: "t1", URL: u})
		if resp.Error == nil {
			t.Errorf("URL %q: expected rejection, got success", u)
		} else if !strings.Contains(strings.ToLower(resp.Error.Data), "url") && !strings.Contains(strings.ToLower(resp.Error.Message), "url") {
			t.Errorf("URL %q: unexpected error %+v", u, resp.Error)
		}
	}
}

func TestIssue715_AcceptsValidURL(t *testing.T) {
	srv := issue715Server(t, nil)
	resp := issue715SetPush(t, srv, "issue715-real-key", PushNotificationConfig{
		TaskID: "t1",
		URL:    "https://push-ok.invalid/cb",
	})
	if resp.Error != nil {
		t.Fatalf("expected success for allowlisted https host, got %+v", resp.Error)
	}
	var cfg PushNotificationConfig
	raw, err := json.Marshal(resp.Result)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.ID == "" {
		t.Error("expected auto-generated config ID")
	}
}

func TestIssue715_WildcardRequiresOptIn(t *testing.T) {
	srv := issue715Server(t, nil)
	resp := issue715SetPush(t, srv, "issue715-real-key", PushNotificationConfig{
		TaskID: "",
		URL:    "https://push-ok.invalid/cb",
	})
	if resp.Error == nil {
		t.Fatal("expected wildcard config rejection without opt-in")
	}
	if !strings.Contains(resp.Error.Data, "taskId") {
		t.Errorf("expected wildcard explanation, got %+v", resp.Error)
	}

	srvOpt := issue715Server(t, func(c *ServerConfig) { c.AllowWildcardPushCallbacks = true })
	resp = issue715SetPush(t, srvOpt, "issue715-real-key", PushNotificationConfig{
		TaskID: "",
		URL:    "https://push-ok.invalid/cb",
	})
	if resp.Error != nil {
		t.Fatalf("expected success with wildcard opt-in, got %+v", resp.Error)
	}
}

func TestIssue715_AllowlistCIDRAndHost(t *testing.T) {
	handler := NewTaskHandler(".", nil, nil)
	srv := NewServer(ServerConfig{
		Host:                  "127.0.0.1",
		Port:                  0,
		APIKey:                "issue715-real-key",
		PushCallbackAllowlist: []string{"192.168.50.0/24", "collector.lan"},
	}, handler)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()

	if err := srv.validatePushCallbackURL("http://192.168.50.7/cb"); err != nil {
		t.Errorf("CIDR-allowlisted private IP should pass: %v", err)
	}
	if err := srv.validatePushCallbackURL("http://collector.lan/cb"); err != nil {
		t.Errorf("host-allowlisted plain http should pass: %v", err)
	}
	if err := srv.validatePushCallbackURL("https://192.168.99.9/cb"); err == nil {
		t.Error("private IP outside allowlist CIDR should be rejected")
	}
	if err := srv.validatePushCallbackURL("https://10.0.0.1/cb"); err == nil {
		t.Error("non-allowlisted private IP should be rejected")
	}
}

func TestIssue715_HostnameResolvingToPrivateIPRejected(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer ts.Close()

	handler := NewTaskHandler(".", nil, nil)
	srv := NewServer(ServerConfig{Host: "127.0.0.1", Port: 0, APIKey: "issue715-real-key"}, handler)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()

	if err := srv.validatePushCallbackURL("https://localhost/cb"); err == nil {
		t.Error("localhost (resolves to loopback) should be rejected")
	}
}

func TestIssue715_RedirectRevalidated(t *testing.T) {
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("internal endpoint must never be reached")
		w.WriteHeader(200)
	}))
	defer internal.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, internal.URL+"/secret", http.StatusFound)
	}))
	defer redirector.Close()

	handler := NewTaskHandler(".", nil, nil)
	srv := NewServer(ServerConfig{
		Host:                  "127.0.0.1",
		Port:                  0,
		APIKey:                "issue715-real-key",
		PushCallbackAllowlist: []string{"127.0.0.1"},
	}, handler)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()

	if err := srv.validatePushCallbackURL(internal.URL + "/secret"); err != nil {
		t.Errorf("allowlisted loopback URL should pass validation: %v", err)
	}

	client := srv.pushHTTPClient()
	if client.Timeout != 10*time.Second {
		t.Errorf("expected 10s timeout, got %v", client.Timeout)
	}
	if client.CheckRedirect == nil {
		t.Fatal("expected CheckRedirect to be set")
	}
	hopOK, _ := http.NewRequest("GET", "http://127.0.0.1/cb", nil)
	if err := client.CheckRedirect(hopOK, []*http.Request{}); err != nil {
		t.Errorf("allowlisted redirect hop should pass: %v", err)
	}
	badHop, _ := http.NewRequest("GET", "https://169.254.169.254/", nil)
	if err := client.CheckRedirect(badHop, []*http.Request{}); err == nil {
		t.Error("redirect to link-local metadata endpoint must be blocked")
	}
	var via []*http.Request
	for i := 0; i < 5; i++ {
		r, _ := http.NewRequest("GET", fmt.Sprintf("https://push-ok.invalid/h%d", i), nil)
		via = append(via, r)
	}
	next, _ := http.NewRequest("GET", "https://push-ok.invalid/h6", nil)
	if err := client.CheckRedirect(next, via); err == nil {
		t.Error("expected redirect chain limit error")
	}
}

func TestIssue715_FireSkipsUnverifiableConfigs(t *testing.T) {
	handler := NewTaskHandler(".", nil, nil)
	srv := NewServer(ServerConfig{Host: "127.0.0.1", Port: 0, APIKey: "issue715-real-key"}, handler)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()

	srv.pushMu.Lock()
	srv.pushConfigs["stale"] = PushNotificationConfig{
		ID:     "stale",
		TaskID: "t1",
		URL:    "http://169.254.169.254/latest/meta-data/",
	}
	srv.pushConfigs["unresolvable"] = PushNotificationConfig{
		ID:     "unresolvable",
		TaskID: "t1",
		URL:    "https://no-such-host-issue715.invalid/cb",
	}
	srv.pushMu.Unlock()

	done := make(chan struct{})
	safegoDone := func() {
		srv.firePushNotifications("t1", StreamResponse{
			Task: &Task{ID: "t1"},
		})
		time.Sleep(300 * time.Millisecond)
		close(done)
	}
	go safegoDone()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("firePushNotifications did not settle in time")
	}
}
