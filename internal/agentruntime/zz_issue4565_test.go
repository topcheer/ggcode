//go:build goolm

package agentruntime

import (
	"runtime"
	"testing"
	"time"
)

// settledGoroutines waits (bounded) for goroutines still exiting after a
// Close to drain, so a baseline is never sampled while stragglers are alive.
func settledGoroutines() int {
	last := runtime.NumGoroutine()
	stable := 0
	for deadline := time.Now().Add(5 * time.Second); stable < 3 && time.Now().Before(deadline); {
		time.Sleep(50 * time.Millisecond)
		if n := runtime.NumGoroutine(); n == last {
			stable++
		} else {
			last, stable = n, 0
		}
	}
	return last
}

func TestIssue4565_CloseStopsProjectionBroker(t *testing.T) {
	h0 := NewTunnelHost()
	h0.Close()
	baseline := settledGoroutines()

	h := NewTunnelHost()
	h.Close()

	// Broker loops exit asynchronously after Close: poll (bounded) until the
	// count is back at the baseline instead of sampling once at 150ms, which
	// intermittently caught a straggler ("before=2 after=3").
	after := runtime.NumGoroutine()
	for deadline := time.Now().Add(5 * time.Second); after > baseline && time.Now().Before(deadline); {
		time.Sleep(50 * time.Millisecond)
		after = runtime.NumGoroutine()
	}
	if after > baseline {
		buf := make([]byte, 1<<16)
		n := runtime.Stack(buf, true)
		t.Fatalf("goroutines leaked after Close: before=%d after=%d\n%s", baseline, after, buf[:n])
	}
}

func TestIssue4565_UnstoppedBrokerKeepsLoops(t *testing.T) {
	h0 := NewTunnelHost()
	h0.Close()
	baseline := settledGoroutines()

	h := NewTunnelHost()
	defer h.Close()
	time.Sleep(150 * time.Millisecond)

	after := runtime.NumGoroutine()
	if after < baseline+1 {
		t.Fatalf("expected the live projection broker to hold its goroutines (before=%d after=%d); measurement is not sensitive", baseline, after)
	}
}

func TestIssue4565_CloseIdempotent(t *testing.T) {
	h := NewTunnelHost()
	h.Close()
	h.Close()
}
