package wailskit

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/plugin"
	"github.com/topcheer/ggcode/internal/tool"
)

// oauthRequiredTestServer stands up the minimum MCP + OAuth metadata surface
// for a real connect attempt to end in "OAuth required": the MCP endpoint
// answers 401 with resource_metadata, the protected-resource document points
// at the same host as the authorization server, and DCR is supported.
func oauthRequiredTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+srv.URL+`/.well-known/oauth-protected-resource"`)
		w.WriteHeader(http.StatusUnauthorized)
	})
	mux.HandleFunc("/.well-known/oauth-protected-resource", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"resource":              srv.URL + "/mcp",
			"authorization_servers": []string{srv.URL},
			"scopes_supported":      []string{"mcp"},
		})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"issuer":                 srv.URL,
			"authorization_endpoint": srv.URL + "/authorize",
			"token_endpoint":         srv.URL + "/token",
			"registration_endpoint":  srv.URL + "/register",
		})
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, map[string]any{"client_id": "test-client"})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// CompleteMCPOAuth used to call ShutdownCallbackServer only after a successful
// token exchange. When WaitForCallback timed out (the user never completed the
// browser login) the loopback listener stayed bound until process exit.
func TestCompleteMCPOAuthTimeoutReleasesCallbackPort(t *testing.T) {
	srv := oauthRequiredTestServer(t)
	mgr := plugin.NewMCPManager([]config.MCPServerConfig{{Name: "cb-close", Type: "http", URL: srv.URL + "/mcp"}}, tool.NewRegistry(), "")
	mgr.ConnectAll(context.Background())
	if mgr.PendingOAuthByName("cb-close") == nil {
		t.Fatal("precondition: server must be parked as OAuth-required")
	}

	b := &ChatBridge{mcpManager: mgr}
	res, err := b.StartMCPOAuth(context.Background(), "cb-close", nil)
	if err != nil {
		t.Fatalf("StartMCPOAuth: %v", err)
	}
	authURL, err := url.Parse(res.AuthorizeURL)
	if err != nil {
		t.Fatalf("authorize url %q: %v", res.AuthorizeURL, err)
	}
	redirect, err := url.Parse(authURL.Query().Get("redirect_uri"))
	if err != nil {
		t.Fatalf("redirect_uri %q: %v", authURL.Query().Get("redirect_uri"), err)
	}
	port, err := strconv.Atoi(redirect.Port())
	if err != nil || port == 0 {
		t.Fatalf("expected loopback callback port in redirect_uri %q", redirect)
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	if ln, err := net.Listen("tcp", addr); err == nil {
		ln.Close()
		t.Fatalf("precondition: %s must be bound by the callback server", addr)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := b.CompleteMCPOAuth(ctx, "cb-close"); err == nil {
		t.Fatal("precondition: CompleteMCPOAuth must fail when the callback never arrives")
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("%s must be reusable right after the failed CompleteMCPOAuth: %v", addr, err)
	}
	ln.Close()
}
