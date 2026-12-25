package a2a

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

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
