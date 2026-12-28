package webui

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/provider"
)

// 钉测(peer-agents #11):fleet event → WS 帧的映射面。The payload is flattened
// next to the envelope (type, agent, cursor on the cursor-bearing kinds, at),
// with the contract names: room_post carries from/kind/text, agent_status the
// status line, agent_text its kind and text, board_update the digest.
func TestFleetFrames(t *testing.T) {
	at := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	post := fleetFrame(peers.FleetEvent{Kind: peers.EventRoomPost, Agent: "human", Cursor: 7, At: at,
		Data: peers.RoomPostData{From: "human", Kind: peers.KindPost, Text: "hello @alice", Mentions: []string{"alice"}}})
	if post["type"] != "room_post" || post["agent"] != "human" || !cursorIs(post, 7) || post["from"] != "human" ||
		post["kind"] != "post" || post["text"] != "hello @alice" || post["at"] != "2026-12-27T10:00:00Z" {
		t.Fatalf("room_post frame = %v", post)
	}
	if mentions, ok := post["mentions"].([]interface{}); !ok || len(mentions) != 1 || mentions[0] != "alice" {
		t.Fatalf("room_post mentions = %#v", post["mentions"])
	}

	spawn := fleetFrame(peers.FleetEvent{Kind: peers.EventAgentSpawn, Agent: "alice", At: at, Data: peers.AgentSpawnData{
		Name: "alice", Role: "dev", Model: "glm-5", Workspace: "/ws/alice", SessionID: "s1", Status: "idle"}})
	if spawn["type"] != "agent_spawn" || spawn["agent"] != "alice" || spawn["name"] != "alice" || spawn["role"] != "dev" ||
		spawn["model"] != "glm-5" || spawn["workspace"] != "/ws/alice" || spawn["session_id"] != "s1" || spawn["status"] != "idle" {
		t.Fatalf("agent_spawn frame = %v", spawn)
	}
	if _, has := spawn["cursor"]; has {
		t.Fatalf("agent_spawn carries no cursor: %v", spawn)
	}

	status := fleetFrame(peers.FleetEvent{Kind: peers.EventAgentStatus, Agent: "alice", Data: peers.AgentStatusData{
		Status: peers.StatusWorking, Inflight: "read_file", Unread: 2, Approvals: 1, Role: "dev", Model: "glm-5", Workspace: "/ws/alice"}})
	if status["type"] != "agent_status" || status["agent"] != "alice" || status["status"] != "working" || status["inflight"] != "read_file" ||
		!fieldIs(status, "unread", 2) || !fieldIs(status, "approvals", 1) || status["model"] != "glm-5" || status["workspace"] != "/ws/alice" || status["role"] != "dev" {
		t.Fatalf("agent_status frame = %v", status)
	}
	if _, has := status["at"]; has {
		t.Fatalf("a zero time is omitted: %v", status)
	}

	text := fleetFrame(peers.FleetEvent{Kind: peers.EventAgentText, Agent: "alice", Cursor: 0, At: at,
		Data: peers.AgentTextData{Kind: peers.TextKindToolCall, Text: `{"path":"a.go"}`, Tool: "read_file", ToolID: "tc-1"}})
	if text["type"] != "agent_text" || text["agent"] != "alice" || !cursorIs(text, 0) || text["kind"] != "tool_call" ||
		text["tool"] != "read_file" || text["tool_id"] != "tc-1" || text["text"] != `{"path":"a.go"}` {
		t.Fatalf("agent_text frame = %v (ring seq 0 is a cursor too)", text)
	}

	board := fleetFrame(peers.FleetEvent{Kind: peers.EventBoardUpdate, Data: peers.BoardUpdateData{Reason: "leave",
		Plans: []peers.BoardPlanDigest{{ID: "p1", Subject: "login", State: "active", Rev: 2, Coordinator: "alice", Acceptance: "human", Tasks: map[string]int{"active": 1}}}}})
	if board["type"] != "board_update" || board["reason"] != "leave" || board["agent"] != "" {
		t.Fatalf("board_update frame = %v", board)
	}
	raw, _ := json.Marshal(board["plans"])
	if !strings.Contains(string(raw), `"subject":"login"`) || !strings.Contains(string(raw), `"tasks":{"active":1}`) {
		t.Fatalf("board_update plans = %s", raw)
	}

	focus := fleetFrame(peers.FleetEvent{Kind: peers.EventFleetFocus, Agent: "", Data: peers.FleetFocusData{Agent: ""}})
	if focus["type"] != "fleet_focus" || focus["agent"] != "" || len(focus) != 2 {
		t.Fatalf("fleet_focus frame (Room view) = %v", focus)
	}

	// The wire shape is legal JSON and snake_case-only; a payload that cannot
	// be marshalled still yields the envelope.
	for _, f := range []map[string]interface{}{post, spawn, status, text, board, focus} {
		if _, err := json.Marshal(f); err != nil {
			t.Fatalf("frame not serializable: %v (%v)", f, err)
		}
		for k := range f {
			if strings.ContainsAny(k, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
				t.Fatalf("frame key %q is not snake_case: %v", k, f)
			}
		}
	}
	bad := fleetFrame(peers.FleetEvent{Kind: peers.EventAgentStatus, Agent: "alice", Data: func() {}})
	if bad["type"] != "agent_status" || bad["agent"] != "alice" || len(bad) != 2 {
		t.Fatalf("unserializable payload keeps the envelope: %v", bad)
	}
}

