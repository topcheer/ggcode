package webui

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tool"
)

// Fleet console (peer-agents tasks.md #20, US10): the actions of the Room /
// Board / agent views on the chat socket, the replay a fresh connection gets
// and the per-agent approval card. The source is a real *peers.Fleet, so the
// optional faces are discovered exactly as in production.

// consoleRunner is a fake agent runtime: every submitted prompt is recorded.
type consoleRunner struct {
	mu        sync.Mutex
	submitted []string
	busy      bool
}

func (r *consoleRunner) Submit(text string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.submitted = append(r.submitted, text)
	r.busy = true // a real runner turns busy synchronously in Submit
	return nil
}

func (r *consoleRunner) Busy() bool        { r.mu.Lock(); defer r.mu.Unlock(); return r.busy }
func (r *consoleRunner) Cancel() error     { r.mu.Lock(); r.busy = false; r.mu.Unlock(); return nil }
func (r *consoleRunner) Close() error      { r.mu.Lock(); r.busy = false; r.mu.Unlock(); return nil }
func (r *consoleRunner) SessionID() string { return "sess-fresh" }

func (r *consoleRunner) texts() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.submitted...)
}

// recordingFleet wraps a *peers.Fleet as the FleetSource and records the
// SetFocus calls; the optional faces stay reachable through the embedded
// pointer, exactly as with the bare fleet.
type recordingFleet struct {
	*peers.Fleet
	mu    sync.Mutex
	focus []string
}

func (r *recordingFleet) SetFocus(name string) error {
	r.mu.Lock()
	r.focus = append(r.focus, name)
	r.mu.Unlock()
	return r.Fleet.SetFocus(name)
}

func (r *recordingFleet) focusCalls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.focus...)
}

