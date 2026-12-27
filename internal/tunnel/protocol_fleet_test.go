package tunnel

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/peers"
)

// 钉测(peer-agents #11):the fleet event payloads ride the gateway as
// snake_case JSON - the names are the producers' (peers), aliased here, so a
// client decodes with RoomPostData ... and gets exactly what the Fleet emitted.
func TestFleetEventDataJSON(t *testing.T) {
	raw, err := json.Marshal(RoomPostData{From: "human", Kind: peers.KindPost, Text: "hi @alice", Mentions: []string{"alice"}})
	if err != nil {
		t.Fatal(err)
	}
	var post RoomPostData
	if err := json.Unmarshal(raw, &post); err != nil || post.From != "human" || post.Text != "hi @alice" || len(post.Mentions) != 1 {
		t.Fatalf("room_post payload: %v %#v (%s)", err, post, raw)
	}
	for _, key := range []string{`"from"`, `"kind"`, `"text"`, `"mentions"`} {
		if !strings.Contains(string(raw), key+":") {
			t.Errorf("room_post payload lacks %s: %s", key, raw)
		}
	}

	raw, _ = json.Marshal(AgentStatusData{Status: peers.StatusWorking, Inflight: "read_file", Unread: 2, Approvals: 1, Role: "dev", Model: "glm-5", Workspace: "/ws"})
	for _, key := range []string{`"status"`, `"inflight"`, `"unread"`, `"approvals"`, `"role"`, `"model"`, `"workspace"`} {
		if !strings.Contains(string(raw), key+":") {
			t.Errorf("agent_status payload lacks %s: %s", key, raw)
		}
	}
	var st AgentStatusData
	if err := json.Unmarshal(raw, &st); err != nil || st.Inflight != "read_file" || st.Unread != 2 {
		t.Fatalf("agent_status payload: %v %#v", err, st)
	}

	raw, _ = json.Marshal(AgentTextData{Kind: peers.TextKindToolCall, Text: `{"path":"a.go"}`, Tool: "read_file", ToolID: "tc-1"})
	for _, key := range []string{`"kind"`, `"text"`, `"tool"`, `"tool_id"`} {
		if !strings.Contains(string(raw), key+":") {
			t.Errorf("agent_text payload lacks %s: %s", key, raw)
		}
	}
	raw, _ = json.Marshal(AgentSpawnData{Name: "alice", Role: "dev", Workspace: "/ws", SessionID: "s1", SpawnedBy: "human", Status: "idle"})
	for _, key := range []string{`"name"`, `"role"`, `"workspace"`, `"session_id"`, `"spawned_by"`, `"status"`} {
		if !strings.Contains(string(raw), key+":") {
			t.Errorf("agent_spawn payload lacks %s: %s", key, raw)
		}
	}
	raw, _ = json.Marshal(BoardUpdateData{Reason: "leave", Plans: []BoardPlanDigest{{ID: "p1", State: "active", Tasks: map[string]int{"active": 1}}}})
	if !strings.Contains(string(raw), `"reason"`) || !strings.Contains(string(raw), `"plans"`) {
		t.Errorf("board_update payload: %s", raw)
	}
	raw, _ = json.Marshal(FleetFocusData{Agent: "alice"})
	if string(raw) != `{"agent":"alice"}` {
		t.Errorf("fleet_focus payload: %s", raw)
	}

	// The action shapes a client sends.
	raw, _ = json.Marshal(RoomPostActionData{Text: "hi", Agent: "alice"})
	if string(raw) != `{"text":"hi","agent":"alice"}` {
		t.Errorf("room_post action: %s", raw)
	}
	raw, _ = json.Marshal(FleetFocusActionData{Agent: ""})
	if string(raw) != `{"agent":""}` {
		t.Errorf("fleet_focus action: %s", raw)
	}

	// Wire names: one definition, shared by the broker, the WebUI and the
	// actions (room_post / fleet_focus are both an event and a command).
	if EventRoomPost != "room_post" || EventAgentSpawn != "agent_spawn" || EventAgentStatus != "agent_status" ||
		EventAgentText != "agent_text" || EventBoardUpdate != "board_update" || EventFleetFocus != "fleet_focus" {
		t.Fatal("fleet event names changed")
	}
	if CmdRoomPost != EventRoomPost || CmdFleetFocus != EventFleetFocus {
		t.Fatal("a fleet command must carry its event's name")
	}
	if EventRoomPost != "room_post" || EventFleetFocus != "fleet_focus" {
		t.Fatal("fleet command names changed")
	}
}

