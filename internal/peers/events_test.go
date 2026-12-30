package peers

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
)

// recordingSink collects the events the fleet emits (the sink is called from
// the goroutine that made the change, so the slice is guarded).
type recordingSink struct {
	mu     sync.Mutex
	events []FleetEvent
}

func (s *recordingSink) record(ev FleetEvent) {
	s.mu.Lock()
	s.events = append(s.events, ev)
	s.mu.Unlock()
}

func (s *recordingSink) take() []FleetEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.events
	s.events = nil
	return out
}

func kinds(events []FleetEvent) string {
	parts := make([]string, 0, len(events))
	for _, ev := range events {
		part := ev.Kind + ":" + ev.Agent
		if ev.Cursor != 0 || ev.Kind == EventAgentText || ev.Kind == EventRoomPost {
			part = part + ":" + itoa(ev.Cursor)
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " ")
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func toolCallEvent(name, args string) provider.StreamEvent {
	return provider.StreamEvent{Type: provider.StreamEventToolCallDone,
		Tool: provider.ToolCallDelta{ID: "tc-1", Name: name, Arguments: []byte(args)}}
}

// 钉测(#11):the fleet sink - a fake sink, no TUI - sees every client event:
// agent_spawn + agent_status on Add, room_post on every appended message
// (cursor = message id), agent_status on status / unread / approvals changes
// (inflight = the open tool call of the ring), agent_text on ring appends
// (cursor = ring sequence, partial chunks not announced), fleet_focus on
// focus changes, agent_status closed + board_update when an agent leaves.
func TestFleetSinkEmitsEvents(t *testing.T) {
	f, _, _ := newTestFleet(t, 6)
	sink := &recordingSink{}
	f.SetEventSink(sink.record) // before the roster exists: spawns are announced

	// Spawn announces the newcomer and posts a join notice (a room_post too).
	runner := &fakeRunner{}
	if _, err := f.Spawn(AgentSpec{Name: "alice", Role: "dev", Workspace: "/ws/alice", Charter: "review"}, runner, "glm-5"); err != nil {
		t.Fatal(err)
	}
	got := kinds(sink.take())
	if want := "agent_spawn:alice agent_status:alice room_post:system:1"; got != want {
		t.Fatalf("after Spawn = %q, want %q", got, want)
	}

	// Room Post: the cursor is the message id; system rows are announced too.
	if _, err := f.Room().Post("human", "hello @alice", KindPost); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Room().Append(Message{From: SystemFrom, Kind: KindNotice, Text: "notice"}); err != nil {
		t.Fatal(err)
	}
	events := sink.take()
	if got := kinds(events); got != "room_post:human:2 room_post:system:3" {
		t.Fatalf("posts = %q", got)
	}
	post, ok := events[0].Data.(RoomPostData)
	if !ok || post.From != "human" || post.Kind != KindPost || post.Text != "hello @alice" || len(post.Mentions) != 1 {
		t.Fatalf("room_post payload = %#v", events[0].Data)
	}
	if events[0].At.IsZero() {
		t.Fatal("room_post carries the message time")
	}

	// Status change -> agent_status (working, no open tool call yet).
	f.SetStatus("alice", true)
	events = sink.take()
	if got := kinds(events); got != "agent_status:alice" {
		t.Fatalf("after SetStatus = %q", got)
	}
	if st := events[0].Data.(AgentStatusData); st.Status != StatusWorking || st.Inflight != "" || st.Role != "dev" || st.Model != "glm-5" || st.Workspace != "/ws/alice" {
		t.Fatalf("working status = %#v", st)
	}

	// Ring appends: tool_call announced with its name at seq 0; a partial
	// chunk is stored (the ring keeps it) but not announced.
	f.RecordStream("alice", toolCallEvent("read_file", `{"path":"a.go"}`))
	events = sink.take()
	// The first unseen output also announces the status (the unread badge
	// rides on agent_status), then the tool_call item at seq 0.
	if got := kinds(events); got != "agent_status:alice agent_text:alice:0" {
		t.Fatalf("after tool call = %q", got)
	}
	if st := events[0].Data.(AgentStatusData); st.Unread != 1 {
		t.Fatalf("status after the first unseen tool call = %#v, want Unread 1", st)
	}
	if d := events[1].Data.(AgentTextData); d.Kind != TextKindToolCall || d.Tool != "read_file" || d.ToolID != "tc-1" || !strings.Contains(d.Text, "a.go") {
		t.Fatalf("tool_call item = %#v", d)
	}
	f.RecordStream("alice", provider.StreamEvent{Type: provider.StreamEventToolCallChunk, Tool: provider.ToolCallDelta{ID: "tc-1", Name: "read_file"}})
	if got := kinds(sink.take()); got != "" {
		t.Fatalf("a partial chunk must not be announced, got %q", got)
	}
	a, _ := f.Agent("alice")
	if a.Ring.Len() != 2 {
		t.Fatalf("ring holds the chunk too: len = %d, want 2", a.Ring.Len())
	}

	// While the call is open the status carries it as inflight.
	f.SetUnread("alice", 2)
	events = sink.take()
	if st := events[0].Data.(AgentStatusData); st.Unread != 2 || st.Inflight != "read_file" || st.Status != StatusWorking {
		t.Fatalf("unread status = %#v", st)
	}

	// The result closes the call: the next status shows no inflight.
	f.RecordStream("alice", provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{ID: "tc-1", Name: "read_file"}, Result: "package peers", IsError: true})
	events = sink.take()
	if got := kinds(events); got != "agent_text:alice:2" {
		t.Fatalf("after tool result = %q", got)
	}
	if d := events[0].Data.(AgentTextData); d.Kind != TextKindToolResult || d.Text != "package peers" || !d.IsError {
		t.Fatalf("tool_result item = %#v", d)
	}
	f.SetApprovals("alice", 1)
	events = sink.take()
	if st := events[0].Data.(AgentStatusData); st.Approvals != 1 || st.Inflight != "" {
		t.Fatalf("approvals status = %#v", st)
	}

	// Text and reasoning items.
	f.RecordStream("alice", provider.StreamEvent{Type: provider.StreamEventReasoning, Text: "thinking"})
	f.RecordStream("alice", provider.StreamEvent{Type: provider.StreamEventText, Text: "done"})
	events = sink.take()
	if got := kinds(events); got != "agent_text:alice:3 agent_text:alice:4" {
		t.Fatalf("text items = %q", got)
	}
	if d := events[0].Data.(AgentTextData); d.Kind != TextKindReasoning || d.Text != "thinking" {
		t.Fatalf("reasoning item = %#v", d)
	}
	if d := events[1].Data.(AgentTextData); d.Kind != TextKindText || d.Text != "done" {
		t.Fatalf("text item = %#v", d)
	}

	// Focus: announced on change only (and the status of the agent whose
	// badge it clears); an unknown agent is refused.
	if err := f.SetFocus("alice"); err != nil {
		t.Fatalf("SetFocus: %v", err)
	}
	if got := kinds(sink.take()); got != "fleet_focus:alice agent_status:alice" {
		t.Fatalf("after SetFocus = %q", got)
	}
	if err := f.SetFocus("alice"); err != nil {
		t.Fatal(err)
	}
	if got := kinds(sink.take()); got != "" {
		t.Fatalf("an unchanged focus is not announced, got %q", got)
	}
	if err := f.SetFocus("ghost"); err == nil {
		t.Fatal("focus on an unknown agent must be refused")
	}
	if got := kinds(sink.take()); got != "" {
		t.Fatalf("a refused focus emits nothing, got %q", got)
	}
	if f.Focus() != "alice" {
		t.Fatalf("Focus = %q, want alice", f.Focus())
	}
	if err := f.SetFocus(""); err != nil {
		t.Fatal(err)
	}
	if got := kinds(sink.take()); got != "fleet_focus:" {
		t.Fatalf("after SetFocus(\"\") = %q", got)
	}

	// The board hook (the planning tools call it once they exist).
	f.BoardChanged()
	events = sink.take()
	if got := kinds(events); got != "board_update:" {
		t.Fatalf("after BoardChanged = %q", got)
	}
	if d := events[0].Data.(BoardUpdateData); d.Reason != "change" || d.Plans == nil {
		t.Fatalf("board_update = %#v", d)
	}

	// Unknown agent in RecordStream: ignored, no event, no panic.
	f.RecordStream("ghost", provider.StreamEvent{Type: provider.StreamEventText, Text: "x"})
	if got := kinds(sink.take()); got != "" {
		t.Fatalf("unknown agent must emit nothing, got %q", got)
	}

	// An agent leaving: agent_status closed (role / model / workspace kept
	// for the client's panel) then board_update (its tasks went back).
	runner.setBusy(false)
	if pending, err := f.Close("alice", Human, false); err != nil || pending {
		t.Fatalf("Close: pending=%v err=%v", pending, err)
	}
	events = sink.take()
	k := kinds(events)
	if !strings.Contains(k, "agent_status:alice") || !strings.Contains(k, "board_update:") {
		t.Fatalf("after Close = %q", k)
	}
	var closed AgentStatusData
	for _, ev := range events {
		if d, ok := ev.Data.(AgentStatusData); ok && ev.Agent == "alice" {
			closed = d
		}
	}
	if closed.Status != StatusClosed || closed.Role != "dev" || closed.Workspace != "/ws/alice" {
		t.Fatalf("closed status = %#v", closed)
	}
	for _, ev := range events {
		if d, ok := ev.Data.(BoardUpdateData); ok && d.Reason != "leave" {
			t.Fatalf("the leave board_update reason = %q", d.Reason)
		}
	}
}

// 钉测(#11):Replay returns what a client that saw a cursor missed - the
// Room's meta (name, mode, generation) first, the roster always, the Room
// messages after the cursor, each agent's ring items after its cursor, the
// board digest and the focus - bounded to the newest page; a zero cursor
// replays everything the stores hold, within the bounds.
func TestFleetReplayAfterCursor(t *testing.T) {
	f, _, _ := newTestFleet(t, 6)
	for _, name := range []string{"alice", "bob"} {
		if err := f.Add(&Agent{Name: name, Role: "dev", Workspace: "/ws/" + name}, &fakeRunner{}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 4; i++ {
		if _, err := f.Room().Post(Human, "m"+itoa(int64(i)), KindPost); err != nil {
			t.Fatal(err)
		}
	}
	f.RecordStream("alice", provider.StreamEvent{Type: provider.StreamEventText, Text: "a0"})      // seq 0
	f.RecordStream("alice", provider.StreamEvent{Type: provider.StreamEventReasoning, Text: "a1"}) // seq 1
	f.RecordStream("alice", provider.StreamEvent{Type: provider.StreamEventToolCallChunk})         // seq 2 (stored, never a frame)
	f.RecordStream("alice", provider.StreamEvent{Type: provider.StreamEventText, Text: "a3"})      // seq 3
	f.RecordStream("bob", provider.StreamEvent{Type: provider.StreamEventText, Text: "b0"})        // seq 0
	if err := f.SetFocus("bob"); err != nil {
		t.Fatal(err)
	}

	// No sink was installed, yet the focus is the fleet's (not the sink's): a
	// client connecting now learns which panel the human looks at.
	events := f.Replay(FleetCursor{Text: map[string]uint64{}}, 0, 0)
	got := kinds(events)
	want := "room_meta: agent_spawn:alice agent_status:alice agent_spawn:bob agent_status:bob " +
		"room_post:human:1 room_post:human:2 room_post:human:3 room_post:human:4 " +
		"agent_text:alice:0 agent_text:alice:1 agent_text:alice:3 agent_text:bob:0 " +
		"board_update: fleet_focus:bob"
	if got != want {
		t.Fatalf("full replay =\n  %q\nwant\n  %q", got, want)
	}
	for _, ev := range events {
		if ev.Kind == EventBoardUpdate {
			if d, ok := ev.Data.(BoardUpdateData); !ok || d.Reason != "replay" {
				t.Fatalf("replay board digest = %#v", ev.Data)
			}
		}
	}

	// After the cursor "room 2 seen, alice seq 1 seen": only what follows.
	cursor := FleetCursor{Room: 2, Text: map[string]uint64{"alice": 1}}
	events = f.Replay(cursor, 0, 0)
	got = kinds(events)
	want = "room_meta: agent_spawn:alice agent_status:alice agent_spawn:bob agent_status:bob " +
		"room_post:human:3 room_post:human:4 agent_text:alice:3 agent_text:bob:0 board_update: fleet_focus:bob"
	if got != want {
		t.Fatalf("replay after cursor =\n  %q\nwant\n  %q", got, want)
	}

	// Bounds: the newest 2 messages and 1 ring item per agent.
	events = f.Replay(FleetCursor{Text: map[string]uint64{}}, 2, 1)
	got = kinds(events)
	want = "room_meta: agent_spawn:alice agent_status:alice agent_spawn:bob agent_status:bob " +
		"room_post:human:3 room_post:human:4 agent_text:alice:3 agent_text:bob:0 board_update: fleet_focus:bob"
	if got != want {
		t.Fatalf("bounded replay =\n  %q\nwant\n  %q", got, want)
	}

	// Cursor() is the resume point after everything above; with a sink the
	// focus is part of the replay.
	sink := &recordingSink{}
	f.SetEventSink(sink.record)
	if err := f.SetFocus(""); err != nil {
		t.Fatal(err)
	}
	if err := f.SetFocus("bob"); err != nil {
		t.Fatal(err)
	}
	events = f.Replay(FleetCursor{}, 0, 0)
	if last := events[len(events)-1]; last.Kind != EventFleetFocus || last.Agent != "bob" {
		t.Fatalf("replay ends with the focus, got %#v", last)
	}
	cur := f.Cursor()
	if cur.Room != 4 || cur.Text["alice"] != 3 || cur.Text["bob"] != 0 {
		t.Fatalf("Cursor = %#v", cur)
	}
	if s := cur.String(); s != "room=4;alice=3" {
		t.Fatalf("cursor string = %q (bob saw seq 0 only: nothing to resume after)", s)
	}
}

func TestParseFleetCursor(t *testing.T) {
	c, err := ParseFleetCursor("room=12;alice=40;bob=3")
	if err != nil {
		t.Fatal(err)
	}
	if c.Room != 12 || c.Text["alice"] != 40 || c.Text["bob"] != 3 {
		t.Fatalf("parsed = %#v", c)
	}
	if back, err := ParseFleetCursor(c.String()); err != nil || back.Room != 12 || back.Text["bob"] != 3 || back.Text["alice"] != 40 {
		t.Fatalf("round trip = %#v err=%v", back, err)
	}
	// Tolerances: empty, blank items, surrounding spaces.
	c, err = ParseFleetCursor(" room=7 ; ;carol=1 ")
	if err != nil || c.Room != 7 || c.Text["carol"] != 1 {
		t.Fatalf("lenient parse = %#v err=%v", c, err)
	}
	if c, err := ParseFleetCursor(""); err != nil || c.Room != 0 || len(c.Text) != 0 {
		t.Fatalf("empty cursor = %#v err=%v", c, err)
	}
	for _, bad := range []string{"room", "room=x", "alice=-1", "=3"} {
		if _, err := ParseFleetCursor(bad); err == nil {
			t.Errorf("cursor %q must be refused", bad)
		}
	}
	if s := (FleetCursor{}).String(); s != "" {
		t.Fatalf("zero cursor string = %q", s)
	}
}

// 钉测(#11):the payload structs are the wire shape - snake_case keys, the
// same names on the tunnel (aliases) and the WebUI frames.
func TestFleetEventDataJSON(t *testing.T) {
	cases := []struct {
		name string
		v    interface{}
		keys []string
	}{
		{"room_post", RoomPostData{From: "human", Kind: KindPost, Text: "hi", Mentions: []string{"alice"}, InReplyTo: 3, Task: "t-1", Urgent: true},
			[]string{"from", "kind", "text", "mentions", "in_reply_to", "task", "urgent"}},
		{"agent_spawn", AgentSpawnData{Name: "alice", Role: "dev", Model: "glm-5", Workspace: "/ws", SessionID: "s1", Charter: "c", SpawnedBy: "human", Home: true, Status: "idle"},
			[]string{"name", "role", "model", "workspace", "session_id", "charter", "spawned_by", "home", "status"}},
		{"agent_status", AgentStatusData{Status: "failed", Reason: "boom", Inflight: "read_file", Unread: 2, Approvals: 1, Role: "dev", Model: "glm-5", Workspace: "/ws"},
			[]string{"status", "reason", "inflight", "unread", "approvals", "role", "model", "workspace"}},
		{"agent_text", AgentTextData{Kind: "tool_result", Text: "out", Tool: "bash", ToolID: "tc-1", IsError: true},
			[]string{"kind", "text", "tool", "tool_id", "is_error"}},
		{"board_update", BoardUpdateData{Reason: "leave", Plans: []BoardPlanDigest{{ID: "p1", Subject: "s", State: "active", Rev: 2, Coordinator: "alice", Acceptance: "human", Tasks: map[string]int{"active": 1}}}},
			[]string{"reason", "plans"}},
		{"fleet_focus", FleetFocusData{Agent: "alice"}, []string{"agent"}},
	}
	for _, tc := range cases {
		raw, err := json.Marshal(tc.v)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		for _, k := range tc.keys {
			if _, ok := m[k]; !ok {
				t.Errorf("%s: key %q missing from %s", tc.name, k, raw)
			}
		}
		if got := len(m); got != len(tc.keys) {
			t.Errorf("%s: %d keys in %s, want exactly %v", tc.name, got, raw, tc.keys)
		}
	}
	// Optional fields vanish when empty.
	raw, _ := json.Marshal(AgentStatusData{Status: "idle", Unread: 0, Approvals: 0})
	if s := string(raw); s != `{"status":"idle","unread":0,"approvals":0}` {
		t.Fatalf("sparse status = %s", s)
	}
	// A plan digest's task counts by state.
	raw, _ = json.Marshal(BoardPlanDigest{ID: "p1", Tasks: map[string]int{"active": 2, "accepted": 1}})
	var d BoardPlanDigest
	if err := json.Unmarshal(raw, &d); err != nil || d.Tasks["active"] != 2 {
		t.Fatalf("plan digest round trip: %v %#v", err, d)
	}
}

// 钉测(#11):an agent_text item is bounded - a tool result is cut at
// fleetResultMaxRunes, a call's arguments at fleetArgsMaxRunes; text and
// reasoning pass through; empty items are not announced.
func TestAgentTextDataBounds(t *testing.T) {
	long := strings.Repeat("r", fleetResultMaxRunes+50)
	d, ok := agentTextData(provider.StreamEvent{Type: provider.StreamEventToolResult, Result: long})
	if !ok || d.Kind != TextKindToolResult {
		t.Fatalf("result item = %#v", d)
	}
	if n := len([]rune(d.Text)); n != fleetResultMaxRunes+1 || !strings.HasSuffix(d.Text, "…") {
		t.Fatalf("result text has %d runes, want %d + ellipsis", n, fleetResultMaxRunes)
	}
	d, ok = agentTextData(toolCallEvent("edit_file", `{"content":"`+strings.Repeat("x", fleetArgsMaxRunes+20)+`"}`))
	if !ok || d.Kind != TextKindToolCall {
		t.Fatalf("call item = %#v", d)
	}
	if n := len([]rune(d.Text)); n != fleetArgsMaxRunes+1 || !strings.HasSuffix(d.Text, "…") {
		t.Fatalf("args text has %d runes, want %d + ellipsis", n, fleetArgsMaxRunes)
	}
	// A call without a name is still a tool.
	if d, _ = agentTextData(toolCallEvent("  ", "{}")); d.Tool != "tool" {
		t.Fatalf("nameless call = %#v", d)
	}
	// Short values pass through untouched.
	if d, _ = agentTextData(provider.StreamEvent{Type: provider.StreamEventText, Text: "ok"}); d.Text != "ok" || d.Kind != TextKindText {
		t.Fatalf("text item = %#v", d)
	}
	// Never announced: empty text / reasoning, partial chunks, turn ends, errors.
	for _, ev := range []provider.StreamEvent{
		{Type: provider.StreamEventText},
		{Type: provider.StreamEventReasoning},
		{Type: provider.StreamEventToolCallChunk, Tool: provider.ToolCallDelta{Name: "bash"}},
		{Type: provider.StreamEventDone},
		{Type: provider.StreamEventError},
		{Type: provider.StreamEventSubagentDelta},
	} {
		if d, ok := agentTextData(ev); ok {
			t.Errorf("event %d must not be an agent_text item: %#v", ev.Type, d)
		}
	}
	// A system line is transcript text.
	if d, ok := agentTextData(provider.StreamEvent{Type: provider.StreamEventSystem, Text: "note"}); !ok || d.Kind != TextKindText {
		t.Fatalf("system item = %#v", d)
	}
}

// A sink installed late does not replay the roster as spawns, and replacing
// the sink keeps the chain (the second function receives, the first no more).
func TestFleetSetEventSinkReplaceAndLateInstall(t *testing.T) {
	f, _, _ := newTestFleet(t, 6)
	if err := f.Add(&Agent{Name: "alice", Role: "dev", Workspace: "/ws/alice"}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	first := &recordingSink{}
	f.SetEventSink(first.record)
	if got := kinds(first.take()); got != "" {
		t.Fatalf("a late install announces nothing, got %q", got)
	}
	second := &recordingSink{}
	f.SetEventSink(second.record)
	f.SetStatus("alice", true)
	if got := kinds(first.take()); got != "" {
		t.Fatalf("the replaced sink must be silent, got %q", got)
	}
	if got := kinds(second.take()); got != "agent_status:alice" {
		t.Fatalf("new sink = %q", got)
	}
	f.SetEventSink(nil)
	f.SetStatus("alice", false)
	if got := kinds(second.take()); got != "" {
		t.Fatalf("nil sink disables emission, got %q", got)
	}
	// The Room chain survived: onPost still routes and nothing is emitted.
	f.SetEventSink(second.record)
	if _, err := f.Room().Post(Human, "@alice hi", KindPost); err != nil {
		t.Fatal(err)
	}
	if got := kinds(second.take()); got != "room_post:human:1" {
		t.Fatalf("room_post after reinstall = %q", got)
	}
}

// Concurrent changes under the sink never announce a roster twice (the diff
// runs under the sink lock); the race detector watches the field reads.
func TestFleetSinkConcurrentChanges(t *testing.T) {
	f, _, _ := newTestFleet(t, 6)
	sink := &recordingSink{}
	f.SetEventSink(sink.record)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		name := "a" + itoa(int64(i))
		if err := f.Add(&Agent{Name: name, Role: "dev", Workspace: "/ws/" + name}, &fakeRunner{}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 8; i++ {
		wg.Add(3)
		name := "a" + itoa(int64(i))
		go func(n string) { defer wg.Done(); f.SetStatus(n, true) }(name)
		go func(n string) { defer wg.Done(); f.SetUnread(n, 3) }(name)
		go func(n string) {
			defer wg.Done()
			f.RecordStream(n, provider.StreamEvent{Type: provider.StreamEventText, Text: "x"})
		}(name)
	}
	wg.Wait()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		events := sink.take()
		spawns := 0
		for _, ev := range events {
			if ev.Kind == EventAgentSpawn {
				spawns++
			}
			if ev.Kind == EventAgentStatus {
				if d, ok := ev.Data.(AgentStatusData); !ok || d.Status == "" {
					t.Fatalf("status event without payload: %#v", ev)
				}
			}
		}
		if spawns > 8 {
			t.Fatalf("an agent was announced twice as a spawn: %d", spawns)
		}
		if len(events) == 0 {
			break
		}
	}
}
