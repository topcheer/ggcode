package main

import (
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/webui"
)

// snapshotWebUIShell is fakeWebUIShell plus the agent snapshot surface the
// 5b2b wiring reads.
type snapshotWebUIShell struct {
	fakeWebUIShell
	agents []tui2.AgentState
}

func (s snapshotWebUIShell) AgentSnapshotSync() []tui2.AgentState { return s.agents }

// 钉测(5b2b):tui2.AgentState → webui.AgentSnapshot 的字段映射,Shell 聚合的
// subagent/teammate 记录原样进入 WebUI 快照契约,空输入不产生 nil 恐慌。
func TestTUI2AgentSnapshotsToWebUI(t *testing.T) {
	updated := time.Date(2026, 12, 21, 10, 30, 0, 0, time.UTC)
	got := tui2AgentSnapshotsToWebUI([]tui2.AgentState{
		{
			ID: "sa-1", Name: "explorer", Kind: "subagent", TeamID: "team-1",
			Status: "working", CurrentTool: "read_file", Text: "partial", StreamKind: "text",
			Updated: updated,
		},
		{
			ID: "tm-1", Name: "writer", Kind: "teammate", Status: "failed",
			Result: "boom", IsError: true, Done: true, Updated: updated,
		},
	})
	want := []webui.AgentSnapshot{
		{
			ID: "sa-1", Name: "explorer", Kind: "subagent", TeamID: "team-1",
			Status: "working", UpdatedAt: updated,
		},
		{
			ID: "tm-1", Name: "writer", Kind: "teammate", Status: "failed",
			Result: "boom", IsError: true, Done: true, UpdatedAt: updated,
		},
	}
	if len(got) != len(want) {
		t.Fatalf("converted %d states, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("snapshot %d = %+v, want %+v", i, got[i], want[i])
		}
	}

	if empty := tui2AgentSnapshotsToWebUI(nil); empty == nil || len(empty) != 0 {
		t.Fatalf("nil states converted to %#v, want non-nil empty slice", empty)
	}
}

// 钉测(5b2b):wireOpenTUIWebUI 把 Shell.AgentSnapshot 接入 WebUI server,
// 浏览器重连时收到 queue 快照之后的 delta(活跃)/done(终态)回放帧。
func TestWireOpenTUIWebUIAgentSnapshotReplay(t *testing.T) {
	sh := snapshotWebUIShell{agents: []tui2.AgentState{
		{ID: "sa-live", Name: "explorer", Kind: "subagent", Status: "working"},
		{ID: "tm-done", Name: "writer", Kind: "teammate", Status: "done", Result: "report", Done: true},
	}}
	srv := webui.NewServer(&config.Config{})
	if bridge := wireOpenTUIWebUI(srv, sh, fakeWebUIAgent{}, tui2RuntimeDeps{}, &config.Config{}, nil, nil); bridge == nil {
		t.Fatal("WebUI chat bridge was not installed")
	}
	addr, err := srv.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ws, _, err := websocket.DefaultDialer.Dial("ws://"+addr+"/api/chat/ws?token="+srv.Token(), nil)
	if err != nil {
		t.Fatalf("WebUI chat websocket handshake failed: %v", err)
	}
	defer ws.Close()
	if err := ws.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}

	if first := readTUI2AgentSnapshotFrame(t, ws); first["type"] != "queue" {
		t.Fatalf("first frame = %v, want queue snapshot", first)
	}

	live := readTUI2AgentSnapshotFrame(t, ws)
	if live["type"] != "subagent_delta" || live["id"] != "sa-live" || live["kind"] != "text" {
		t.Fatalf("live replay frame = %v", live)
	}
	if text, _ := live["text"].(string); !strings.Contains(text, "explorer") || !strings.Contains(text, "working") {
		t.Fatalf("live replay text = %q", text)
	}

	done := readTUI2AgentSnapshotFrame(t, ws)
	if done["type"] != "subagent_done" || done["id"] != "tm-done" || done["result"] != "report" {
		t.Fatalf("done replay frame = %v", done)
	}
	if err := ws.SetReadDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var extra map[string]interface{}
	if err := ws.ReadJSON(&extra); err == nil {
		t.Fatalf("unexpected extra frame after snapshot: %v", extra)
	}
}

func readTUI2AgentSnapshotFrame(t *testing.T, ws *websocket.Conn) map[string]interface{} {
	t.Helper()
	var msg map[string]interface{}
	if err := ws.ReadJSON(&msg); err != nil {
		t.Fatalf("read ws frame: %v", err)
	}
	return msg
}
