package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/webui"
)

// queueMirrorShell is fakeWebUIShell plus a controllable prompt queue: the
// snapshot the browser fetches and the sink wireOpenTUIWebUI installs (D4,
// S3#54 S4#48 S6#50).
type queueMirrorShell struct {
	fakeWebUIShell
	mu    sync.Mutex
	sink  func(event, text string, count int)
	items []string
}

func (s *queueMirrorShell) SetQueueEventSink(fn func(event, text string, count int)) {
	s.mu.Lock()
	s.sink = fn
	s.mu.Unlock()
}

func (s *queueMirrorShell) QueueSnapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.items...)
}

// emit announces a mutation the way Shell.emitQueueEvent does: the sink with
// the event, the display text and the current queue length.
func (s *queueMirrorShell) emit(event, text string) {
	s.mu.Lock()
	fn := s.sink
	n := len(s.items)
	s.mu.Unlock()
	if fn == nil {
		return
	}
	fn(event, text, n)
}

// TestWireOpenTUIWebUIMirrorsShellQueue runs the real wiring against a real
// webui.Server: the browser's queue snapshot endpoint and its live event
// stream must both be fed by the shell.
func TestWireOpenTUIWebUIMirrorsShellQueue(t *testing.T) {
	srv := webui.NewServer(config.DefaultConfig())
	addr, err := srv.Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("webui start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	sh := &queueMirrorShell{items: []string{"first queued", "second queued"}}
	if bridge := wireOpenTUIWebUI(srv, sh, fakeWebUIAgent{}, tui2RuntimeDeps{}, config.DefaultConfig(), nil, nil); bridge == nil {
		t.Fatal("WebUI chat bridge was not installed")
	}
	token := srv.Token()

	// GET /api/chat/queue answers with the shell's visible items.
	req, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/api/chat/queue", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/chat/queue: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/chat/queue status = %d, want 200", resp.StatusCode)
	}
	var body struct {
		Items []string `json:"items"`
		Count int      `json:"count"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode queue snapshot: %v", err)
	}
	if body.Count != 2 || !slices.Equal(body.Items, []string{"first queued", "second queued"}) {
		t.Fatalf("queue snapshot = %+v, want the shell's two items", body)
	}

	// A connected browser receives the connect-time snapshot and then the
	// shell's mutation events, each carrying a fresh snapshot.
	ws, _, err := websocket.DefaultDialer.Dial("ws://"+addr+"/api/chat/ws?token="+token, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer ws.Close()
	readQueueFrame := func(what string) map[string]any {
		t.Helper()
		var frame map[string]any
		if err := ws.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatalf("set read deadline: %v", err)
		}
		if err := ws.ReadJSON(&frame); err != nil {
			t.Fatalf("read %s frame: %v", what, err)
		}
		return frame
	}
	frame := readQueueFrame("connect")
	if frame["type"] != "queue" || frame["event"] != "list" {
		t.Fatalf("connect frame = %v, want the queue list snapshot", frame)
	}

	sh.mu.Lock()
	sh.items = append(sh.items, "third queued")
	sh.mu.Unlock()
	sh.emit("append", "third queued")
	frame = readQueueFrame("append")
	if frame["type"] != "queue" || frame["event"] != "append" || frame["text"] != "third queued" {
		t.Fatalf("append frame = %v, want event=append text=third queued", frame)
	}
	items, _ := frame["items"].([]any)
	if len(items) != 3 || items[2] != "third queued" || frame["count"] != float64(3) {
		t.Fatalf("append frame snapshot = %v (count %v), want the shell's three items", items, frame["count"])
	}

	// A clear drops the bar: the next frame carries an empty snapshot.
	sh.mu.Lock()
	sh.items = nil
	sh.mu.Unlock()
	sh.emit("clear", "")
	frame = readQueueFrame("clear")
	items, _ = frame["items"].([]any)
	if frame["event"] != "clear" || len(items) != 0 || frame["count"] != float64(0) {
		t.Fatalf("clear frame = %v (items %v), want an empty snapshot", frame, items)
	}
}