// newConsoleFleet is a fleet of three agents over two workspaces plus the
// host: home (/host/ws), alice (/ws/alice), bob (/ws/bob); no runtimes.
func newConsoleFleet(t *testing.T) *peers.Fleet {
	t.Helper()
	f, err := peers.NewFleet(peers.FleetConfig{HostWorkspace: "/host/ws", RoomDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewFleet: %v", err)
	}
	for _, a := range []*peers.Agent{
		{Name: "home", Role: "main", Workspace: "/host/ws", Model: "glm-5", Home: true, Status: peers.StatusIdle},
		{Name: "alice", Role: "dev", Workspace: "/ws/alice", Model: "glm-5", Status: peers.StatusIdle},
		{Name: "bob", Role: "dev", Workspace: "/ws/bob", Status: peers.StatusIdle},
	} {
		if err := f.Add(a, nil); err != nil {
			t.Fatalf("Add %s: %v", a.Name, err)
		}
	}
	return f
}

// framesUntilAll reads until every one of the types has been seen (frames a
// sink delivers from its own goroutine may land before or after a synchronous
// ack) and returns everything read. The deadline only bites on a missing
// frame (a read timeout ends a gorilla connection's reads for good).
func framesUntilAll(t *testing.T, ws *websocket.Conn, types ...string) []map[string]interface{} {
	t.Helper()
	if err := ws.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	defer ws.SetReadDeadline(time.Time{})
	need := map[string]bool{}
	for _, typ := range types {
		need[typ] = true
	}
	var out []map[string]interface{}
	for i := 0; i < 500; i++ {
		fr := readAgentSnapshotFrame(t, ws)
		out = append(out, fr)
		delete(need, frameString(fr, "type"))
		if len(need) == 0 {
			return out
		}
	}
	t.Fatalf("frames %v never all arrived; got %v", types, out)
	return nil
}

// lastOf returns the last frame of type typ in frames (nil when absent).
func lastOf(frames []map[string]interface{}, typ string) map[string]interface{} {
	var hit map[string]interface{}
	for _, fr := range frames {
		if fr["type"] == typ {
			hit = fr
		}
	}
	return hit
}

// findFrame returns the first frame of type typ satisfying ok, or nil.
func findFrame(frames []map[string]interface{}, typ string, ok func(map[string]interface{}) bool) map[string]interface{} {
	for _, fr := range frames {
		if fr["type"] == typ && (ok == nil || ok(fr)) {
			return fr
		}
	}
	return nil
}

func frameString(fr map[string]interface{}, key string) string {
	s, _ := fr[key].(string)
	return s
}

// expectError reads until the next error frame and returns it.
func expectError(t *testing.T, ws *websocket.Conn) map[string]interface{} {
	t.Helper()
	frames := framesUntilAll(t, ws, "error")
	return lastOf(frames, "error")
}

// framesSatisfying reads until every predicate has a frame that satisfies it
// and returns everything read. The sink delivers state frames from their own
// goroutines, so the frames of one action (the synchronous ack, the Room post
// it made, the notice the wake it caused) may land in any order; the deadline
// only bites on a missing frame (a read timeout ends a gorilla connection's
// reads for good).
func framesSatisfying(t *testing.T, ws *websocket.Conn, wants ...func(map[string]interface{}) bool) []map[string]interface{} {
	t.Helper()
	if err := ws.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	defer ws.SetReadDeadline(time.Time{})
	var out []map[string]interface{}
	for i := 0; i < 500; i++ {
		out = append(out, readAgentSnapshotFrame(t, ws))
		missing := false
		for _, want := range wants {
			found := false
			for _, fr := range out {
				if want(fr) {
					found = true
					break
				}
			}
			if !found {
				missing = true
			}
		}
		if !missing {
			return out
		}
	}
	t.Fatalf("%d frame predicates never all arrived; got %v", len(wants), out)
	return nil
}

// waitFrame reads until a frame of type typ satisfies ok and returns it (the
// same sink-goroutine tolerance as framesSatisfying).
func waitFrame(t *testing.T, ws *websocket.Conn, typ string, ok func(map[string]interface{}) bool) map[string]interface{} {
	t.Helper()
	frames := framesSatisfying(t, ws, func(fr map[string]interface{}) bool { return fr["type"] == typ && ok(fr) })
	return findFrame(frames, typ, ok)
}

// A Room post from a client reaches the Room as the human and every socket
// (the sender included) gets the room_post frame.
func TestE2EFleetConsoleRoomPostReachesRoomAndBroadcasts(t *testing.T) {
	s := NewServer(config.DefaultConfig())
	s.SetChatBridge(&mockChatBridge{})
	f := newConsoleFleet(t)
	s.SetFleetSource(f)
	f.SetEventSink(s.EmitFleetEvent)
	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	ws1 := dialFleetWS(t, srv, s, "")
	defer ws1.Close()
	ws2 := dialFleetWS(t, srv, s, "")
	defer ws2.Close()
	for _, ws := range []*websocket.Conn{ws1, ws2} {
		expectFrame(t, ws, "queue")
		drainFleetReplay(t, ws)
	}

	writeWS(t, ws1, map[string]interface{}{"type": "room_post", "text": "hello from the console"})
	got := framesUntilAll(t, ws1, wsFleetAck, "room_post")
	ack := lastOf(got, wsFleetAck)
	if ack["action"] != "room_post" || !cursorIs(ack, f.Room().Last()) {
		t.Fatalf("room_post ack = %v (last id %d)", ack, f.Room().Last())
	}
	if post := lastOf(got, "room_post"); post["text"] != "hello from the console" || post["agent"] != peers.Human || post["from"] != peers.Human {
		t.Fatalf("echoed post = %v", post)
	}
	// The other client only receives the post.
	other := framesUntilAll(t, ws2, "room_post")
	if post := lastOf(other, "room_post"); post["text"] != "hello from the console" || frameString(post, "from") != peers.Human || len(other) != 1 {
		t.Fatalf("broadcast = %v", other)
	}
	msgs := f.Room().Messages()
	if len(msgs) == 0 {
		t.Fatal("the Room log is empty")
	}
	last := msgs[len(msgs)-1]
	if last.From != peers.Human || last.Text != "hello from the console" || last.Kind != peers.KindPost {
		t.Fatalf("Room log tail = %+v, want the human's post", last)
	}
}

// A fresh connection's replay carries the whole roster (two workspaces), the
// Room history after the cursor, the board (reason "replay") and the marker.
func TestE2EFleetConsoleReplayRosterTwoWorkspaces(t *testing.T) {
	s := NewServer(config.DefaultConfig())
	s.SetChatBridge(&mockChatBridge{})
	f := newConsoleFleet(t)
	s.SetFleetSource(f)
	for _, m := range []string{"m1", "m2", "m3"} {
		if _, err := f.Room().Post(peers.Human, m, peers.KindPost); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	ws := dialFleetWS(t, srv, s, "room=2")
	defer ws.Close()
	expectFrame(t, ws, "queue")
	frames := framesUntilAll(t, ws, wsFleetReplayDone)

	wantWS := map[string]string{"home": "/host/ws", "alice": "/ws/alice", "bob": "/ws/bob"}
	for name, workspace := range wantWS {
		spawn := findFrame(frames, "agent_spawn", func(fr map[string]interface{}) bool { return fr["agent"] == name })
		if spawn == nil || spawn["workspace"] != workspace || spawn["name"] != name || spawn["role"] == "" {
			t.Fatalf("agent_spawn %s = %v (workspace %s)", name, spawn, workspace)
		}
		if st := findFrame(frames, "agent_status", func(fr map[string]interface{}) bool { return fr["agent"] == name }); st == nil || st["workspace"] != workspace {
			t.Fatalf("agent_status %s missing or without its workspace: %v", name, st)
		}
	}
	posts := 0
	for _, fr := range frames {
		if fr["type"] != "room_post" {
			continue
		}
		posts++
		if !cursorIs(fr, 3) || fr["text"] != "m3" {
			t.Fatalf("room history after room=2 must hold only m3: %v", fr)
		}
	}
	if posts != 1 {
		t.Fatalf("room_post frames = %d, want 1", posts)
	}
	board := findFrame(frames, "board_update", nil)
	if board == nil || board["reason"] != "replay" {
		t.Fatalf("board_update (replay) = %v", board)
	}
	// Order: roster, room history, board, marker last.
	var lastKind string
	for _, fr := range frames {
		switch fr["type"] {
		case "agent_spawn", "agent_status":
			if lastKind == "room_post" || lastKind == "board_update" {
				t.Fatalf("roster frame after %s: %v", lastKind, fr)
			}
			lastKind = "roster"
		case "room_post":
			lastKind = "room_post"
		case "board_update":
			lastKind = "board_update"
		}
	}
	if frames[len(frames)-1]["type"] != wsFleetReplayDone || frames[len(frames)-1]["cursor"] != "room=3" {
		t.Fatalf("replay tail = %v", frames[len(frames)-1])
	}
}

// Opening an agent (fleet_focus with the agent) and going back (fleet_focus
// "") round-trip: the ack and the event carry the agent, and SetFocus is
// called on the source with "" for the Room. agent_focus is the console's
// alias; an unknown agent is refused before SetFocus.
func TestE2EFleetConsoleFocusRoundTripCallsSetFocus(t *testing.T) {
	s := NewServer(config.DefaultConfig())
	s.SetChatBridge(&mockChatBridge{})
	rf := &recordingFleet{Fleet: newConsoleFleet(t)}
	s.SetFleetSource(rf)
	rf.Fleet.SetEventSink(s.EmitFleetEvent)
	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	ws := dialFleetWS(t, srv, s, "")
	defer ws.Close()
	expectFrame(t, ws, "queue")
	drainFleetReplay(t, ws)

	writeWS(t, ws, map[string]interface{}{"type": "fleet_focus", "agent": "alice"})
	frames := framesUntilAll(t, ws, wsFleetAck, "fleet_focus")
	ack := lastOf(frames, wsFleetAck)
	if ack["action"] != "fleet_focus" || ack["agent"] != "alice" {
		t.Fatalf("focus ack = %v", ack)
	}
	if ev := lastOf(frames, "fleet_focus"); ev["agent"] != "alice" {
		t.Fatalf("focus event = %v", ev)
	}

	writeWS(t, ws, map[string]interface{}{"type": "fleet_focus", "agent": ""})
	frames = framesUntilAll(t, ws, wsFleetAck, "fleet_focus")
	if back := lastOf(frames, wsFleetAck); back["agent"] != "" {
		t.Fatalf("back ack = %v, want the Room (\"\")", back)
	}
	if ev := lastOf(frames, "fleet_focus"); ev["agent"] != "" {
		t.Fatalf("back event = %v", ev)
	}

	writeWS(t, ws, map[string]interface{}{"type": "agent_focus", "agent": "room"})
	frames = framesUntilAll(t, ws, wsFleetAck)
	if alias := lastOf(frames, wsFleetAck); alias["action"] != "fleet_focus" || alias["agent"] != "" {
		t.Fatalf("agent_focus ack = %v", alias)
	}

	if calls := rf.focusCalls(); len(calls) != 3 || calls[0] != "alice" || calls[1] != "" || calls[2] != "" {
		t.Fatalf("SetFocus calls = %q, want [alice \"\" \"\"]", calls)
	}
	if rf.Fleet.Focus() != "" {
		t.Fatalf("Focus after going back = %q, want the Room", rf.Fleet.Focus())
	}
	writeWS(t, ws, map[string]interface{}{"type": "agent_focus", "agent": "ghost"})
	errFrame := expectError(t, ws)
	if errFrame["agent"] != "ghost" || errFrame["action"] != "fleet_focus" || !strings.Contains(frameString(errFrame, "error"), "unknown agent") {
		t.Fatalf("unknown focus = %v", errFrame)
	}
	if calls := rf.focusCalls(); len(calls) != 3 {
		t.Fatalf("an unknown agent reached SetFocus: %q", calls)
	}
}

// An approval of a hidden agent is delivered as a per-agent card (the agent
// in the frame, replayed on connect and live) and the client's decision
// carries the agent back to the host; the resolution names the agent too.
func TestE2EFleetConsoleApprovalCardCarriesAgent(t *testing.T) {
	bridge := NewTUIChatBridge(stubTUIAgent{}, nil)
	answered := make(chan InteractionResponse, 4)
	bridge.SetInteractionResponder(func(r InteractionResponse) { answered <- r })
	s := NewServer(config.DefaultConfig())
	s.SetChatBridge(bridge)
	f := newConsoleFleet(t)
	s.SetFleetSource(f)
	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	// Pending before the client connects: replayed.
	bridge.PublishInteraction(InteractionEvent{Kind: InteractionKindApproval, ID: "ap-1", Agent: "bob",
		ToolName: "run_command", Input: `{"command":"rm -rf build"}`})

	ws := dialFleetWS(t, srv, s, "")
	defer ws.Close()
	expectFrame(t, ws, "queue")
	frames := framesUntilAll(t, ws, "interaction")
	card := lastOf(frames, "interaction")
	if card["agent"] != "bob" || card["kind"] != "approval" || card["tool_name"] != "run_command" || card["id"] != "ap-1" {
		t.Fatalf("replayed approval card = %v", card)
	}
	// The decision carries the agent; the ack echoes it.
	writeWS(t, ws, map[string]interface{}{"type": "interaction_response", "id": "ap-1", "decision": "allow", "agent": "bob"})
	ack := expectFrame(t, ws, "interaction_ack")
	if ack["agent"] != "bob" || ack["id"] != "ap-1" {
		t.Fatalf("interaction_ack = %v", ack)
	}
	select {
	case resp := <-answered:
		if resp.Agent != "bob" || resp.Decision != InteractionDecisionAllow || resp.ID != "ap-1" {
			t.Fatalf("host responder got %+v, want the decision with agent bob", resp)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the decision never reached the host responder")
	}
	// Resolving elsewhere (the TUI answered) clears the card naming the agent.
	bridge.ResolveInteraction(InteractionKindApproval, "ap-1", "allow")
	resolved := expectFrame(t, ws, "interaction_resolved")
	if resolved["agent"] != "bob" || resolved["id"] != "ap-1" {
		t.Fatalf("interaction_resolved = %v", resolved)
	}
	// Live: a request published while connected arrives at once.
	bridge.PublishInteraction(InteractionEvent{Kind: InteractionKindAskUser, ID: "q-1", Agent: "alice",
		Request: &tool.AskUserRequest{Questions: []tool.AskUserQuestion{{ID: "qq", Title: "Which?", Kind: "single",
			Choices: []tool.AskUserChoice{{ID: "a", Label: "A"}, {ID: "b", Label: "B"}}}}}})
	live := expectFrame(t, ws, "interaction")
	if live["agent"] != "alice" || live["kind"] != "ask_user" {
		t.Fatalf("live ask_user card = %v", live)
	}
	// The wire form is snake_case with the agent optional.
	raw, _ := json.Marshal(InteractionEvent{Type: InteractionTypeRequest, Kind: InteractionKindApproval, ID: "x", Agent: "bob"})
	if !strings.Contains(string(raw), `"agent":"bob"`) {
		t.Fatalf("InteractionEvent JSON = %s", raw)
	}
	raw, _ = json.Marshal(InteractionEvent{Type: InteractionTypeRequest, Kind: InteractionKindApproval, ID: "x"})
	if strings.Contains(string(raw), "agent") {
		t.Fatalf("an event without agent omits it: %s", raw)
	}
	raw, _ = json.Marshal(InteractionResponse{Type: "interaction_response", ID: "x", Decision: "allow", Agent: "bob"})
	if !strings.Contains(string(raw), `"agent":"bob"`) {
		t.Fatalf("InteractionResponse JSON = %s", raw)
	}
}

// agent_spawn through the action builds the agent and it joins the roster:
// validation errors (empty role, bad name, duplicate) are answered verbatim
// and nothing is spawned; a fleet without a builder answers the fleet's error.
func TestE2EFleetConsoleSpawnCreatesRosterAgent(t *testing.T) {
	s := NewServer(config.DefaultConfig())
	s.SetChatBridge(&mockChatBridge{})
	f := newConsoleFleet(t)
	var built []*consoleRunner
	f.Build = func(spec peers.AgentSpec) (peers.Runner, error) {
		r := &consoleRunner{}
		built = append(built, r)
		return r, nil
	}
	s.SetFleetSource(f)
	f.SetEventSink(s.EmitFleetEvent)
	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	ws := dialFleetWS(t, srv, s, "")
	defer ws.Close()
	expectFrame(t, ws, "queue")
	drainFleetReplay(t, ws)

	for _, tc := range []struct {
		act  map[string]interface{}
		want string
	}{
		{map[string]interface{}{"type": "agent_spawn", "charter": "no role"}, "role is required"},
		{map[string]interface{}{"type": "agent_spawn", "role": "bad name!"}, "invalid agent name"},
		{map[string]interface{}{"type": "agent_spawn", "role": "alice"}, `agent "alice" already exists`},
	} {
		writeWS(t, ws, tc.act)
		errFrame := expectError(t, ws)
		if errFrame["action"] != "agent_spawn" || !strings.Contains(frameString(errFrame, "error"), tc.want) {
			t.Fatalf("spawn %v: error = %v, want %q", tc.act, errFrame, tc.want)
		}
	}
	if n := f.Count(); n != 3 || len(built) != 0 {
		t.Fatalf("refused spawns built nothing: count %d, built %d", n, len(built))
	}

	writeWS(t, ws, map[string]interface{}{"type": "agent_spawn", "role": "reviewer", "charter": "review PRs",
		"workspace": "/ws/reviewer", "model": "glm-5", "session_id": "s-9"})
	frames := framesUntilAll(t, ws, wsFleetAck, "agent_spawn")
	ack := lastOf(frames, wsFleetAck)
	if ack["action"] != "agent_spawn" || ack["agent"] != "reviewer" || ack["workspace"] != "/ws/reviewer" || ack["status"] != peers.StatusIdle {
		t.Fatalf("spawn ack = %v", ack)
	}
	if spawn := findFrame(frames, "agent_spawn", func(fr map[string]interface{}) bool { return fr["agent"] == "reviewer" }); spawn == nil || spawn["workspace"] != "/ws/reviewer" || spawn["session_id"] != "s-9" {
		t.Fatalf("the reviewer's agent_spawn frame did not reach the client: %v", frames)
	}
	a, ok := f.Agent("reviewer")
	if !ok {
		t.Fatal("reviewer is not in the roster")
	}
	if a.Role != "main" || a.Model != "glm-5" || a.Charter != "review PRs" || a.SpawnedBy != peers.Human || a.SessionID != "s-9" {
		t.Fatalf("reviewer = %+v", a)
	}
	// Two or more agents: the Room host exists after the spawn (the TUI's afterSpawn).
	if _, ok := f.Agent(peers.NameRoom); !ok {
		t.Fatalf("the Room host was not ensured after the spawn: roster %d", f.Count())
	}

	// Without a builder the fleet's own error travels verbatim.
	f2 := newConsoleFleet(t)
	s.SetFleetSource(f2)
	writeWS(t, ws, map[string]interface{}{"type": "agent_spawn", "role": "writer"})
	errFrame := expectError(t, ws)
	if errFrame["agent"] != "writer" || !strings.Contains(frameString(errFrame, "error"), "no agent builder configured") {
		t.Fatalf("no-builder error = %v", errFrame)
	}
}

// agent_close from the UI: the home agent is refused (the fleet's words), an
// unknown agent answered as such, a spawned agent leaves the roster and the
// closed status reaches the client.
func TestE2EFleetConsoleClose(t *testing.T) {
	s := NewServer(config.DefaultConfig())
	s.SetChatBridge(&mockChatBridge{})
	f := newConsoleFleet(t)
	s.SetFleetSource(f)
	f.SetEventSink(s.EmitFleetEvent)
	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	ws := dialFleetWS(t, srv, s, "")
	defer ws.Close()
	expectFrame(t, ws, "queue")
	drainFleetReplay(t, ws)

	writeWS(t, ws, map[string]interface{}{"type": "agent_close", "agent": "home"})
	errFrame := expectError(t, ws)
	if errFrame["agent"] != "home" || !strings.Contains(frameString(errFrame, "error"), "home agent cannot be closed") {
		t.Fatalf("close home = %v", errFrame)
	}
	writeWS(t, ws, map[string]interface{}{"type": "agent_close", "agent": "ghost"})
	if errFrame = expectError(t, ws); errFrame["agent"] != "ghost" || !strings.Contains(frameString(errFrame, "error"), "unknown agent") {
		t.Fatalf("close unknown = %v", errFrame)
	}
	writeWS(t, ws, map[string]interface{}{"type": "agent_close"})
	if errFrame = expectError(t, ws); !strings.Contains(frameString(errFrame, "error"), "agent is required") {
		t.Fatalf("close without agent = %v", errFrame)
	}

	writeWS(t, ws, map[string]interface{}{"type": "agent_close", "agent": "bob", "force": true})
	frames := framesUntilAll(t, ws, wsFleetAck, "agent_status")
	ack := lastOf(frames, wsFleetAck)
	if ack["action"] != "agent_close" || ack["agent"] != "bob" || ack["pending"] != false {
		t.Fatalf("close ack = %v", ack)
	}
	if closed := findFrame(frames, "agent_status", func(fr map[string]interface{}) bool {
		return fr["agent"] == "bob" && fr["status"] == peers.StatusClosed
	}); closed == nil {
		t.Fatalf("bob's closed status did not reach the client: %v", frames)
	}
	if _, ok := f.Agent("bob"); ok {
		t.Fatal("bob is still in the roster")
	}
}

// session_search answers the spawn picker: keyword hits over titles and
// transcripts of every workspace, child runs hidden, a workspace filter, the
// request_id echoed; without a store the action says so; SetSessionLister
// supplies the source when the server has no session store.
func TestE2EFleetConsoleSessionSearch(t *testing.T) {
	dir := t.TempDir()
	store, err := session.NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	msg := func(role, text string) provider.Message {
		return provider.Message{Role: role, Content: []provider.ContentBlock{{Type: "text", Text: text}}}
	}
	save := func(title, workspace, id, parent string, msgs ...provider.Message) *session.Session {
		t.Helper()
		ses := session.NewSession("zai", "default", "glm")
		if id != "" {
			ses.ID = id
		}
		ses.Title, ses.Workspace, ses.ParentSessionID = title, workspace, parent
		ses.Messages = msgs
		if err := store.Save(ses); err != nil {
			t.Fatal(err)
		}
		if err := store.AppendMessagesBatchToDisk(ses, msgs); err != nil {
			t.Fatal(err)
		}
		return ses
	}
	login := save("Fix login bug", "/ws-a", "", "", msg("user", "the login page crashes on an empty password"))
	parser := save("Refactor parser", "/ws-b", "", "", msg("user", "split the tokenizer"))
	save("branch child", "/ws-a", "", login.ID, msg("user", "login child"))
	save("sub-agent run", "/ws-a", "sa-1", "", msg("user", "login subagent"))
	// The snippet reads the last session snapshot's messages: Save writes
	// the index entry, so append a snapshot that carries the turn.
	for _, ses := range []*session.Session{login, parser} {
		snapshot, _ := json.Marshal(ses)
		fh, err := os.OpenFile(filepath.Join(dir, ses.ID+".jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, err = fh.Write(append(snapshot, '\n'))
		fh.Close()
		if err != nil {
			t.Fatal(err)
		}
	}

	s := NewServer(config.DefaultConfig())
	s.SetChatBridge(&mockChatBridge{})
	s.SetFleetSource(newConsoleFleet(t))
	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	ws := dialFleetWS(t, srv, s, "")
	defer ws.Close()
	expectFrame(t, ws, "queue")
	drainFleetReplay(t, ws)

	// No store on the server: unavailable.
	writeWS(t, ws, map[string]interface{}{"type": "session_search", "query": "login"})
	errFrame := expectError(t, ws)
	if errFrame["action"] != "session_search" || !strings.Contains(frameString(errFrame, "error"), "not available") {
		t.Fatalf("no-store error = %v", errFrame)
	}
	// An explicit lister is the source.
	s.SetSessionLister(store)

	search := func(act map[string]interface{}) []map[string]interface{} {
		t.Helper()
		writeWS(t, ws, act)
		res := lastOf(framesUntilAll(t, ws, wsSessionSearchResult), wsSessionSearchResult)
		if want, _ := act["request_id"].(string); want != "" && res["request_id"] != want {
			t.Fatalf("request_id = %v, want %v", res["request_id"], want)
		}
		rows, _ := res["sessions"].([]interface{})
		out := make([]map[string]interface{}, 0, len(rows))
		for _, r := range rows {
			if m, ok := r.(map[string]interface{}); ok {
				out = append(out, m)
			}
		}
		if res["count"] != float64(len(out)) {
			t.Fatalf("count %v vs %d rows", res["count"], len(out))
		}
		return out
	}
	ids := func(rows []map[string]interface{}) string {
		var out []string
		for _, r := range rows {
			out = append(out, fmt.Sprintf("%s(%s)", r["session_id"], r["workspace"]))
		}
		return strings.Join(out, ",")
	}

	// Title hit; the child runs that also mention login are hidden.
	rows := search(map[string]interface{}{"type": "session_search", "query": "login", "request_id": "r1"})
	if ids(rows) != fmt.Sprintf("%s(/ws-a)", login.ID) {
		t.Fatalf("login search = %s", ids(rows))
	}
	if rows[0]["title"] != "Fix login bug" || rows[0]["snippet"] != "the login page crashes on an empty password" {
		t.Fatalf("first row = %v", rows[0])
	}
	// Transcript-only keyword.
	if got := ids(search(map[string]interface{}{"type": "session_search", "query": "tokenizer"})); got != fmt.Sprintf("%s(/ws-b)", parser.ID) {
		t.Fatalf("tokenizer search = %s", got)
	}
	// Workspace filter, no query: the most recent sessions of that workspace.
	if got := ids(search(map[string]interface{}{"type": "session_search", "workspace": "ws-b"})); got != fmt.Sprintf("%s(/ws-b)", parser.ID) {
		t.Fatalf("ws-b search = %s", got)
	}
	// No query, no filter: the two top-level sessions, never the child runs.
	rows = search(map[string]interface{}{"type": "session_search"})
	if len(rows) != 2 {
		t.Fatalf("unfiltered search = %s", ids(rows))
	}
	for _, r := range rows {
		if r["session_id"] == "sa-1" || strings.Contains(frameString(r, "title"), "child") {
			t.Fatalf("a child run was offered: %v", r)
		}
	}
	// Limit.
	if got := search(map[string]interface{}{"type": "session_search", "limit": 1}); len(got) != 1 {
		t.Fatalf("limit 1 returned %d rows", len(got))
	}
}

// blockingLister is a SessionLister over a slow store: List reports that it
// started, then waits for release.
type blockingLister struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (l *blockingLister) List() ([]*session.Session, error) {
	l.once.Do(func() { close(l.started) })
	<-l.release
	return nil, nil
}

func (l *blockingLister) SearchSessions(string, int) ([]session.SearchResult, error) { return nil, nil }
func (l *blockingLister) RecentMessages(string, int) []session.RecentMessage         { return nil }

// session_search runs off the socket's read loop (P2): the search walks every
// session (and every transcript for a keyword), so a slow store must not stall
// the frames and answers the same socket gets meanwhile - the Room post below
// is acknowledged while the search still waits, and the result follows once the
// store answers.
func TestE2EFleetConsoleSessionSearchOffReadLoop(t *testing.T) {
	s := NewServer(config.DefaultConfig())
	s.SetChatBridge(&mockChatBridge{})
	f := newConsoleFleet(t)
	s.SetFleetSource(f)
	f.SetEventSink(s.EmitFleetEvent)
	lister := &blockingLister{started: make(chan struct{}), release: make(chan struct{})}
	s.SetSessionLister(lister)
	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	ws := dialFleetWS(t, srv, s, "")
	defer ws.Close()
	expectFrame(t, ws, "queue")
	drainFleetReplay(t, ws)

	writeWS(t, ws, map[string]interface{}{"type": "session_search", "query": "login", "request_id": "slow"})
	select {
	case <-lister.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the search never reached the store")
	}
	writeWS(t, ws, map[string]interface{}{"type": "room_post", "text": "still here"})
	frames := framesUntilAll(t, ws, wsFleetAck)
	if ack := lastOf(frames, wsFleetAck); ack["action"] != "room_post" {
		t.Fatalf("the Room post waited behind the search: %v", frames)
	}
	if findFrame(frames, wsSessionSearchResult, nil) != nil {
		t.Fatalf("the search answered before the store did: %v", frames)
	}
	close(lister.release)
	res := lastOf(framesUntilAll(t, ws, wsSessionSearchResult), wsSessionSearchResult)
	if res["request_id"] != "slow" || res["count"] != float64(0) {
		t.Fatalf("released search = %v", res)
	}
}

// board_action applies the human's Board actions as the TUI's Board panel:
// accept (note), reopen (note), reassign (the new owner is woken with a Room
// mention), delegate acceptance, drop plan; the Board's refusals travel
// verbatim (a stale revision, a bad transition); every mutation is announced.
func TestE2EFleetConsoleBoardActions(t *testing.T) {
	s := NewServer(config.DefaultConfig())
	s.SetChatBridge(&mockChatBridge{})
	f := newConsoleFleet(t)
	s.SetFleetSource(f)
	f.SetEventSink(s.EmitFleetEvent)
	b := f.Board()
	plan, err := b.CreatePlan("login", "ship login", "alice", []peers.TaskSpec{
		{Title: "t1", Owner: "alice"}, {Title: "t2", Owner: "alice"}, {Title: "t3"}})
	if err != nil {
		t.Fatal(err)
	}
	// t1 and t2 delivered, t3 unassigned.
	for _, id := range []string{"t-1", "t-2"} {
		p, _ := b.Plan(plan.ID)
		if _, err := b.StartTask(plan.ID, p.Rev, id, "alice"); err != nil {
			t.Fatal(err)
		}
		p, _ = b.Plan(plan.ID)
		if _, err := b.DoneTask(plan.ID, p.Rev, id, "alice", "done "+id, "tests"); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	ws := dialFleetWS(t, srv, s, "")
	defer ws.Close()
	expectFrame(t, ws, "queue")
	drainFleetReplay(t, ws)

	// act sends a board action and waits for its ack and the board_update
	// (the announcement rides a sink goroutine: it may land on either side
	// of the synchronous ack).
	act := func(a map[string]interface{}) (map[string]interface{}, []map[string]interface{}) {
		t.Helper()
		writeWS(t, ws, a)
		frames := framesUntilAll(t, ws, wsFleetAck, "board_update")
		if upd := findFrame(frames, "board_update", func(fr map[string]interface{}) bool { return fr["reason"] == "change" }); upd == nil {
			t.Fatalf("no board_update (change) after %v: %v", a, frames)
		}
		return lastOf(frames, wsFleetAck), frames
	}
	task := func(id string) peers.Task {
		t.Helper()
		p, err := b.Plan(plan.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, tk := range p.Tasks {
			if tk.ID == id {
				return tk
			}
		}
		t.Fatalf("task %s not found", id)
		return peers.Task{}
	}

	ack, _ := act(map[string]interface{}{"type": "board_action", "op": "accept", "plan_id": plan.ID, "task_id": "t-1", "note": "ship it"})
	if p, _ := b.Plan(plan.ID); ack["op"] != "accept" || ack["plan_id"] != plan.ID || ack["rev"] != float64(p.Rev) {
		t.Fatalf("accept ack = %v (plan rev now %d)", ack, p.Rev)
	}
	if tk := task("t-1"); tk.State != peers.TaskAccepted || tk.Note != "ship it" {
		t.Fatalf("t-1 = %+v", tk)
	}
	// Accepting again is a bad transition, verbatim.
	writeWS(t, ws, map[string]interface{}{"type": "board_action", "op": "accept", "plan_id": plan.ID, "task_id": "t-1"})
	if errFrame := expectError(t, ws); errFrame["action"] != "board_action" || !strings.Contains(frameString(errFrame, "error"), "invalid task transition") {
		t.Fatalf("second accept = %v", errFrame)
	}

	ack, _ = act(map[string]interface{}{"type": "board_action", "op": "reopen", "plan_id": plan.ID, "task_id": "t-2", "note": "needs tests"})
	if p, _ := b.Plan(plan.ID); ack["op"] != "reopen" || ack["rev"] != float64(p.Rev) {
		t.Fatalf("reopen ack = %v (plan rev now %d)", ack, p.Rev)
	}
	if tk := task("t-2"); tk.State != peers.TaskActive || tk.Note != "needs tests" || tk.Owner != "alice" {
		t.Fatalf("t-2 = %+v", tk)
	}

	// Reassign the unassigned t3 to bob: the mention is posted as the human,
	// in English and Chinese (P2: an agent of either language reads it).
	ack, frames := act(map[string]interface{}{"type": "board_action", "op": "reassign", "plan_id": plan.ID, "task_id": "t-3", "owner": "bob"})
	if ack["op"] != "reassign" || ack["task_id"] != "t-3" {
		t.Fatalf("reassign ack = %v", ack)
	}
	if tk := task("t-3"); tk.State != peers.TaskAssigned || tk.Owner != "bob" {
		t.Fatalf("t-3 = %+v", tk)
	}
	isMention := func(fr map[string]interface{}) bool {
		return strings.HasPrefix(frameString(fr, "text"), "@bob ") && fr["from"] == peers.Human
	}
	post := findFrame(frames, "room_post", isMention)
	if post == nil {
		// The mention rides its own sink goroutine: it may land after the ack.
		post = waitFrame(t, ws, "room_post", isMention)
	}
	if text := frameString(post, "text"); !strings.Contains(text, "reassigned to you") || !strings.Contains(text, "改派给你") {
		t.Fatalf("reassign mention is not bilingual: %q", text)
	}
	writeWS(t, ws, map[string]interface{}{"type": "board_action", "op": "reassign", "plan_id": plan.ID, "task_id": "t-3", "owner": "ghost"})
	if errFrame := expectError(t, ws); errFrame["agent"] != "ghost" || !strings.Contains(frameString(errFrame, "error"), "unknown agent") {
		t.Fatalf("reassign to unknown = %v", errFrame)
	}

	// Delegate acceptance to the coordinator, then drop the plan.
	act(map[string]interface{}{"type": "board_action", "op": "delegate", "plan_id": plan.ID})
	if p, _ := b.Plan(plan.ID); p.Acceptance != peers.AcceptByCoordinator {
		t.Fatalf("acceptance = %s", p.Acceptance)
	}
	// A stale revision is the Board's conflict, verbatim.
	writeWS(t, ws, map[string]interface{}{"type": "board_action", "op": "drop_plan", "plan_id": plan.ID, "rev": 1})
	if errFrame := expectError(t, ws); !strings.Contains(frameString(errFrame, "error"), "revision conflict") {
		t.Fatalf("stale rev = %v", errFrame)
	}
	act(map[string]interface{}{"type": "board_action", "op": "drop_plan", "plan_id": plan.ID})
	if p, _ := b.Plan(plan.ID); p.State != peers.PlanDropped {
		t.Fatalf("plan state = %s", p.State)
	}
	// Validation: unknown op, missing ids, unknown plan.
	for _, a := range []map[string]interface{}{
		{"type": "board_action", "op": "explode", "plan_id": plan.ID},
		{"type": "board_action", "op": "accept"},
		{"type": "board_action", "op": "accept", "plan_id": plan.ID},
		{"type": "board_action", "op": "accept", "plan_id": "nope", "task_id": "t-1"},
	} {
		writeWS(t, ws, a)
		if errFrame := expectError(t, ws); errFrame["action"] != "board_action" {
			t.Fatalf("%v: error = %v", a, errFrame)
		}
	}
}

// catch_up asks the addressed agent, or - as the TUI does without one - the
// Room host when it exists, else every agent for a progress line.
func TestE2EFleetConsoleCatchUp(t *testing.T) {
	s := NewServer(config.DefaultConfig())
	s.SetChatBridge(&mockChatBridge{})
	f := newConsoleFleet(t)
	runners := map[string]*consoleRunner{"alice": {}, "bob": {}, "room": {}}
	f.Build = func(spec peers.AgentSpec) (peers.Runner, error) { return runners[spec.Name], nil }
	s.SetFleetSource(f)
	f.SetEventSink(s.EmitFleetEvent)
	// alice and bob get runtimes through the fleet's own spawn path (a rebuild
	// of their roster entries): Direct needs a runner.
	for _, name := range []string{"alice", "bob"} {
		if _, err := f.Close(name, peers.Human, true); err != nil {
			t.Fatal(err)
		}
		spec := peers.AgentSpec{Name: name, Role: "dev", Workspace: "/ws/" + name, SpawnedBy: peers.Human}
		if _, err := f.SpawnBuilt(spec, "glm-5"); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	ws := dialFleetWS(t, srv, s, "")
	defer ws.Close()
	expectFrame(t, ws, "queue")
	drainFleetReplay(t, ws)

	writeWS(t, ws, map[string]interface{}{"type": "catch_up", "agent": "alice"})
	ack := lastOf(framesUntilAll(t, ws, wsFleetAck), wsFleetAck)
	if ack["action"] != "catch_up" || ack["agent"] != "alice" {
		t.Fatalf("catch_up ack = %v", ack)
	}
	if got := runners["alice"].texts(); len(got) != 1 || got[0] != fleetCatchUpAgentPrompt {
		t.Fatalf("alice got %q", got)
	}
	writeWS(t, ws, map[string]interface{}{"type": "catch_up", "agent": "ghost"})
	if errFrame := expectError(t, ws); errFrame["agent"] != "ghost" || !strings.Contains(frameString(errFrame, "error"), "unknown agent") {
		t.Fatalf("catch_up unknown = %v", errFrame)
	}

	// No Room host yet: every agent is asked (alice again, bob, home).
	writeWS(t, ws, map[string]interface{}{"type": "catch_up"})
	ack = lastOf(framesUntilAll(t, ws, wsFleetAck), wsFleetAck)
	if asked, _ := ack["asked"].([]interface{}); len(asked) != 3 {
		t.Fatalf("asked = %v", ack)
	}
	if got := runners["bob"].texts(); len(got) != 1 || got[0] != fleetCatchUpAgentPrompt {
		t.Fatalf("bob got %q", got)
	}
	if got := runners["alice"].texts(); len(got) != 2 {
		t.Fatalf("alice got %q, want the agent prompt twice", got)
	}
	// With a Room host the bare catch-up asks the host for the digest only.
	if _, err := f.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	writeWS(t, ws, map[string]interface{}{"type": "catch_up"})
	ack = lastOf(framesUntilAll(t, ws, wsFleetAck), wsFleetAck)
	if ack["agent"] != peers.NameRoom {
		t.Fatalf("catch_up with a host = %v", ack)
	}
	if got := runners["room"].texts(); len(got) != 1 || got[0] != fleetCatchUpRoomPrompt {
		t.Fatalf("room host got %q", got)
	}
	if got := runners["alice"].texts(); len(got) != 2 {
		t.Fatalf("alice must not be asked again when the host exists, got %q", got)
	}
}

// A user_message with an agent goes to that agent through the fleet (never
// through the host's chat bridge) and the ack names the agent; an unknown
// agent and a host without a fleet are refused; a message without an agent
// is today's chat.
func TestE2EFleetConsolePerAgentPrompt(t *testing.T) {
	s := NewServer(config.DefaultConfig())
	bridge := &mockChatBridge{}
	s.SetChatBridge(bridge)
	f, err := peers.NewFleet(peers.FleetConfig{HostWorkspace: "/host/ws", RoomDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Add(&peers.Agent{Name: "home", Role: "main", Workspace: "/host/ws", Home: true, Status: peers.StatusIdle}, nil); err != nil {
		t.Fatal(err)
	}
	alice := &consoleRunner{}
	s.SetFleetSource(f)
	f.SetEventSink(s.EmitFleetEvent)
	if _, err := f.Spawn(peers.AgentSpec{Name: "alice", Role: "dev", Workspace: "/ws/alice", SpawnedBy: peers.Human}, alice, "glm-5"); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	ws := dialFleetWS(t, srv, s, "")
	defer ws.Close()
	expectFrame(t, ws, "queue")
	drainFleetReplay(t, ws)

	writeWS(t, ws, map[string]interface{}{"type": "user_message", "text": "please review the PR", "agent": "alice"})
	ack := expectFrame(t, ws, "user_ack")
	if ack["agent"] != "alice" || ack["text"] != "please review the PR" {
		t.Fatalf("user_ack = %v", ack)
	}
	if got := alice.texts(); len(got) != 1 || got[0] != "please review the PR" {
		t.Fatalf("alice got %q", got)
	}
	for _, m := range f.Room().Messages() {
		if m.From == peers.Human {
			t.Fatalf("a direct prompt is not posted in the Room: %+v", m)
		}
	}
	bridge.mu.Lock()
	content := bridge.lastContent
	bridge.mu.Unlock()
	if content != nil {
		t.Fatalf("a per-agent prompt reached the host bridge: %v", content)
	}

	writeWS(t, ws, map[string]interface{}{"type": "user_message", "text": "hi", "agent": "ghost"})
	if errFrame := expectError(t, ws); errFrame["agent"] != "ghost" || !strings.Contains(frameString(errFrame, "error"), "unknown agent") {
		t.Fatalf("unknown agent prompt = %v", errFrame)
	}
	// Images need the Room.
	writeWS(t, ws, map[string]interface{}{"type": "user_message", "text": "look", "agent": "alice",
		"images": []map[string]string{{"mime": "image/png", "data": "aGVsbG8="}}})
	if errFrame := expectError(t, ws); !strings.Contains(frameString(errFrame, "error"), "images") {
		t.Fatalf("image prompt = %v", errFrame)
	}
	// Without an agent the bridge gets the message as before.
	writeWS(t, ws, map[string]interface{}{"type": "user_message", "text": "plain"})
	expectFrame(t, ws, "user_ack")
	bridge.mu.Lock()
	content = bridge.lastContent
	bridge.mu.Unlock()
	if len(content) != 1 || content[0].Text != "plain" {
		t.Fatalf("plain message went to the bridge as %v", content)
	}

	// No fleet: an addressed prompt is refused, not sent to the bridge.
	s.SetFleetSource(nil)
	writeWS(t, ws, map[string]interface{}{"type": "user_message", "text": "hi", "agent": "alice"})
	if errFrame := expectError(t, ws); !strings.Contains(frameString(errFrame, "error"), "not available") {
		t.Fatalf("no-fleet prompt = %v", errFrame)
	}
}

// GET /api/fleet and /api/fleet/board load the roster, the focus, the cursor
// and the full plans on demand; without a fleet they say so.
func TestFleetHTTPSnapshotAndBoard(t *testing.T) {
	s := NewServer(config.DefaultConfig())
	s.SetChatBridge(&mockChatBridge{})
	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	get := func(path string) (int, map[string]interface{}) {
		t.Helper()
		resp, err := authGet(srv.URL+path, s.Token())
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var body map[string]interface{}
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return resp.StatusCode, body
	}

	code, body := get("/api/fleet")
	if code != 200 || body["available"] != false {
		t.Fatalf("no fleet: %d %v", code, body)
	}
	if code, body = get("/api/fleet/board"); code != 404 {
		t.Fatalf("no fleet board: %d %v", code, body)
	}

	f := newConsoleFleet(t)
	s.SetFleetSource(f)
	f.SetEventSink(s.EmitFleetEvent)
	if _, err := f.Room().Post(peers.Human, "m1", peers.KindPost); err != nil {
		t.Fatal(err)
	}
	if err := f.SetFocus("alice"); err != nil {
		t.Fatal(err)
	}
	b := f.Board()
	if _, err := b.CreatePlan("login", "ship login", "alice", []peers.TaskSpec{{Title: "t1", Owner: "alice"}}); err != nil {
		t.Fatal(err)
	}

	code, body = get("/api/fleet")
	if code != 200 || body["available"] != true {
		t.Fatalf("snapshot: %d %v", code, body)
	}
	if body["focus"] != "alice" || body["cursor"] != "room=1" || body["host_workspace"] != "/host/ws" {
		t.Fatalf("snapshot fields = %v", body)
	}
	agents, _ := body["agents"].([]interface{})
	if len(agents) != 3 {
		t.Fatalf("agents = %v", agents)
	}
	first, _ := agents[0].(map[string]interface{})
	if first["name"] != "home" || first["workspace"] != "/host/ws" || first["model"] != "glm-5" || first["status"] != "idle" || first["home"] != true {
		t.Fatalf("first agent = %v", first)
	}

	code, body = get("/api/fleet/board")
	if code != 200 {
		t.Fatalf("board: %d %v", code, body)
	}
	plans, _ := body["plans"].([]interface{})
	if len(plans) != 1 {
		t.Fatalf("plans = %v", body)
	}
	plan, _ := plans[0].(map[string]interface{})
	if plan["id"] == "" || plan["subject"] != "login" || plan["acceptance"] != peers.AcceptByHuman || plan["rev"] == nil {
		t.Fatalf("plan = %v", plan)
	}
	tasks, _ := plan["tasks"].([]interface{})
	if len(tasks) != 1 {
		t.Fatalf("tasks = %v", plan["tasks"])
	}
	if tk, _ := tasks[0].(map[string]interface{}); tk["title"] != "t1" || tk["owner"] != "alice" || tk["state"] != peers.TaskAssigned {
		t.Fatalf("task = %v", tasks[0])
	}
}

// room_mode from the UI (the Room mode switch and the rename box): the
// replay leads with room_meta; on brings the Room host up beside home and
// the on-meta reaches the client, name renames the Room, off closes it and
// the reset meta leads the closing notice; neither field is refused.
func TestE2EFleetConsoleRoomMode(t *testing.T) {
	s := NewServer(config.DefaultConfig())
	s.SetChatBridge(&mockChatBridge{})
	f := newConsoleFleet(t)
	f.Build = func(peers.AgentSpec) (peers.Runner, error) { return &consoleRunner{}, nil }
	s.SetFleetSource(f)
	f.SetEventSink(s.EmitFleetEvent)
	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	ws := dialFleetWS(t, srv, s, "")
	defer ws.Close()
	expectFrame(t, ws, "queue")
	replay := framesUntilAll(t, ws, wsFleetReplayDone)
	if first := replay[0]; first["type"] != "room_meta" || first["gen"] != float64(0) || first["on"] == true {
		t.Fatalf("the replay must lead with room_meta: %v", first)
	}

	writeWS(t, ws, map[string]interface{}{"type": "room_mode", "on": true})
	frames := framesUntilAll(t, ws, wsFleetAck, "room_meta")
	ack := lastOf(frames, wsFleetAck)
	if ack["action"] != "room_mode" || frameString(ack, "note") != "room mode on" || !f.RoomOn() {
		t.Fatalf("on ack = %v (on %v)", ack, f.RoomOn())
	}
	assertFrameIn(t, frames, "room_meta", func(fr map[string]interface{}) bool { return fr["on"] == true })

	writeWS(t, ws, map[string]interface{}{"type": "room_mode", "name": "nova"})
	frames = framesUntilAll(t, ws, wsFleetAck, "room_meta")
	ack = lastOf(frames, wsFleetAck)
	if frameString(ack, "note") != "named nova" || f.RoomName() != "nova" {
		t.Fatalf("rename ack = %v (name %q)", ack, f.RoomName())
	}
	assertFrameIn(t, frames, "room_meta", func(fr map[string]interface{}) bool { return fr["name"] == "nova" && fr["on"] == true })

	writeWS(t, ws, map[string]interface{}{"type": "room_mode", "on": false})
	frames = framesUntilAll(t, ws, wsFleetAck, "room_meta", "room_post")
	ack = lastOf(frames, wsFleetAck)
	if frameString(ack, "note") != "room closed" || f.RoomOn() {
		t.Fatalf("off ack = %v (on %v)", ack, f.RoomOn())
	}
	reset := findFrame(frames, "room_meta", func(fr map[string]interface{}) bool { return fr["reset"] == true })
	if reset == nil || reset["gen"] != float64(1) || reset["on"] == true || reset["name"] != nil || reset["floor"].(float64) < 1 {
		t.Fatalf("reset meta = %v", reset)
	}
	// The closing notice is the first message of the new log: its cursor is
	// above the reset's floor, whatever order the frames arrived in (the
	// socket delivers each state frame from its own goroutine).
	notice := findFrame(frames, "room_post", func(fr map[string]interface{}) bool {
		return strings.Contains(frameString(fr, "text"), "Room mode is off")
	})
	if notice == nil || notice["cursor"].(float64) <= reset["floor"].(float64) {
		t.Fatalf("the closing notice = %v (floor %v)", notice, reset["floor"])
	}

	writeWS(t, ws, map[string]interface{}{"type": "room_mode"})
	errFrame := expectError(t, ws)
	if !strings.Contains(frameString(errFrame, "error"), "needs on or name") {
		t.Fatalf("empty room_mode = %v", errFrame)
	}
}