// 无 fleet 源:连接回放为空(其他宿主行为不变);有源:以 fleet_replay_done 收尾并带回游标;
// 坏游标从头回放。
func TestConnectFleetFramesNilSafe(t *testing.T) {
	s := NewServer(config.DefaultConfig())
	if got := s.connectFleetFrames(""); got != nil {
		t.Fatalf("no source yielded %d frames, want nil", len(got))
	}
	f := newFleetForWebUITest(t)
	s.SetFleetSource(f)
	got := s.connectFleetFrames("")
	if len(got) != 5 || got[0]["type"] != "room_meta" || got[0]["gen"] != float64(0) {
		t.Fatalf("one agent: room_meta + spawn + status + board + replay_done = %d frames: %v", len(got), got)
	}
	done := got[len(got)-1]
	if done["type"] != wsFleetReplayDone || done["cursor"] != "" {
		t.Fatalf("replay_done = %v", done)
	}
	if _, err := f.Room().Post(peers.Human, "one", peers.KindPost); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Room().Post(peers.Human, "two", peers.KindPost); err != nil {
		t.Fatal(err)
	}
	got = s.connectFleetFrames("room=1")
	if len(got) != 6 || got[3]["type"] != "room_post" || !cursorIs(got[3], 2) || got[5]["cursor"] != "room=2" {
		t.Fatalf("replay after room=1 = %v", got)
	}
	got = s.connectFleetFrames("garbage")
	if len(got) != 7 {
		t.Fatalf("a malformed cursor replays from the start: %d frames, want 7", len(got))
	}
	s.SetFleetSource(nil)
	if got := s.connectFleetFrames(""); got != nil {
		t.Fatalf("a cleared source yields nil, got %d frames", len(got))
	}
}

