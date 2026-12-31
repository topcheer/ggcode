// provider regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package provider

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sashabaranov/go-openai"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
)

// ---- from zz_2572_2574_test.go ----

func TestIssue2572_ProviderIsLocalBaseURLIPv6(t *testing.T) {
	local := []string{
		"http://[::1]:11434",
		"http://[::1]",
		"[::1]",
		"http://::1:11434",
		"http://localhost:11434",
		"http://127.0.0.1:11434",
	}
	for _, u := range local {
		if !isLocalBaseURL(u) {
			t.Errorf("want local, got remote: %q", u)
		}
	}
	for _, u := range []string{"http://api.ollama.com", "http://[2001:db8::1]:8080", "https://example.com"} {
		if isLocalBaseURL(u) {
			t.Errorf("want remote, got local: %q", u)
		}
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type countingBody struct {
	io.ReadCloser
	closed chan int
}

func (b *countingBody) Close() error {
	select {
	case b.closed <- 1:
	default:
	}
	return b.ReadCloser.Close()
}

func TestIssue2574_PaginationClosesLastBody(t *testing.T) {
	const pageSize = 2
	page := 0
	closed := make(chan int, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := page
		page++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if cur == 0 {
			_, _ = w.Write([]byte(`{"models":[{"name":"m1"},{"name":"m2"}],"nextPageToken":"tok1"}`))
			return
		}
		_, _ = w.Write([]byte(`{"models":[{"name":"m3"}]}`))
	}))
	defer srv.Close()

	resolved := &config.ResolvedEndpoint{Protocol: "gemini", APIKey: "k", BaseURL: srv.URL}
	client := &http.Client{Timeout: 5 * time.Second, Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		resp, err := http.DefaultTransport.RoundTrip(r)
		if err == nil {
			resp.Body = &countingBody{ReadCloser: resp.Body, closed: closed}
		}
		return resp, err
	})}
	_, _ = discoverModelsFromURL(context.Background(), client, srv.URL, resolved)

	deadline := time.After(2 * time.Second)
	got := 0
	for got < 2 {
		select {
		case <-closed:
			got++
		case <-deadline:
			t.Fatalf("closed bodies = %d, want 2", got)
		}
	}
}

// ---- from zz_provider_header_log_test.go ----

func TestHeaderNamesListsKeysOnly(t *testing.T) {
	h := http.Header{
		"User-Agent": {"ggcode/dev"},
		"Api-Key":    {"sk-secret-key"},
		"X-Trace":    {"1"},
	}
	got := strings.Join(headerNames(h), " ")
	if want := "Api-Key User-Agent X-Trace"; got != want {
		t.Fatalf("headerNames = %q, want %q", got, want)
	}
	if strings.Contains(got, "sk-secret-key") || strings.Contains(got, "ggcode/dev") {
		t.Fatalf("headerNames gave values away: %q", got)
	}
	if got := headerNames(nil); len(got) != 0 {
		t.Fatalf("headerNames(nil) = %v, want nothing", got)
	}
}

// The log line written when a provider is built lists what it sends, and names
// the headers only: an endpoint's key travels in one.
func TestProviderCreationLogNamesNoCredential(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	debug.SetLiveSink(func(_ string, msg string) {
		mu.Lock()
		lines = append(lines, msg)
		mu.Unlock()
	})
	t.Cleanup(func() { debug.SetLiveSink(nil) })

	const key = "sk-secret-key-7f3a"
	cfg := openai.DefaultConfig(key)
	cfg.BaseURL = "https://xiaomimimo.com/v1" // its key goes out in the api-key header
	NewOpenAIProviderWithConfig(cfg, key, "mimo-v2", 64, "openai")

	mu.Lock()
	defer mu.Unlock()
	var creation []string
	for _, line := range lines {
		if strings.Contains(line, "OpenAIProvider created") {
			creation = append(creation, line)
		}
	}
	if len(creation) != 1 {
		t.Fatalf("the provider's creation was logged %d time(s), want once", len(creation))
	}
	if strings.Contains(creation[0], key) {
		t.Fatalf("the api key reached the log: %s", creation[0])
	}
	if !strings.Contains(creation[0], "Api-Key") || !strings.Contains(creation[0], "ua=") {
		t.Fatalf("the log no longer tells what is sent: %s", creation[0])
	}
}