// 钉测(#11):PushFleetEvent takes the subagent_* path - a recorded gateway
// message with an event id (so a client's last_event_id replay carries it),
// the agent as the stream id, the payload as the data - and an empty stream
// falls back to "room".
func TestBrokerPushFleetEvent(t *testing.T) {
	b, d := newBrokerForTest()
	defer b.Stop()
	b.fleetWanted.Store(true) // the phone opted in (TestFleetOptInGate covers the action path)

	var recorded []GatewayMessage
	b.SetEventRecorder(func(msg GatewayMessage) {
		recorded = append(recorded, msg)
	})

	b.PushFleetEvent(EventRoomPost, "room", RoomPostData{From: "human", Kind: peers.KindPost, Text: "hello"})
	b.PushFleetEvent(EventAgentText, "alice", AgentTextData{Kind: peers.TextKindText, Text: "working"})
	b.PushFleetEvent(EventAgentStatus, "", AgentStatusData{Status: peers.StatusWorking, Inflight: "bash"})
	b.PushFleetEvent(EventBoardUpdate, "board", BoardUpdateData{Reason: "change", Plans: []BoardPlanDigest{}})

	msgs := d.drain()
	if len(msgs) != 4 {
		t.Fatalf("outbound = %d messages, want 4: %+v", len(msgs), msgs)
	}
	byType := map[string]GatewayMessage{}
	for _, m := range msgs {
		byType[m.Type] = m
		if m.EventID == "" {
			t.Errorf("%s went out without an event id (not replayable): %+v", m.Type, m)
		}
	}
	post := byType[EventRoomPost]
	if post.StreamID != "room" {
		t.Errorf("room_post stream id = %q, want room", post.StreamID)
	}
	var pd RoomPostData
	if err := json.Unmarshal(post.Data, &pd); err != nil || pd.From != "human" || pd.Text != "hello" {
		t.Errorf("room_post data: %v %#v (%s)", err, pd, post.Data)
	}
	if text := byType[EventAgentText]; text.StreamID != "alice" {
		t.Errorf("agent_text stream id = %q, want alice", text.StreamID)
	}
	if st := byType[EventAgentStatus]; st.StreamID != "room" {
		t.Errorf("an empty stream id falls back to room, got %q", st.StreamID)
	}
	if board := byType[EventBoardUpdate]; board.StreamID != "board" {
		t.Errorf("board_update stream id = %q, got %q", "board", board.StreamID)
	}

	// Every frame is recorded for the projection replay, in order, with the
	// same event ids the clients saw.
	if len(recorded) != 4 {
		t.Fatalf("recorded = %d events, want 4", len(recorded))
	}
	for i := range recorded {
		if recorded[i].EventID != msgs[i].EventID || recorded[i].Type != msgs[i].Type {
			t.Fatalf("recorded[%d] = %+v, want the outbound %+v", i, recorded[i], msgs[i])
		}
	}
	ids := map[string]bool{}
	for _, m := range recorded {
		if ids[m.EventID] {
			t.Fatalf("duplicate event id %s", m.EventID)
		}
		ids[m.EventID] = true
	}

	// The ids sort with the broker's own (replay order is by numeric suffix).
	ordered := append([]GatewayMessage(nil), recorded...)
	SortReplayEvents(ordered)
	if ordered[0].Type != EventRoomPost || ordered[3].Type != EventBoardUpdate {
		t.Fatalf("sorted order changed: %+v", ordered)
	}
}