// 连接回放按游标:client 传 `cursor=room=2;alice=1` 只收到 2 之后的消息(1、2 不重发)
// 和 seq 1 之后的 ring 项,roster / board / focus / replay_done 照常;之后的实时事件经
// 本连接的 sink 到达。
func TestE2EFleetReplayByCursor(t *testing.T) {
	s := NewServer(config.DefaultConfig())
	s.SetChatBridge(&mockChatBridge{})
	f := newFleetForWebUITest(t)
	s.SetFleetSource(f)
	f.SetEventSink(s.EmitFleetEvent)
	for _, m := range []string{"m1", "m2", "m3"} {
		if _, err := f.Room().Post(peers.Human, m, peers.KindPost); err != nil {
			t.Fatal(err)
		}
	}
	f.RecordStream("alice", textEvent("a0"))
	f.RecordStream("alice", textEvent("a1"))
	f.RecordStream("alice", textEvent("a2"))
	if err := f.SetFocus("alice"); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	ws := dialFleetWS(t, srv, s, "room=2;alice=1")
	defer ws.Close()

	// Replay: queue, the Room's meta (name, mode, generation), the roster
	// (spawn + status), only m3 (cursor 3), only a2 (after seq 1), the board,
	// the focus, the marker with the resume point.
	expectFrame(t, ws, "queue")
	if meta := expectFrame(t, ws, "room_meta"); meta["on"] == true || meta["name"] != nil || meta["gen"] != float64(0) {
		t.Fatalf("room_meta = %v", meta)
	}
	if spawn := expectFrame(t, ws, "agent_spawn"); spawn["agent"] != "alice" || spawn["role"] != "dev" {
		t.Fatalf("spawn = %v", spawn)
	}
	if status := expectFrame(t, ws, "agent_status"); status["agent"] != "alice" || status["status"] != "idle" {
		t.Fatalf("status = %v", status)
	}
	if post := expectFrame(t, ws, "room_post"); !cursorIs(post, 3) || post["text"] != "m3" {
		t.Fatalf("room_post = %v, want only m3 after the cursor", post)
	}
	if seq := mustCursor(t, expectFrame(t, ws, "agent_text")); seq != 2 {
		t.Fatalf("agent_text cursor = %d, want 2 (a0 and a1 were seen)", seq)
	}
	expectFrame(t, ws, "board_update")
	if focus := expectFrame(t, ws, "fleet_focus"); focus["agent"] != "alice" {
		t.Fatalf("focus = %v", focus)
	}
	done := expectFrame(t, ws, wsFleetReplayDone)
	if done["cursor"] != "room=3;alice=2" {
		t.Fatalf("replay_done cursor = %v", done["cursor"])
	}
	// (No "silence" probe here: a read timeout ends a gorilla connection's
	// reads for good; the live reads below fail on anything unexpected.)

	// Live: a post and a transcript item reach this connection through the sink.
	if _, err := f.Room().Post(peers.Human, "m4", peers.KindPost); err != nil {
		t.Fatal(err)
	}
	f.RecordStream("alice", textEvent("a3"))
	live := readFleetFrames(t, ws, 2)
	var sawPost, sawText bool
	for _, fr := range live {
		switch fr["type"] {
		case "room_post":
			sawPost = cursorIs(fr, 4) && fr["text"] == "m4" && fr["agent"] == "human"
		case "agent_text":
			sawText = cursorIs(fr, 3) && fr["text"] == "a3"
		case "agent_status":
			// tolerated: a status change may interleave
		default:
			t.Fatalf("unexpected live frame %v", fr)
		}
	}
	if !sawPost || !sawText {
		t.Fatalf("live frames = %v", live)
	}
}

