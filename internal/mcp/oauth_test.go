package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/auth"
)

func TestOAuthHandler_providerID(t *testing.T) {
	h := NewOAuthHandler("test-server", "https://example.com", nil)
	if h.providerID() != "mcp:test-server" {
		t.Errorf("providerID = %q, want %q", h.providerID(), "mcp:test-server")
	}
}

func TestOAuthHandler_canonicalProviderID(t *testing.T) {
	h := NewOAuthHandler("test-server", "https://example.com/mcp", nil)
	h.state = &oauthState{
		protectedResourceMeta: &ProtectedResourceMetadata{
			Resource: StringOrArray{"https://api.example.com/mcp/"},
		},
		authorizationServerMeta: &AuthorizationServerMetadata{
			Issuer: "HTTPS://AUTH.EXAMPLE.COM/",
		},
	}
	if got := h.canonicalProviderID(); got != "mcp-shared:https://auth.example.com|https://api.example.com/mcp" {
		t.Fatalf("canonicalProviderID = %q", got)
	}
}

func TestOAuthHandler_ServerName(t *testing.T) {
	h := NewOAuthHandler("my-server", "https://example.com", nil)
	if h.ServerName() != "my-server" {
		t.Errorf("ServerName = %q", h.ServerName())
	}
}

// TestOAuthHandler_Close pins Close on a handler whose callback server was
// never started: there is nothing to shut down, the callback channel must stay
// nil, a pending OAuth state must be cleared, and a second Close is harmless.
func TestOAuthHandler_Close(t *testing.T) {
	cases := []struct {
		name      string
		withState bool
	}{
		{name: "FreshHandlerWithoutState"},
		{name: "PendingStateIsCleared", withState: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := NewOAuthHandler("test", "https://example.com", nil)
			if tc.withState {
				h.state = &oauthState{state: "pending"}
			}

			h.Close()
			h.Close() // must be idempotent

			h.mu.Lock()
			defer h.mu.Unlock()
			if h.callbackSrv != nil || h.callbackCh != nil {
				t.Fatalf("Close left callbackSrv=%v callbackCh=%v, want both nil", h.callbackSrv, h.callbackCh)
			}
			if tc.withState && (h.state == nil || h.state.state != "") {
				t.Fatalf("Close must clear the pending OAuth state, got %+v", h.state)
			}
		})
	}
}

func TestBuildProtectedResourceWellKnown(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"https://example.com", "https://example.com/.well-known/oauth-protected-resource"},
		{"https://example.com/", "https://example.com/.well-known/oauth-protected-resource"},
		{"https://example.com/api", "https://example.com/.well-known/oauth-protected-resource"},
	}
	for _, tc := range tests {
		got := buildProtectedResourceWellKnown(tc.input)
		if got != tc.want {
			t.Errorf("buildProtectedResourceWellKnown(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestOAuthHandler_discoverProtectedResource(t *testing.T) {
	metadata := ProtectedResourceMetadata{
		Resource:             StringOrArray{"https://example.com"},
		AuthorizationServers: []string{"https://auth.example.com"},
	}
	body, _ := json.Marshal(metadata)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(body)
	}))
	defer server.Close()

	h := NewOAuthHandler("test", server.URL, nil)
	err := h.discoverProtectedResource(context.Background(), server.URL+"/.well-known/oauth-protected-resource")
	if err != nil {
		t.Fatalf("error: %v", err)
	}
}

func TestOAuthHandler_fetchAuthorizationServerMeta(t *testing.T) {
	meta := AuthorizationServerMetadata{
		Issuer:                "https://auth.example.com",
		AuthorizationEndpoint: "https://auth.example.com/authorize",
		TokenEndpoint:         "https://auth.example.com/token",
		RegistrationEndpoint:  "https://auth.example.com/register",
		ScopesSupported:       []string{"read", "write"},
	}
	body, _ := json.Marshal(meta)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(body)
	}))
	defer server.Close()

	h := NewOAuthHandler("test", "https://example.com", nil)
	got, err := h.fetchAuthorizationServerMeta(context.Background(), server.URL)
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if got.Issuer != "https://auth.example.com" {
		t.Errorf("issuer = %q", got.Issuer)
	}
	if len(got.ScopesSupported) != 2 {
		t.Errorf("scopes = %v", got.ScopesSupported)
	}
}

