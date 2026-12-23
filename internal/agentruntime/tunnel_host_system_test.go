package agentruntime

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// D4 (S4#54): a system line the TUI projects (share URL redacted, "/model
// switched") must reach the phone as a system_message frame through the same
// projection -> online broker path the other pushes take.
func TestTunnelHostPushesSystemMessageDataToOnlineBroker(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	host := NewTunnelHost()
	t.Cleanup(host.Close)
	host.BindSession(&session.Session{ID: "sess-system-row"}, nil)

	online := tunnel.NewBroker(nil)
	t.Cleanup(online.Stop)
	mobile := &recordingTransport{}
	online.SetP2PTransport(mobile)
	host.AttachOnlineBroker(online)

	host.PushSystemMessageData(tunnel.MessageData{Text: "Share URL: http://127.0.0.1:8090/?<redacted>", Kind: "system"})
	host.PushSystemMessageData(tunnel.MessageData{Text: "Switched model to glm-5", Kind: "system"})

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mobile.mu.Lock()
		n := len(mobile.sent)
		mobile.mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mobile.mu.Lock()
	sent := append([]tunnel.GatewayMessage(nil), mobile.sent...)
	mobile.mu.Unlock()
	if len(sent) != 2 {
		t.Fatalf("phone received %d frames, want 2 system messages: %v", len(sent), mobile.types())
	}
	want := []string{"Share URL: http://127.0.0.1:8090/?<redacted>", "Switched model to glm-5"}
	for i, msg := range sent {
		if msg.Type != tunnel.EventSystemMessage {
			t.Fatalf("frame %d type = %q, want %q", i, msg.Type, tunnel.EventSystemMessage)
		}
		var data tunnel.MessageData
		if err := json.Unmarshal(msg.Data, &data); err != nil {
			t.Fatalf("frame %d data: %v", i, err)
		}
		if data.Text != want[i] || data.Kind != "system" {
			t.Fatalf("frame %d = %+v, want text %q kind system", i, data, want[i])
		}
	}
}

// Without a projection session the push is a no-op rather than a panic.
func TestTunnelHostPushSystemMessageDataWithoutBrokerIsSafe(t *testing.T) {
	host := NewTunnelHost()
	t.Cleanup(host.Close)
	host.PushSystemMessageData(tunnel.MessageData{Text: "noop", Kind: "system"})
}