// 动作:room_post 发到 Room(fleet_ack 带游标,room_post 事件回到发送者),
// 可选 agent 把消息变成 @mention;fleet_focus 切换焦点;未知 agent 一律错误回执;
// 普通 user_message 仍走聊天桥。
func TestE2EFleetActions(t *testing.T) {
	s := NewServer(config.DefaultConfig())
	bridge := &mockChatBridge{}
	s.SetChatBridge(bridge)
	f := newFleetForWebUITest(t)
	s.SetFleetSource(f)
	f.SetEventSink(s.EmitFleetEvent)
	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	ws := dialFleetWS(t, srv, s, "")
	defer ws.Close()
	expectFrame(t, ws, "queue")
	drainFleetReplay(t, ws)

	// A bare post: ack with the cursor, the post echoes back as an event.
	writeWS(t, ws, map[string]interface{}{"type": "room_post", "text": "hello room"})
	ack := readFleetFrames(t, ws, 2)
	assertFrameIn(t, ack, "fleet_ack", func(fr map[string]interface{}) bool { return fr["action"] == "room_post" && cursorIs(fr, 1) })
	assertFrameIn(t, ack, "room_post", func(fr map[string]interface{}) bool { return cursorIs(fr, 1) && fr["text"] == "hello room" })

	// Addressed to an agent: an @mention, in the log for everyone. The mention
	// wakes alice, who has no runner in this fleet, so the fleet also posts the
	// system notice "alice 无法唤醒" - the mention and the notice each ride their
	// own sink goroutine and may land in any order around the synchronous ack:
	// collect all three before the next strict read.
	writeWS(t, ws, map[string]interface{}{"type": "room_post", "text": "psst", "agent": "alice"})
	ack = framesSatisfying(t, ws,
		func(fr map[string]interface{}) bool { return fr["type"] == wsFleetAck && cursorIs(fr, 2) },
		func(fr map[string]interface{}) bool { return fr["type"] == "room_post" && fr["text"] == "@alice psst" },
		func(fr map[string]interface{}) bool {
			return fr["type"] == "room_post" && fr["from"] == peers.SystemFrom && strings.Contains(frameString(fr, "text"), "alice")
		},
	)
	assertFrameIn(t, ack, "fleet_ack", func(fr map[string]interface{}) bool { return cursorIs(fr, 2) })
	assertFrameIn(t, ack, "room_post", func(fr map[string]interface{}) bool { return fr["text"] == "@alice psst" })
	// The wake's notice is a system row in the log too (id 3): the refused
	// actions below are checked against whatever the log holds now.
	last := f.Room().Last()
	if last < 2 {
		t.Fatalf("the two posts are not in the Room log: last message id = %d", last)
	}

	// Unknown agent in either action: an error naming it, nothing posted.
	writeWS(t, ws, map[string]interface{}{"type": "room_post", "text": "hi", "agent": "ghost"})
	errFrame := expectFrame(t, ws, "error")
	if errFrame["agent"] != "ghost" || !strings.Contains(errFrame["error"].(string), "ghost") {
		t.Fatalf("unknown agent error = %v", errFrame)
	}
	writeWS(t, ws, map[string]interface{}{"type": "fleet_focus", "agent": "ghost"})
	errFrame = expectFrame(t, ws, "error")
	if errFrame["agent"] != "ghost" || !strings.Contains(errFrame["error"].(string), "unknown agent") {
		t.Fatalf("unknown focus error = %v", errFrame)
	}
	// Empty text: refused.
	writeWS(t, ws, map[string]interface{}{"type": "room_post", "text": "   "})
	if errFrame = expectFrame(t, ws, "error"); !strings.Contains(errFrame["error"].(string), "must contain text") {
		t.Fatalf("empty post error = %v", errFrame)
	}
	if got := f.Room().Last(); got != last {
		t.Fatalf("refused actions post nothing: last message id = %d, want %d", got, last)
	}

	// Focus: ack, and the event to every subscriber (this one).
	writeWS(t, ws, map[string]interface{}{"type": "fleet_focus", "agent": "alice"})
	frames := readFleetFrames(t, ws, 2)
	assertFrameIn(t, frames, "fleet_ack", func(fr map[string]interface{}) bool { return fr["action"] == "fleet_focus" && fr["agent"] == "alice" })
	assertFrameIn(t, frames, "fleet_focus", func(fr map[string]interface{}) bool { return fr["agent"] == "alice" })
	if f.Focus() != "alice" {
		t.Fatalf("Focus = %q", f.Focus())
	}
	// "room" is the Room view.
	writeWS(t, ws, map[string]interface{}{"type": "fleet_focus", "agent": "room"})
	frames = readFleetFrames(t, ws, 2)
	assertFrameIn(t, frames, "fleet_focus", func(fr map[string]interface{}) bool { return fr["agent"] == "" })
	if f.Focus() != "" {
		t.Fatalf("Focus after room = %q, want the Room", f.Focus())
	}

	// A user message still reaches the chat bridge untouched.
	writeWS(t, ws, map[string]interface{}{"type": "user_message", "text": "hi"})
	expectFrame(t, ws, "user_ack")
	bridge.mu.Lock()
	content := bridge.lastContent
	bridge.mu.Unlock()
	if len(content) != 1 || content[0].Text != "hi" {
		t.Fatalf("user_message went to the bridge as %v", content)
	}
}

// 无 fleet 源:fleet 动作得到错误回执而不是被当成 user_message,也没有任何 fleet 帧。
func TestE2EFleetActionNoSource(t *testing.T) {
	s := NewServer(config.DefaultConfig())
	bridge := &mockChatBridge{}
	s.SetChatBridge(bridge)
	srv := httptest.NewServer(s.mux)
	defer srv.Close()
	ws := dialFleetWS(t, srv, s, "")
	defer ws.Close()
	expectFrame(t, ws, "queue")

	writeWS(t, ws, map[string]interface{}{"type": "fleet_focus", "agent": "alice"})
	if errFrame := expectFrame(t, ws, "error"); !strings.Contains(errFrame["error"].(string), "not available") {
		t.Fatalf("error = %v", errFrame)
	}
	bridge.mu.Lock()
	got := bridge.lastContent
	bridge.mu.Unlock()
	if got != nil {
		t.Fatalf("a fleet action must never become a user message: %v", got)
	}
	// Nothing else rides the socket without a source (no replay, no live
	// frames). Last, because the probe ends this connection's reads.
	assertNoFrame(t, ws)
}

