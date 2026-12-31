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
// it stays a pure NoPanic case.
func TestTunnelHostPushSystemMessageData(t *testing.T) {
	tests := []struct {
		name string
		fn   func(t *testing.T, name string)
	}{
		{name: "WithoutBrokerNoPanic", fn: func(t *testing.T, _ string) {
			host := NewTunnelHost()
			t.Cleanup(host.Close)
			host.PushSystemMessageData(tunnel.MessageData{Text: "noop", Kind: "system"})
			host.Close()
			host.PushSystemMessageData(tunnel.MessageData{Text: "after close", Kind: "system"})
		}},
		{name: "ToOnlineBroker", fn: func(t *testing.T, name string) {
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
				t.Fatalf("%s: phone received %d frames, want 2 system messages: %v", name, len(sent), mobile.types())
			}
			want := []string{"Share URL: http://127.0.0.1:8090/?<redacted>", "Switched model to glm-5"}
			for i, msg := range sent {
				if msg.Type != tunnel.EventSystemMessage {
					t.Errorf("%s: frame %d type = %q, want %q", name, i, msg.Type, tunnel.EventSystemMessage)
					continue
				}
				var data tunnel.MessageData
				if err := json.Unmarshal(msg.Data, &data); err != nil {
					t.Errorf("%s: frame %d data: %v", name, i, err)
					continue
				}
				if data.Text != want[i] || data.Kind != "system" {
					t.Errorf("%s: frame %d = %+v, want text %q kind system", name, i, data, want[i])
				}
			}
		}},
	}
	for _, tt := range tests {
		tt.fn(t, tt.name)
	}
}
