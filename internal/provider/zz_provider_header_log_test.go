package provider

import (
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/sashabaranov/go-openai"

	"github.com/topcheer/ggcode/internal/debug"
)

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