// discoverProtectedResource alone must not clear the discovery requirement:
// NeedsDiscovery stays true until the authorization-server metadata is known.
func TestOAuthHandler_ProtectedResourceDiscoveryKeepsNeedsDiscovery(t *testing.T) {
	protectedMeta := ProtectedResourceMetadata{
		Resource:             StringOrArray{"https://example.com"},
		AuthorizationServers: []string{"https://auth.example.com"},
	}
	protectedBody, _ := json.Marshal(protectedMeta)

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/oauth-protected-resource", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(protectedBody)
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	h := NewOAuthHandler("test", server.URL, nil)
	if err := h.discoverProtectedResource(context.Background(), server.URL+"/.well-known/oauth-protected-resource"); err != nil {
		t.Fatalf("discoverProtectedResource error: %v", err)
	}
	if !h.NeedsDiscovery() {
		t.Fatal("protected-resource discovery alone must not clear NeedsDiscovery: the authorization-server metadata is still unknown")
	}
}

func TestTokenExpiry(t *testing.T) {
	before := time.Now()
	expiry := tokenExpiry(3600)
	if expiry.Before(before.Add(3599*time.Second)) || expiry.After(before.Add(3601*time.Second)) {
		t.Errorf("tokenExpiry(3600) = %v, unexpected", expiry)
	}
}

func TestOAuthRequiredError(t *testing.T) {
	h := NewOAuthHandler("test-server", "https://example.com", nil)
	err := &OAuthRequiredError{Handler: h}
	if err.Error() != "oauth authentication required" {
		t.Errorf("Error() = %q", err.Error())
	}
}

func TestOAuthHandler_SaveToken(t *testing.T) {
	dir := t.TempDir()
	store := auth.NewStore(dir + "/auth.json")
	h := NewOAuthHandler("test", "https://example.com", store)

	err := h.SaveToken(&TokenResponse{
		AccessToken:  "my-token",
		TokenType:    "Bearer",
		RefreshToken: "my-refresh",
		ExpiresIn:    3600,
	})
	if err != nil {
		t.Fatalf("SaveToken error: %v", err)
	}

	info, err := store.Load(h.providerID())
	if err != nil {
		t.Fatalf("Load error: %v", err)
	}
	if info.AccessToken != "my-token" {
		t.Errorf("token = %q", info.AccessToken)
	}
}

