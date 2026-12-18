package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

const geminiDiscoveryTestKey = "SECRET-API-KEY-ggcode-123"

// Gemini model discovery put the API key in the query string (?key=...) in
// addition to the header, so transport errors echoed it verbatim.
func TestGeminiDiscoverySendsKeyInHeaderOnly(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var mu sync.Mutex
	var sawQuery, sawHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sawQuery, sawHeader = r.URL.RawQuery, r.Header.Get("x-goog-api-key")
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-2.5-pro"}]}`))
	}))
	defer srv.Close()

	resolved := &config.ResolvedEndpoint{
		EndpointID: "gem", EndpointName: "Gemini", Protocol: "gemini",
		BaseURL: srv.URL, APIKey: geminiDiscoveryTestKey,
	}
	models, err := DiscoverModels(context.Background(), resolved)
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(models) != 1 || models[0] != "gemini-2.5-pro" {
		t.Fatalf("models = %v", models)
	}
	mu.Lock()
	defer mu.Unlock()
	if sawQuery != "pageSize=1000" {
		t.Fatalf("query = %q, want pageSize only (no key)", sawQuery)
	}
	if strings.Contains(sawQuery, geminiDiscoveryTestKey) {
		t.Fatal("API key leaked into the request query string")
	}
	if sawHeader != geminiDiscoveryTestKey {
		t.Fatalf("x-goog-api-key header = %q", sawHeader)
	}
}

func TestGeminiDiscoveryErrorsDoNotEchoKey(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	// gateway echoes the rejected key in the error body
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "API key not valid: "+geminiDiscoveryTestKey, http.StatusBadRequest)
	}))
	defer srv.Close()
	resolved := &config.ResolvedEndpoint{
		EndpointID: "gem", EndpointName: "Gemini", Protocol: "gemini",
		BaseURL: srv.URL, APIKey: geminiDiscoveryTestKey,
	}
	_, err := DiscoverModels(context.Background(), resolved)
	if err == nil {
		t.Fatal("expected the 400 to surface as an error")
	}
	if strings.Contains(err.Error(), geminiDiscoveryTestKey) {
		t.Fatalf("discovery error echoes the API key: %v", err)
	}
	if !strings.Contains(err.Error(), "status 400") {
		t.Fatalf("error lost its diagnostic value: %v", err)
	}

	// transport error against an unreachable endpoint (review repro)
	unreachable := &config.ResolvedEndpoint{
		EndpointID: "gem", EndpointName: "Gemini", Protocol: "gemini",
		BaseURL: "http://127.0.0.1:1", APIKey: geminiDiscoveryTestKey,
	}
	_, err = DiscoverModels(context.Background(), unreachable)
	if err == nil {
		t.Fatal("expected a transport error")
	}
	if strings.Contains(err.Error(), geminiDiscoveryTestKey) {
		t.Fatalf("transport error echoes the API key: %v", err)
	}
}