func newFleetForWebUITest(t *testing.T) *peers.Fleet {
	t.Helper()
	f, err := peers.NewFleet(peers.FleetConfig{HostWorkspace: "/host/ws", RoomDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewFleet: %v", err)
	}
	if err := f.Add(&peers.Agent{Name: "alice", Role: "dev", Workspace: "/ws/alice", Status: peers.StatusIdle}, nil); err != nil {
		t.Fatalf("Add: %v", err)
	}
	return f
}

func textEvent(text string) provider.StreamEvent {
	return provider.StreamEvent{Type: provider.StreamEventText, Text: text}
}

func dialFleetWS(t *testing.T, srv *httptest.Server, s *Server, cursor string) *websocket.Conn {
	t.Helper()
	q := url.Values{"token": {s.Token()}}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/chat/ws?" + q.Encode()
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if err := ws.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return ws
}

func writeWS(t *testing.T, ws *websocket.Conn, msg interface{}) {
	t.Helper()
	if err := ws.WriteJSON(msg); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// readFleetFrames reads up to n frames (fewer when the read times out) and
// restores an open deadline.
func readFleetFrames(t *testing.T, ws *websocket.Conn, n int) []map[string]interface{} {
	t.Helper()
	defer ws.SetReadDeadline(time.Time{})
	var out []map[string]interface{}
	for len(out) < n {
		var fr map[string]interface{}
		if err := ws.ReadJSON(&fr); err != nil {
			break
		}
		out = append(out, fr)
	}
	return out
}

// expectFrame reads until a frame of type typ (anything else before it is a
// contract break) and keeps the connection's deadline open for the next read.
func expectFrame(t *testing.T, ws *websocket.Conn, typ string) map[string]interface{} {
	t.Helper()
	defer ws.SetReadDeadline(time.Time{})
	for i := 0; i < 2000; i++ {
		fr := readAgentSnapshotFrame(t, ws)
		if fr["type"] == typ {
			return fr
		}
		t.Fatalf("frame = %v, want %q", fr, typ)
	}
	t.Fatalf("no %q frame within 2000 frames", typ)
	return nil
}

// drainFleetReplay consumes the connect-time replay up to its marker.
func drainFleetReplay(t *testing.T, ws *websocket.Conn) {
	t.Helper()
	defer ws.SetReadDeadline(time.Time{})
	for i := 0; i < 2000; i++ {
		fr := readAgentSnapshotFrame(t, ws)
		if fr["type"] == wsFleetReplayDone {
			return
		}
	}
	t.Fatal("replay did not end with fleet_replay_done")
}

func assertFrameIn(t *testing.T, frames []map[string]interface{}, typ string, ok func(map[string]interface{}) bool) {
	t.Helper()
	for _, fr := range frames {
		if fr["type"] == typ && ok(fr) {
			return
		}
	}
	t.Fatalf("no %s frame matching in %v", typ, frames)
}

// asInt reads a cursor whether the frame was built in-process (int64) or
// read off the socket (JSON numbers decode as float64).
func asInt(v interface{}) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case float64:
		return int64(n), true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	}
	return 0, false
}

func cursorIs(fr map[string]interface{}, want int64) bool {
	return fieldIs(fr, "cursor", want)
}

// fieldIs compares a numeric field of a frame (in-process int64 or a
// float64 decoded off the socket).
func fieldIs(fr map[string]interface{}, key string, want int64) bool {
	n, ok := asInt(fr[key])
	return ok && n == want
}

func mustCursor(t *testing.T, fr map[string]interface{}) int64 {
	t.Helper()
	n, ok := asInt(fr["cursor"])
	if !ok {
		t.Fatalf("frame without cursor: %v", fr)
	}
	return n
}

// assertNoFrame fails when a frame arrives within a short window. It ends
// the connection's reads (a read timeout sticks in gorilla): call it last.
func assertNoFrame(t *testing.T, ws *websocket.Conn) {
	t.Helper()
	if err := ws.SetReadDeadline(time.Now().Add(250 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var extra map[string]interface{}
	if err := ws.ReadJSON(&extra); err == nil {
		t.Fatalf("unexpected frame: %v", extra)
	}
}
