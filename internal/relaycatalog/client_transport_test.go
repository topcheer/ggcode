package relaycatalog

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"
)

// Resolve used to build a new http.Client (and a new http.Transport with
// IdleConnTimeout=0) per call, so every model lookup left an idle connection
// plus its readLoop/writeLoop goroutines behind for the life of the process.
// The client is now package-level and shared.
func TestResolveDoesNotLeakTransportPerCall(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"found":true,"context_window":200000}`))
	}))
	defer server.Close()

	if _, err := Resolve(context.Background(), server.URL, "zai", "glm-5-turbo"); err != nil {
		t.Fatalf("warm-up resolve: %v", err)
	}
	runtime.GC()
	time.Sleep(200 * time.Millisecond)
	before := runtime.NumGoroutine()

	const calls = 40
	for i := 0; i < calls; i++ {
		if _, err := Resolve(context.Background(), server.URL, "zai", "glm-5-turbo"); err != nil {
			t.Fatalf("resolve %d: %v", i, err)
		}
	}
	runtime.GC()
	time.Sleep(200 * time.Millisecond)
	after := runtime.NumGoroutine()
	t.Logf("goroutines before=%d after=%d growth=%d for %d resolves", before, after, after-before, calls)

	if growth := after - before; growth >= calls/4 {
		t.Fatalf("goroutine growth %d over %d resolves: a transport is still built per call", growth, calls)
	}
}

func TestResolveHTTPClientReleasesIdleConns(t *testing.T) {
	tr, ok := resolveHTTPClient.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("resolve transport is %T, want *http.Transport", resolveHTTPClient.Transport)
	}
	if tr.IdleConnTimeout <= 0 {
		t.Fatalf("IdleConnTimeout = %v, want > 0 so pooled connections are released", tr.IdleConnTimeout)
	}
	if resolveHTTPClient.Timeout != defaultResolveTimeout {
		t.Fatalf("client Timeout = %v, want the existing %v overall timeout", resolveHTTPClient.Timeout, defaultResolveTimeout)
	}
}
