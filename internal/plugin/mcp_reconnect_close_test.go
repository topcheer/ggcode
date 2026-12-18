package plugin

import (
	"context"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

// attemptReconnect dropped the crashed client's pointer without Close(): its
// transport, notification-dispatch and read goroutines stayed alive, one set
// per reconnect cycle. Close() is what stops them (Abort + notifStreamCancel);
// IsClosed() records that it ran. Run with -race.
func TestAttemptReconnectClosesOldClient(t *testing.T) {
	server := issue1285MockServer(t)
	p := NewMCPPlugin(config.MCPServerConfig{Name: "reconnect-http", Type: "http", URL: server.URL})
	if _, err := p.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	p.mu.RLock()
	old := p.client
	p.mu.RUnlock()
	if old == nil || old.IsClosed() {
		t.Fatal("precondition: a live client after Connect")
	}
	// let the notification / health goroutines spin up on the old client
	time.Sleep(50 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for i := 0; i < 3; i++ {
		if !p.attemptReconnect(ctx) {
			t.Fatalf("attempt %d: reconnect to the mock server must succeed", i)
		}
		if !old.IsClosed() {
			t.Fatalf("attempt %d: the replaced client was not closed - its goroutines leak", i)
		}
		p.mu.RLock()
		cur := p.client
		p.mu.RUnlock()
		if cur == nil || cur == old || cur.IsClosed() {
			t.Fatalf("attempt %d: plugin must hold a fresh live client", i)
		}
		old = cur
	}
	if old.IsClosed() {
		t.Fatal("the newest client must stay live")
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
}

// The old client is closed even when the reconnect itself fails.
func TestAttemptReconnectClosesOldClientOnFailure(t *testing.T) {
	server := issue1285MockServer(t)
	p := NewMCPPlugin(config.MCPServerConfig{Name: "reconnect-fail", Type: "http", URL: server.URL})
	if _, err := p.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	p.mu.RLock()
	old := p.client
	p.mu.RUnlock()
	// the server goes away: every reconnect attempt fails
	server.Close()

	if p.attemptReconnect(context.Background()) {
		t.Fatal("reconnect against a dead server must fail")
	}
	if !old.IsClosed() {
		t.Fatal("the crashed client must be closed even when the reconnect fails")
	}
	if p.Status() != MCPStatusFailed {
		t.Fatalf("status = %v, want failed", p.Status())
	}
}
