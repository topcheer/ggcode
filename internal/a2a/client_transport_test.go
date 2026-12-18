package a2a

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"
)

// settle returns the goroutine count after letting pending cleanup run.
func settleGoroutines() int {
	runtime.GC()
	time.Sleep(200 * time.Millisecond)
	return runtime.NumGoroutine()
}

// Every NewClient used to build its own http.Transport (and never closed it):
// a2a_remote creates one client per tool call, so each call left an idle
// connection plus its readLoop/writeLoop goroutines behind for the life of
// the daemon. Clients now share one transport, so repeated one-shot clients
// must not grow the goroutine count.
func TestNewClientDoesNotLeakTransportPerCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"id":"t1","status":{"state":"completed"}}}`))
	}))
	defer srv.Close()

	// Warm up: the first request dials, later ones reuse the pooled conn.
	if _, err := NewClient(srv.URL, "k").SendMessage(context.Background(), "full-task", "x"); err != nil {
		t.Fatalf("warm-up call: %v", err)
	}
	before := settleGoroutines()

	const calls = 40
	for i := 0; i < calls; i++ {
		if _, err := NewClient(srv.URL, "k").SendMessage(context.Background(), "full-task", "x"); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	after := settleGoroutines()
	t.Logf("goroutines before=%d after=%d growth=%d for %d one-shot clients", before, after, after-before, calls)

	// The leak added ~3 goroutines per call (~120 for 40 calls); anything
	// close to per-call growth means a transport is still being built per
	// NewClient. Small fluctuations (GC workers, httptest internals) are
	// expected, so the bar is well below one goroutine per call.
	if growth := after - before; growth >= calls/4 {
		t.Fatalf("goroutine growth %d over %d one-shot clients: per-client transports are still being created", growth, calls)
	}
}

// The http.Client stays per instance (CheckRedirect is instance state), but
// the transport - the part that owns connections and goroutines - is shared.
func TestNewClientSharesTransport(t *testing.T) {
	a := NewClient("http://127.0.0.1:1", "k1")
	b := NewClient("http://127.0.0.1:2", "k2")
	if a.httpClient == b.httpClient {
		t.Fatal("http.Client must stay per Client instance: CheckRedirect is instance state")
	}
	if a.httpClient.Transport != b.httpClient.Transport {
		t.Fatalf("clients do not share the transport: %T != %T", a.httpClient.Transport, b.httpClient.Transport)
	}
	tr, ok := a.httpClient.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("shared transport is %T, want *http.Transport", a.httpClient.Transport)
	}
	if tr.IdleConnTimeout <= 0 {
		t.Fatalf("shared transport IdleConnTimeout = %v, want > 0 so pooled conns are released", tr.IdleConnTimeout)
	}
	if tr.ResponseHeaderTimeout != 15*time.Minute {
		t.Fatalf("shared transport ResponseHeaderTimeout = %v, want the previous 15m semantics", tr.ResponseHeaderTimeout)
	}
	if a.httpClient.Timeout != 0 {
		t.Fatalf("http.Client.Timeout = %v, want 0 (response header timeout governs)", a.httpClient.Timeout)
	}
}
