package main

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// statusTransport records what the phone would receive from the online share
// broker.
type statusTransport struct {
	mu     sync.Mutex
	sent   []tunnel.GatewayMessage
	onMsg  func([]byte)
	onDisc func()
}

func (s *statusTransport) Send(data []byte) error {
	var msg tunnel.GatewayMessage
	_ = json.Unmarshal(data, &msg)
	s.mu.Lock()
	s.sent = append(s.sent, msg)
	s.mu.Unlock()
	return nil
}
func (s *statusTransport) OnMessage(h func([]byte)) { s.onMsg = h }
func (s *statusTransport) OnDisconnect(h func())    { s.onDisc = h }
func (s *statusTransport) Close() error             { return nil }
func (s *statusTransport) IsConnected() bool        { return true }

func (s *statusTransport) statuses() []tunnel.StatusData {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []tunnel.StatusData
	for _, m := range s.sent {
		if m.Type != tunnel.EventStatus {
			continue
		}
		var st tunnel.StatusData
		if json.Unmarshal(m.Data, &st) == nil {
			out = append(out, st)
		}
	}
	return out
}

// tui2 never pushed a run status, so a connected phone sat on "ready" while
// the agent worked. The projection must follow the turn like the legacy TUI.
func TestTunnelRunStateReachesPhoneAsStatusEvents(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	host := agentruntime.NewTunnelHost()
	t.Cleanup(host.Close)
	host.BindSession(&session.Session{ID: "sess-run-state"}, nil)
	online := tunnel.NewBroker(nil)
	t.Cleanup(online.Stop)
	phone := &statusTransport{}
	online.SetP2PTransport(phone)
	host.AttachOnlineBroker(online)

	rs := &tunnelRunState{}
	rs.prompt(host)
	rs.event(host, provider.StreamEvent{Type: provider.StreamEventText, Text: "wor"})
	rs.event(host, provider.StreamEvent{Type: provider.StreamEventText, Text: "king"})
	rs.event(host, provider.StreamEvent{Type: provider.StreamEventToolCallDone})
	rs.event(host, provider.StreamEvent{Type: provider.StreamEventDone})
	rs.event(host, provider.StreamEvent{Type: provider.StreamEventError, Error: errors.New("boom")})
	rs.idle(host, "done")

	want := []tunnel.StatusData{
		{Status: tunnel.StatusBusy},
		{Status: tunnel.StatusIdle, Message: "done"},
		{Status: tunnel.StatusIdle, Message: "error"},
		{Status: tunnel.StatusIdle, Message: "done"},
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got := phone.statuses(); len(got) >= len(want) {
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("status %d = %+v, want %+v (all: %+v)", i, got[i], want[i], got)
				}
			}
			if len(got) != len(want) {
				t.Fatalf("consecutive duplicate statuses must be suppressed, got %+v", got)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("phone did not receive the run status, got %+v", phone.statuses())
}

func TestTunnelRunStateWithoutHostIsSafe(t *testing.T) {
	rs := &tunnelRunState{}
	rs.prompt(nil)
	rs.event(nil, provider.StreamEvent{Type: provider.StreamEventDone})
	rs.idle(nil, "done")
	rs.push(nil, tunnel.StatusBusy, "")
	if rs.status != "" {
		t.Fatalf("nil host must not record state, got %+v", rs)
	}
}

func TestTunnelRunStateSnapshotAndErrorCompletion(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	host := agentruntime.NewTunnelHost()
	t.Cleanup(host.Close)
	host.BindSession(&session.Session{ID: "sess-snapshot"}, nil)
	online := tunnel.NewBroker(nil)
	t.Cleanup(online.Stop)
	phone := &statusTransport{}
	online.SetP2PTransport(phone)
	host.AttachOnlineBroker(online)

	rs := &tunnelRunState{}
	if got := rs.snapshot(); got.Status != tunnel.StatusIdle || got.Message != "ready" {
		t.Fatalf("initial snapshot = %+v, want idle/ready", got)
	}
	rs.prompt(host)
	if got := rs.snapshot(); got.Status != tunnel.StatusBusy {
		t.Fatalf("busy snapshot = %+v, want busy", got)
	}
	rs.event(host, provider.StreamEvent{Type: provider.StreamEventError, Error: errors.New("boom")})
	rs.complete(host)
	if got := rs.snapshot(); got.Status != tunnel.StatusIdle || got.Message != "error" {
		t.Fatalf("completion overwrote error status: %+v", got)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		statuses := phone.statuses()
		if len(statuses) >= 2 {
			if statuses[len(statuses)-1].Message != "error" {
				t.Fatalf("phone final status = %+v, want error", statuses[len(statuses)-1])
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("phone did not receive statuses, got %+v", phone.statuses())
}
