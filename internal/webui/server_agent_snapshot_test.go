package webui

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/topcheer/ggcode/internal/config"
)

// 钉测(5b2b):连接时 agent 快照 → 现有 subagent_delta/done 契约的映射面。
// 活跃记录发 kind=text 的状态行 delta,终态(done/failed/cancelled)发 done;
// 无 id 的记录跳过。
func TestAgentSnapshotFrames(t *testing.T) {
	frames := agentSnapshotFrames([]AgentSnapshot{
		{ID: "sa-live", Name: "explorer", Kind: "subagent", TeamID: "t1", Status: "working"},
		{ID: "sa-done", Name: "writer", Status: "done", Result: "report", Done: true},
		{ID: "sa-fail", Name: "runner", Status: "failed", Result: "boom", IsError: true},
		{ID: "sa-cancel", Name: "stopper", Status: "cancelled"},
		{ID: "   ", Name: "no-id"},
		{ID: "sa-blank", Status: ""},
	})
	if len(frames) != 5 {
		t.Fatalf("frames = %d, want 5 (one per identified record): %v", len(frames), frames)
	}

	live := frames[0]
	if live["type"] != "subagent_delta" || live["id"] != "sa-live" || live["kind"] != "text" {
		t.Fatalf("active frame = %v", live)
	}
	if text, _ := live["text"].(string); !strings.Contains(text, "explorer") || !strings.Contains(text, "working") {
		t.Fatalf("active frame text %q must carry name and status", text)
	}

	for i, wantID := range []string{"sa-done", "sa-fail", "sa-cancel"} {
		done := frames[i+1]
		if done["type"] != "subagent_done" || done["id"] != wantID {
			t.Fatalf("terminal frame %d = %v, want done for %s", i, done, wantID)
		}
	}
	if frames[1]["result"] != "report" || frames[1]["is_error"] != false {
		t.Fatalf("success done frame = %v", frames[1])
	}
	if frames[2]["result"] != "boom" || frames[2]["is_error"] != true {
		t.Fatalf("failed done frame = %v", frames[2])
	}

	// 无 name/status 的活跃记录:回退到 id + running,帧仍可用。
	blank := frames[4]
	if text, _ := blank["text"].(string); !strings.Contains(text, "sa-blank") || !strings.Contains(text, "running") {
		t.Fatalf("blank active frame text = %q", text)
	}
}

// 未注入快照源 / 快照为 nil / 空快照:一律 0 帧(其他宿主行为不变)。
func TestConnectAgentSnapshotFramesNilSafe(t *testing.T) {
	s := NewServer(config.DefaultConfig())

	if got := s.connectAgentSnapshotFrames(); got != nil {
		t.Fatalf("no source yielded %d frames, want nil", len(got))
	}

	s.SetAgentSnapshotFn(func() []AgentSnapshot { return nil })
	if got := s.connectAgentSnapshotFrames(); len(got) != 0 {
		t.Fatalf("nil snapshot yielded %d frames, want 0", len(got))
	}

	s.SetAgentSnapshotFn(func() []AgentSnapshot { return []AgentSnapshot{} })
	if got := s.connectAgentSnapshotFrames(); len(got) != 0 {
		t.Fatalf("empty snapshot yielded %d frames, want 0", len(got))
	}

	s.SetAgentSnapshotFn(nil)
	if got := s.connectAgentSnapshotFrames(); got != nil {
		t.Fatalf("cleared source yielded %d frames, want nil", len(got))
	}
}

// 连接建立时先推 queue 快照,再按 id 各推一帧:活跃→delta,终态→done。
func TestE2EAgentSnapshotOnConnect(t *testing.T) {
	s := NewServer(config.DefaultConfig())
	s.SetChatBridge(&mockChatBridge{})
	s.SetAgentSnapshotFn(func() []AgentSnapshot {
		return []AgentSnapshot{
			{ID: "sa-live", Name: "explorer", Kind: "subagent", Status: "working"},
			{ID: "sa-done", Name: "writer", Status: "done", Result: "report", Done: true},
			{ID: "sa-fail", Name: "runner", Status: "failed", Result: "boom", IsError: true},
		}
	})
	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/chat/ws?token=" + s.Token()
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer ws.Close()
	if err := ws.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}

	if first := readAgentSnapshotFrame(t, ws); first["type"] != "queue" {
		t.Fatalf("first frame = %v, want queue snapshot", first)
	}

	live := readAgentSnapshotFrame(t, ws)
	if live["type"] != "subagent_delta" || live["id"] != "sa-live" || live["kind"] != "text" {
		t.Fatalf("live frame = %v", live)
	}
	if text, _ := live["text"].(string); !strings.Contains(text, "explorer") || !strings.Contains(text, "working") {
		t.Fatalf("live frame text = %q", text)
	}

	done := readAgentSnapshotFrame(t, ws)
	if done["type"] != "subagent_done" || done["id"] != "sa-done" || done["result"] != "report" || done["is_error"] != false {
		t.Fatalf("done frame = %v", done)
	}

	failed := readAgentSnapshotFrame(t, ws)
	if failed["type"] != "subagent_done" || failed["id"] != "sa-fail" || failed["result"] != "boom" || failed["is_error"] != true {
		t.Fatalf("failed frame = %v", failed)
	}

	// 快照只此一批:没有后续帧(实时事件尚未发生)。
	if err := ws.SetReadDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var extra map[string]interface{}
	if err := ws.ReadJSON(&extra); err == nil {
		t.Fatalf("unexpected extra frame after snapshot: %v", extra)
	}
}

// 未设置快照源:连接只收到 queue 快照,无任何 agent 帧。
func TestE2EAgentSnapshotNoSourceSendsNoFrames(t *testing.T) {
	s := NewServer(config.DefaultConfig())
	s.SetChatBridge(&mockChatBridge{})
	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/chat/ws?token=" + s.Token()
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer ws.Close()
	if err := ws.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if first := readAgentSnapshotFrame(t, ws); first["type"] != "queue" {
		t.Fatalf("first frame = %v, want queue snapshot", first)
	}

	if err := ws.SetReadDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var extra map[string]interface{}
	if err := ws.ReadJSON(&extra); err == nil {
		t.Fatalf("unexpected frame without snapshot source: %v", extra)
	}
}

func readAgentSnapshotFrame(t *testing.T, ws *websocket.Conn) map[string]interface{} {
	t.Helper()
	var msg map[string]interface{}
	if err := ws.ReadJSON(&msg); err != nil {
		t.Fatalf("read ws frame: %v", err)
	}
	return msg
}