func TestOAuthHandler_GetAccessToken_NoToken(t *testing.T) {
	dir := t.TempDir()
	store := auth.NewStore(dir + "/auth.json")
	h := NewOAuthHandler("test", "https://example.com", store)
	token, err := h.GetAccessToken(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if token != "" {
		t.Errorf("expected empty token, got %q", token)
	}
}

func TestOAuthHandler_GetAccessToken_ValidToken(t *testing.T) {
	dir := t.TempDir()
	store := auth.NewStore(dir + "/auth.json")
	h := NewOAuthHandler("test", "https://example.com", store)

	h.SaveToken(&TokenResponse{
		AccessToken: "valid-token",
		TokenType:   "Bearer",
		ExpiresIn:   3600,
	})

	token, err := h.GetAccessToken(context.Background())
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if token != "valid-token" {
		t.Errorf("token = %q, want %q", token, "valid-token")
	}
}

func TestOAuthHandler_GetAccessToken_UsesCanonicalSharedTokenAfterDiscovery(t *testing.T) {
	dir := t.TempDir()
	store := auth.NewStore(dir + "/auth.json")
	if err := store.Save(&auth.Info{
		ProviderID:    "mcp-shared:https://auth.example.com|https://api.example.com/mcp",
		Type:          "oauth",
		AccessToken:   "shared-token",
		RefreshToken:  "shared-refresh",
		OAuthIssuer:   "https://auth.example.com",
		OAuthResource: "https://api.example.com/mcp",
		ExpiresAt:     time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	h := NewOAuthHandler("different-server-name", "https://api.example.com/mcp", store)
	h.state = &oauthState{
		protectedResourceMeta: &ProtectedResourceMetadata{
			Resource: StringOrArray{"https://api.example.com/mcp"},
		},
		authorizationServerMeta: &AuthorizationServerMetadata{
			Issuer: "https://auth.example.com",
		},
	}
	token, err := h.GetAccessToken(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if token != "shared-token" {
		t.Fatalf("token = %q, want shared-token", token)
	}
}

func TestAdapter_NewAdapter(t *testing.T) {
	tools := []ToolDefinition{
		{Name: "tool1", Description: "First", InputSchema: json.RawMessage(`{"type":"object"}`)},
		{Name: "tool2", Description: "Second", InputSchema: json.RawMessage(`{"type":"object"}`)},
	}
	a := NewAdapter("test-server", nil, tools)
	if a.ServerName() != "test-server" {
		t.Errorf("ServerName = %q", a.ServerName())
	}
	if a.ToolCount() != 2 {
		t.Errorf("ToolCount = %d", a.ToolCount())
	}
	if names := a.ToolNames(); len(names) != 2 {
		t.Errorf("ToolNames = %v", names)
	}
}

func TestExchangeCode_NilStateGuard(t *testing.T) {
	h := NewOAuthHandler("test-server", "https://example.com", nil)

	_, err := h.ExchangeCode(context.Background(), "some-code")
	if err == nil {
		t.Fatal("ExchangeCode should fail with nil state")
	}
}

func TestPollDeviceToken_NilStateGuard(t *testing.T) {
	h := NewOAuthHandler("test-server", "https://example.com", nil)

	_, err := h.PollDeviceToken(context.Background())
	if err == nil {
		t.Fatal("PollDeviceToken should fail with nil state")
	}
}

func TestExchangeCode_EmptyMetadataGuard(t *testing.T) {
	h := NewOAuthHandler("test-server", "https://example.com", nil)

	h.state = &oauthState{}
	_, err := h.ExchangeCode(context.Background(), "some-code")
	if err == nil {
		t.Fatal("ExchangeCode should fail with empty authorizationServerMeta")
	}
}

func TestProbeWellKnownHitAndMiss(t *testing.T) {

	var asServed bool
	mux := http.NewServeMux()
	asURL := ""
	mux.HandleFunc("/.well-known/oauth-protected-resource", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"authorization_servers": []string{asURL},
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	asURL = srv.URL + "/as-meta"

	h := NewOAuthHandler("probe-test", srv.URL, auth.DefaultStore())

	mux.HandleFunc("/as-meta", func(w http.ResponseWriter, r *http.Request) {
		asServed = true
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"issuer":                 srv.URL,
			"authorization_endpoint": srv.URL + "/authorize",
			"token_endpoint":         srv.URL + "/token",
		})
	})
	if !h.ProbeWellKnown(context.Background()) {
		t.Fatal("well-known hit must return true and complete discovery")
	}
	if !asServed {
		t.Fatal("authorization-server metadata must have been fetched")
	}

	anon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer anon.Close()
	h2 := NewOAuthHandler("anon-test", anon.URL, auth.DefaultStore())
	if h2.ProbeWellKnown(context.Background()) {
		t.Fatal("anonymous server (404) must miss the probe")
	}
}

func TestWaitForClientIDRespectsContextCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()

	h := NewOAuthHandler("cancel-test", srv.URL, auth.DefaultStore())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if err := h.waitForClientID(ctx, srv.URL, "client-x", "http://localhost:1/callback"); err == nil {
		t.Fatal("cancelled context must return an error")
	}
	if time.Since(start) > time.Second {
		t.Fatalf("cancelled context must return immediately, took %v", time.Since(start))
	}
}

func TestWaitForClientIDProbesImmediately(t *testing.T) {
	var probes int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&probes, 1)
		w.Header().Set("Location", "https://example.com/login")
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()

	h := NewOAuthHandler("probe-first", srv.URL, auth.DefaultStore())
	start := time.Now()
	if err := h.waitForClientID(context.Background(), srv.URL, "client-live", "http://localhost:1/callback"); err != nil {
		t.Fatalf("live client_id must pass: %v", err)
	}
	elapsed := time.Since(start)
	if elapsed > 500*time.Millisecond {
		t.Fatalf("first-probe success must return without any sleep, took %v", elapsed)
	}
	if n := atomic.LoadInt32(&probes); n != 1 {
		t.Fatalf("live client_id must succeed on the first probe, got %d probes", n)
	}
}
