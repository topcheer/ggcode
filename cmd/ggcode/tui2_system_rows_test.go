package main

import (
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/tunnel"
	"github.com/topcheer/go-opentui/opentui"
)

// recordingPhoneTransport stands in for the phone's DataChannel on the online
// share broker and keeps every frame the host sent.
type recordingPhoneTransport struct {
	mu   sync.Mutex
	sent []tunnel.GatewayMessage
}

func (r *recordingPhoneTransport) Send(data []byte) error {
	var msg tunnel.GatewayMessage
	_ = json.Unmarshal(data, &msg)
	r.mu.Lock()
	r.sent = append(r.sent, msg)
	r.mu.Unlock()
	return nil
}
func (r *recordingPhoneTransport) OnMessage(func([]byte)) {}
func (r *recordingPhoneTransport) OnDisconnect(func())    {}
func (r *recordingPhoneTransport) Close() error           { return nil }
func (r *recordingPhoneTransport) IsConnected() bool      { return true }

func (r *recordingPhoneTransport) frames() []tunnel.GatewayMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]tunnel.GatewayMessage(nil), r.sent...)
}

// TestWireOpenTUISystemRowsReachesPhone runs the real wiring end to end: a
// transcript system row appended to a real shell is redacted by the shell and
// delivered by the tunnel host as a system_message frame to the phone
// (D4, S4#54). A toast-only notice projected beside its toast takes the same
// path without a transcript row.
func TestWireOpenTUISystemRowsReachesPhone(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	host := agentruntime.NewTunnelHost()
	t.Cleanup(host.Close)
	host.BindSession(&session.Session{ID: "sess-system-rows"}, nil)
	online := tunnel.NewBroker(nil)
	t.Cleanup(online.Stop)
	phone := &recordingPhoneTransport{}
	online.SetP2PTransport(phone)
	host.AttachOnlineBroker(online)

	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	sim.SetSize(100, 30)
	t.Cleanup(sim.Fini)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := tui2.New(tui2.Options{App: app, SessionName: "system-rows"})
	wireOpenTUISystemRows(sh, host)

	sh.AppendSystemNote("Share URL: http://127.0.0.1:8090/?auth_ticket=SECRET&kx_pub=PUB")
	sh.ProjectSystemLine("Switched model to glm-5")

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(phone.frames()) >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	frames := phone.frames()
	if len(frames) != 2 {
		t.Fatalf("phone received %d frames, want 2: %+v", len(frames), frames)
	}
	want := []string{"Share URL: http://127.0.0.1:8090/?<redacted>", "Switched model to glm-5"}
	for i, frame := range frames {
		if frame.Type != tunnel.EventSystemMessage {
			t.Fatalf("frame %d type = %q, want %q", i, frame.Type, tunnel.EventSystemMessage)
		}
		var data tunnel.MessageData
		if err := json.Unmarshal(frame.Data, &data); err != nil {
			t.Fatalf("frame %d data: %v", i, err)
		}
		if data.Text != want[i] || data.Kind != "system" {
			t.Fatalf("frame %d = %+v, want text %q kind system", i, data, want[i])
		}
	}
}

// Without a host (TUI-only session) the wiring must leave the shell's sink
// exactly as it was, and with a nil shell there is nothing to wire: both are
// silent no-ops - nothing to send, nothing to panic on.
func TestWireOpenTUISystemRowsNilArgsAreNoop(t *testing.T) {
	tests := []struct {
		name string
		fn   func(t *testing.T, name string)
	}{
		{name: "NilHostKeepsExistingSink", fn: func(t *testing.T, name string) {
			app := opentui.New(opentui.Options{})
			sh := tui2.New(tui2.Options{App: app, SessionName: "system-rows-noop"})
			var mu sync.Mutex
			var got []string
			sh.SetSystemRowSink(func(text string) {
				mu.Lock()
				got = append(got, text)
				mu.Unlock()
			})

			wireOpenTUISystemRows(sh, nil)
			sh.ProjectSystemLine("Switched model to glm-5")
			sh.AppendSystemNote("plain row")

			mu.Lock()
			defer mu.Unlock()
			want := []string{"Switched model to glm-5", "plain row"}
			if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
				t.Fatalf("%s: sink calls with a nil host = %q, want the pre-existing sink untouched and still fed: %q", name, got, want)
			}
		}},
		{name: "NilShellNoPanic", fn: func(t *testing.T, _ string) {
			host := agentruntime.NewTunnelHost()
			t.Cleanup(host.Close)

			wireOpenTUISystemRows(nil, host)
		}},
	}
	for _, tt := range tests {
		tt.fn(t, tt.name)
	}
}
