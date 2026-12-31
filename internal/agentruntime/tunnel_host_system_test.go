package agentruntime

import (
	"encoding/json"
	"testing"

	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// D4 (S4#54): a system line the TUI projects (share URL redacted, "/model
// switched") must reach the phone as a system_message frame through the same
// projection -> online broker path the other pushes take. The push must also
// be harmless when there is no broker to carry it (no session bound, or after
// Close nils the projection broker) -- that path has no observable effect, so
// it stays a pure NoPanic subtest.
func TestTunnelHostPushSystemMessageData(t *testing.T) {
	t.Run("WithoutBrokerNoPanic", func(t *testing.T) {
		host := NewTunnelHost()
		t.Cleanup(host.Close)
		host.PushSystemMessageData(tunnel.MessageData{Text: "noop", Kind: "system"})
		host.Close()
		host.PushSystemMessageData(tunnel.MessageData{Text: "after close", Kind: "system"})
	})

	t.Run("ToOnlineBroker", func(t *testing.T) {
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

		sent := waitRecordingFrames(t, mobile, 2)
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
	})
}
