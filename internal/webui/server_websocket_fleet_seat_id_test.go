package webui

// Seat ids through the WebUI (owner ruling 2027-01-01, option B): the browser
// names a seat by its LAN identity - the roster snapshot and the Board detail
// carry it (seat_id / the rendered owners), and every action that takes an
// agent accepts it (room_post, fleet_focus, board reassign, agent_close): the
// server resolves it to the roster name the fleet keys on, and what it posts
// back shows the id.

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/peers"
)

func TestE2EFleetConsoleSeatIDs(t *testing.T) {
	s := NewServer(config.DefaultConfig())
	s.SetChatBridge(&mockChatBridge{})
	f, err := peers.NewFleet(peers.FleetConfig{HostWorkspace: "/host/ws", RoomDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewFleet: %v", err)
	}
	// bob carries a LAN identity (what the host wires from hub.SeatIdentityOf):
	// its id is DapperPanda_developer_agent; alice and home have none and show
	// as their names.
	f.SetLANIdentity(func(agent string) (string, string, bool) {
		if agent != "bob" {
			return "", "", false
		}
		return "DapperPanda", "developer", true
	})
	bob := &consoleRunner{}
	for _, a := range []*peers.Agent{
		{Name: "home", Role: "main", Workspace: "/host/ws", Model: "glm-5", Home: true, Status: peers.StatusIdle},
		{Name: "alice", Role: "dev", Workspace: "/ws/alice", Model: "glm-5", Status: peers.StatusIdle},
		{Name: "bob", Role: "dev", Workspace: "/ws/bob", Status: peers.StatusIdle},
	} {
		var r peers.Runner
		if a.Name == "bob" {
			r = bob
		}
		if err := f.Add(a, r); err != nil {
			t.Fatalf("Add %s: %v", a.Name, err)
		}
	}
	s.SetFleetSource(f)
	f.SetEventSink(s.EmitFleetEvent)
	b := f.Board()
	plan, err := b.CreatePlan("login", "ship login", "alice", []peers.TaskSpec{{Title: "t1", Owner: "alice"}, {Title: "t2", Owner: "bob"}, {Title: "t3"}})
	if err != nil {
		t.Fatal(err)
	}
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

	// The roster snapshot: every row keyed by its roster name, the seat's id
	// beside it (what the browser shows).
	_, body := get("/api/fleet")
	agents, _ := body["agents"].([]interface{})
	if len(agents) != 3 {
		t.Fatalf("agents = %v", agents)
	}
	byName := map[string]map[string]interface{}{}
	for _, a := range agents {
		row, ok := a.(map[string]interface{})
		if !ok {
			t.Fatalf("agent row = %v", a)
		}
		name, _ := row["name"].(string)
		byName[name] = row
	}
	if byName["bob"]["seat_id"] != "DapperPanda_developer_agent" {
		t.Fatalf("bob's row must carry its seat id: %v", byName["bob"])
	}
	if _, has := byName["alice"]["seat_id"]; has {
		t.Fatalf("a seat without an identity carries no seat_id: %v", byName["alice"])
	}
	// The Board detail renders owners and the coordinator by their ids; the
	// Board itself keeps the roster names.
	_, body = get("/api/fleet/board")
	raw, _ := json.Marshal(body)
	if !strings.Contains(string(raw), `"owner":"DapperPanda_developer_agent"`) || strings.Contains(string(raw), `"owner":"bob"`) || !strings.Contains(string(raw), `"coordinator":"alice"`) {
		t.Fatalf("the board detail must name seats by their ids: %s", raw)
	}
	if p, _ := b.Plan(plan.ID); p.Tasks[1].Owner != "bob" {
		t.Fatalf("the Board keeps the roster name, got %q", p.Tasks[1].Owner)
	}

	ws := dialFleetWS(t, srv, s, "")
	defer ws.Close()
	expectFrame(t, ws, "queue")
	drainFleetReplay(t, ws)

	// A Room post addressed by the seat id wakes the seat and its digest names
	// it by the id.
	writeWS(t, ws, map[string]interface{}{"type": "room_post", "agent": "DapperPanda_developer_agent", "text": "status?"})
	frames := framesUntilAll(t, ws, wsFleetAck, "room_post")
	if ack := lastOf(frames, wsFleetAck); ack["action"] != "room_post" {
		t.Fatalf("room_post ack = %v", ack)
	}
	if post := findFrame(frames, "room_post", func(fr map[string]interface{}) bool { return fr["from"] == peers.Human }); post == nil || !strings.HasPrefix(frameString(post, "text"), "@DapperPanda_developer_agent status?") {
		t.Fatalf("the post must mention the seat by its id: %v", post)
	}
	bobTexts := func() []string {
		bob.mu.Lock()
		defer bob.mu.Unlock()
		return append([]string(nil), bob.submitted...)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && len(bobTexts()) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if got := bobTexts(); len(got) == 0 || !strings.HasPrefix(got[0], "[Room] DapperPanda_developer_agent was woken") {
		t.Fatalf("the seat must be woken by its id, got %q", got)
	}

	// Reassign by the seat id: the Board keeps the roster name, the wake row
	// mentions the id.
	writeWS(t, ws, map[string]interface{}{"type": "board_action", "op": "reassign", "plan_id": plan.ID, "task_id": "t-3", "owner": "dapperpanda_developer"})
	frames = framesUntilAll(t, ws, wsFleetAck, "board_update")
	if ack := lastOf(frames, wsFleetAck); ack["op"] != "reassign" {
		t.Fatalf("reassign ack = %v", ack)
	}
	if p, _ := b.Plan(plan.ID); p.Tasks[2].Owner != "bob" || p.Tasks[2].State != peers.TaskAssigned {
		t.Fatalf("reassign by the composite must land on the roster name: %+v", p.Tasks[2])
	}
	isMention := func(fr map[string]interface{}) bool {
		return strings.HasPrefix(frameString(fr, "text"), "@DapperPanda_developer_agent ") && fr["from"] == peers.Human
	}
	post := findFrame(frames, "room_post", isMention)
	if post == nil {
		post = waitFrame(t, ws, "room_post", isMention)
	}
	if text := frameString(post, "text"); !strings.Contains(text, "reassigned to you") {
		t.Fatalf("the reassign row must mention the seat by its id: %q", text)
	}

	// Focus and close by the seat id.
	writeWS(t, ws, map[string]interface{}{"type": "fleet_focus", "agent": "DapperPanda_developer_agent"})
	frames = framesUntilAll(t, ws, wsFleetAck, "fleet_focus")
	if fr := lastOf(frames, "fleet_focus"); fr["agent"] != "bob" || f.Focus() != "bob" {
		t.Fatalf("focus by seat id must land on the roster name: %v / %q", fr, f.Focus())
	}
	// bob is working since its wake: the close is forced (the browser's
	// second click sends force).
	writeWS(t, ws, map[string]interface{}{"type": "agent_close", "agent": "DapperPanda_developer_agent", "force": true})
	frames = framesUntilAll(t, ws, wsFleetAck, "agent_status")
	if ack := lastOf(frames, wsFleetAck); ack["action"] != "agent_close" || ack["pending"] != false {
		t.Fatalf("close ack = %v", ack)
	}
	if _, ok := f.Agent("bob"); ok {
		t.Fatal("close by seat id must close the seat")
	}
	// The left row names the seat by its id.
	if msgs := f.Room().Since(0); len(msgs) == 0 || !strings.HasSuffix(msgs[len(msgs)-1].Text, "DapperPanda_developer_agent left (by human)") {
		t.Fatalf("the left row must name the seat by its id: %+v", msgs[len(msgs)-1])
	}
}
