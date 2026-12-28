package webui

// Room view audit 2026-12-28: a slash typed in a browser's Room composer is
// a command for the host, never a prompt for the Room host LLM. With the
// host's runner installed the room_post action runs it and only acks (no
// room_post of the slash); a failing command answers with an error frame; an
// addressed slash stays a message for that agent; without a runner the text
// is posted as before.

import (
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

func TestE2EFleetRoomPostSlashRunsTheCommand(t *testing.T) {
	s := NewServer(config.DefaultConfig())
	s.SetChatBridge(&mockChatBridge{})
	f := newFleetForWebUITest(t)
	s.SetFleetSource(f)
	f.SetEventSink(s.EmitFleetEvent)
	var mu sync.Mutex
	var ran []string
	s.SetFleetCommandFn(func(text string) error {
		mu.Lock()
		ran = append(ran, text)
		mu.Unlock()
		if text == "/fails" {
			return errCommandFailed
		}
		return nil
	})
	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	ws := dialFleetWS(t, srv, s, "")
	defer ws.Close()
	expectFrame(t, ws, "queue")
	drainFleetReplay(t, ws)

	// A slash: the runner gets it, the browser gets only the ack; the Room
	// log stays empty of the command text.
	writeWS(t, ws, map[string]interface{}{"type": "room_post", "text": "/webui"})
	frames := readFleetFrames(t, ws, 1)
	assertFrameIn(t, frames, "fleet_ack", func(fr map[string]interface{}) bool { return fr["action"] == "room_post" })
	mu.Lock()
	got := append([]string(nil), ran...)
	mu.Unlock()
	if len(got) != 1 || got[0] != "/webui" {
		t.Fatalf("the host runner got %v, want [/webui]", got)
	}
	if msgs := f.Room().Messages(); len(msgs) != 0 {
		t.Fatalf("a slash must not be posted to the Room, got %+v", msgs)
	}

	// A failing command answers with an error frame, nothing posted.
	writeWS(t, ws, map[string]interface{}{"type": "room_post", "text": "/fails"})
	errFrame := expectFrame(t, ws, "error")
	if e, _ := errFrame["error"].(string); !strings.Contains(e, "nope") || errFrame["action"] != "room_post" {
		t.Fatalf("error frame = %v", errFrame)
	}
	if msgs := f.Room().Messages(); len(msgs) != 0 {
		t.Fatalf("a failing slash must not be posted either, got %+v", msgs)
	}

	// Addressed to an agent: a message for it, as before.
	writeWS(t, ws, map[string]interface{}{"type": "room_post", "text": "/review please", "agent": "alice"})
	frames = framesSatisfying(t, ws,
		func(fr map[string]interface{}) bool { return fr["type"] == wsFleetAck && cursorIs(fr, 1) },
		func(fr map[string]interface{}) bool {
			return fr["type"] == "room_post" && fr["text"] == "@alice /review please"
		},
	)
	assertFrameIn(t, frames, "room_post", func(fr map[string]interface{}) bool { return fr["text"] == "@alice /review please" })
}

// Without a runner the slash is posted as text - a host without the command
// set keeps the old behaviour.
func TestE2EFleetRoomPostSlashWithoutRunnerIsPosted(t *testing.T) {
	s := NewServer(config.DefaultConfig())
	s.SetChatBridge(&mockChatBridge{})
	f := newFleetForWebUITest(t)
	s.SetFleetSource(f)
	f.SetEventSink(s.EmitFleetEvent)
	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	ws := dialFleetWS(t, srv, s, "")
	defer ws.Close()
	expectFrame(t, ws, "queue")
	drainFleetReplay(t, ws)
	writeWS(t, ws, map[string]interface{}{"type": "room_post", "text": "/legacy"})
	frames := readFleetFrames(t, ws, 2)
	assertFrameIn(t, frames, "room_post", func(fr map[string]interface{}) bool { return fr["text"] == "/legacy" })
	if len(f.Room().Messages()) != 1 {
		t.Fatalf("without a runner the slash is a post, got %d", len(f.Room().Messages()))
	}
}

var errCommandFailed = &commandError{"nope"}

type commandError struct{ msg string }

func (e *commandError) Error() string { return e.msg }
