package agentruntime

import (
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// recordingTransport stands in for the mobile's DataChannel on the online
// share broker and keeps every frame the host sent.
type recordingTransport struct {
	mu     sync.Mutex
	sent   []tunnel.GatewayMessage
	onMsg  func([]byte)
	onDisc func()
}

func (r *recordingTransport) Send(data []byte) error {
	var msg tunnel.GatewayMessage
	_ = json.Unmarshal(data, &msg)
	r.mu.Lock()
	r.sent = append(r.sent, msg)
	r.mu.Unlock()
	return nil
}
func (r *recordingTransport) OnMessage(h func([]byte)) { r.onMsg = h }
func (r *recordingTransport) OnDisconnect(h func())    { r.onDisc = h }
func (r *recordingTransport) Close() error             { return nil }
func (r *recordingTransport) IsConnected() bool        { return true }

func (r *recordingTransport) types() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.sent))
	for _, m := range r.sent {
		out = append(out, m.Type)
	}
	return out
}

func (r *recordingTransport) has(typ string) bool {
	for _, t := range r.types() {
		if t == typ {
			return true
		}
	}
	return false
}

// The mobile share is fed by TunnelHost pushes: the projection broker records
// every event and the online share broker republishes it to the relay/P2P
// transport. This is the path a tui2 or legacy TUI stream goes down; if any
// link drops, the phone shows "connected" but never receives a message.
func TestTunnelHostPushesReachOnlineBroker(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	host := NewTunnelHost()
	t.Cleanup(host.Close)
	ses := &session.Session{ID: "sess-online-fanout"}
	host.BindSession(ses, nil)

	online := tunnel.NewBroker(nil)
	t.Cleanup(online.Stop)
	mobile := &recordingTransport{}
	online.SetP2PTransport(mobile)
	host.AttachOnlineBroker(online)

	host.PushUserMessage("hi from the terminal")
	host.PushStreamEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "hello "})
	host.PushStreamEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "mobile"})
	host.PushStreamEvent(provider.StreamEvent{Type: provider.StreamEventReasoning, Text: "thinking about it"})
	host.PushStreamEvent(provider.StreamEvent{
		Type: provider.StreamEventToolCallDone,
		Tool: provider.ToolCallDelta{ID: "tc-1", Name: "read_file", Arguments: json.RawMessage(`{"path":"a.go"}`)},
	})
	host.PushStreamEvent(provider.StreamEvent{Type: provider.StreamEventDone})
	host.PushStatus(tunnel.StatusBusy, "")
	host.PushStatus(tunnel.StatusIdle, "done")

	deadline := time.Now().Add(5 * time.Second)
	want := map[string]bool{
		tunnel.EventUserMessage: false,
		tunnel.EventText:        false,
		tunnel.EventReasoning:   false,
		tunnel.EventToolCall:    false,
		tunnel.EventStatus:      false,
		tunnel.EventTextDone:    false,
	}
	for time.Now().Before(deadline) {
		types := map[string]bool{}
		for _, typ := range mobile.types() {
			types[typ] = true
		}
		missing := 0
		for typ := range want {
			if !types[typ] {
				missing++
			}
		}
		if missing == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("online broker did not receive every push kind; sent=%v", mobile.types())
}

func TestTunnelHostPushWithoutOnlineBrokerIsSafe(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	host := NewTunnelHost()
	t.Cleanup(host.Close)
	host.PushStreamEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "nobody is listening"})
	host.PushUserMessage("still fine")
	host.PushStatus(tunnel.StatusBusy, "")
	if host.OnlineBroker() != nil {
		t.Fatal("no share was started, the online broker must stay unset")
	}
}

// A session switch while sharing must move the online broker to the new
// session (BindSession only moves the projection). Otherwise the phone keeps
// the old session id and none of the new session's events apply to it.
func TestPrepareOnlineShareFollowsSessionSwitch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	host := NewTunnelHost()
	t.Cleanup(host.Close)
	first := &session.Session{ID: "sess-first", Title: "first"}
	host.BindSession(first, nil)

	online := tunnel.NewBroker(nil)
	t.Cleanup(online.Stop)
	mobile := &recordingTransport{}
	online.SetP2PTransport(mobile)
	host.AttachOnlineBroker(online)
	host.PrepareOnlineShare(online)
	if got := online.SessionID(); got != "sess-first" {
		t.Fatalf("online broker bound to %q, want sess-first", got)
	}

	second := &session.Session{ID: "sess-second", Title: "second"}
	host.BindSession(second, nil)
	if got := online.SessionID(); got != "sess-first" {
		t.Fatalf("BindSession must not move the online broker, got %q", got)
	}
	host.PushUserMessage("belongs to the second session")
	host.PrepareOnlineShare(online)
	if got := online.SessionID(); got != "sess-second" {
		t.Fatalf("online broker still bound to %q after PrepareOnlineShare, want sess-second", got)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mobile.mu.Lock()
		replayed, tagged := false, false
		for _, m := range mobile.sent {
			// PrepareOnlineShare replays the new session's snapshot (session_info)
			// to the room; the active_session announce itself travels on the relay
			// session, which this harness does not have.
			if m.Type == tunnel.EventSessionInfo && m.SessionID == "sess-second" {
				replayed = true
			}
			if m.Type == tunnel.EventUserMessage && m.SessionID == "sess-second" {
				tagged = true
			}
		}
		mobile.mu.Unlock()
		if replayed && tagged {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the phone was not moved to the second session; sent=%v", mobile.types())
}
