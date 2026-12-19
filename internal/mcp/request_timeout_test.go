package mcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

func TestMCPRequestTimeoutFromEnv(t *testing.T) {
	cases := []struct {
		name  string
		value string
		want  time.Duration
	}{
		{"unset", "", mcpRequestTimeoutDefault},
		{"seconds", "1", time.Second},
		{"raises default", "900", 900 * time.Second},
		{"zero keeps default", "0", mcpRequestTimeoutDefault},
		{"negative keeps default", "-5", mcpRequestTimeoutDefault},
		{"garbage keeps default", "10m", mcpRequestTimeoutDefault},
	}
	for _, tc := range cases {
		t.Setenv(mcpRequestTimeoutEnv, tc.value)
		if got := mcpRequestTimeoutFromEnv(); got != tc.want {
			t.Errorf("%s: %q -> %s, want %s", tc.name, tc.value, got, tc.want)
		}
	}

	t.Setenv(mcpRequestTimeoutEnv, "")
	client := NewClientFromConfig(config.MCPServerConfig{Name: "env-default", Type: "http", URL: "http://127.0.0.1:1"})
	if got := client.effectiveRequestTimeout(); got != mcpRequestTimeoutDefault {
		t.Fatalf("zero-value client must keep the %s default, got %s", mcpRequestTimeoutDefault, got)
	}
	t.Setenv(mcpRequestTimeoutEnv, "7")
	client = NewClientFromConfig(config.MCPServerConfig{Name: "env-7", Type: "http", URL: "http://127.0.0.1:1"})
	if got := client.effectiveRequestTimeout(); got != 7*time.Second {
		t.Fatalf("client must pick up %s=7, got %s", mcpRequestTimeoutEnv, got)
	}
	// A literal Client (tests, embedded use) still honours the field over the default.
	literal := &Client{name: "literal", requestTimeout: 3 * time.Second}
	if got := literal.effectiveRequestTimeout(); got != 3*time.Second {
		t.Fatalf("explicit requestTimeout must win, got %s", got)
	}
}

// The per-request deadline used to be a hardcoded 120s. A slow HTTP server now
// fails the call as soon as GGCODE_MCP_REQUEST_TIMEOUT_SECS elapses, and the
// timeout is just a failed request: the HTTP transport has no shared read
// loop to unblock, so the client must stay open.
func TestMCPRequestTimeoutSlowHTTPServerFailsFastAndKeepsClient(t *testing.T) {
	t.Setenv(mcpRequestTimeoutEnv, "1")
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, ".well-known") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	client := NewClientFromConfig(config.MCPServerConfig{Name: "slow", Type: "http", URL: srv.URL})
	t.Cleanup(func() { _ = client.Close() })
	if err := client.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	start := time.Now()
	_, err := client.Initialize(context.Background())
	elapsed := time.Since(start)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected a deadline exceeded error after 1s, got %v", err)
	}
	if elapsed > 10*time.Second {
		t.Fatalf("request returned after %s; the configured 1s deadline was not applied", elapsed)
	}
	if client.IsClosed() {
		t.Fatal("an HTTP request timeout must not tear the client down")
	}
}
