package tool

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/peers"
)

// Seat ids through the tools (owner ruling 2027-01-01, option B): every tool
// that takes an agent id accepts the seat's id (its LAN agent nick or its
// nick_role composite) and resolves it to the roster name the fleet keys on;
// every result and Room row names agents by that id, never by the roster name.
// The fake's seat ids stand in for the host's hook (peers.SeatID).

// seatIDRegistries is boardRegistries with seat ids: init-4 is known as
// DapperPanda_developer_agent (DapperPanda/developer).
func seatIDRegistries(t *testing.T, names ...string) (*fakeFleet, map[string]*Registry) {
	t.Helper()
	f, regs := boardRegistries(t, names...)
	f.ids = map[string]string{"init-4": "DapperPanda_developer_agent", "home": "asc_dev_agent"}
	return f, regs
}

func TestPeerToolsAcceptSeatIDsAndShowThem(t *testing.T) {
	f, regs := seatIDRegistries(t, "home", "init-4", "room")
	home := regs["home"]

	// peer_ask by the seat id (agent nick) and by the composite: the fleet
	// gets the roster name.
	f.askOut = peers.AskOutcome{Question: peers.Message{ID: 5}, Reply: &peers.Message{ID: 6, From: "init-4", Text: "yes, green"}}
	res := runPeersTool(t, home, "peer_ask", `{"agent":"DapperPanda_developer_agent","text":"does the build pass?"}`)
	var ask map[string]any
	if err := json.Unmarshal([]byte(res.Content), &ask); err != nil || res.IsError {
		t.Fatalf("peer_ask by seat id = %s (%v)", res.Content, err)
	}
	if ask["reply_from"] != "DapperPanda_developer_agent" {
		t.Fatalf("the reply's speaker is the seat id, got %v", ask["reply_from"])
	}
	res = runPeersTool(t, home, "peer_ask", `{"agent":"dapperpanda_developer","text":"and the tests?"}`)
	if res.IsError {
		t.Fatalf("peer_ask by the composite = %s", res.Content)
	}
	f.mu.Lock()
	peersAsked := []string{f.askCalls[0].peer, f.askCalls[1].peer}
	f.mu.Unlock()
	if peersAsked[0] != "init-4" || peersAsked[1] != "init-4" {
		t.Fatalf("the fleet must be asked for the roster name, got %v", peersAsked)
	}
	// An unknown id is still refused by name.
	res = runPeersTool(t, home, "peer_ask", `{"agent":"GhostPanda_developer_agent","text":"anyone?"}`)
	wantErrResult(t, res, `agent "GhostPanda_developer_agent" not found`)
	// Asking yourself by your own id.
	res = runPeersTool(t, home, "peer_ask", `{"agent":"asc_dev_agent","text":"self?"}`)
	wantErrResult(t, res, "you cannot ask yourself")

	// peer_context by the composite: the row names the agent by its id only.
	f.mu.Lock()
	f.transcript = map[string][]peers.TranscriptItem{"init-4": {}, "home": {}}
	f.mu.Unlock()
	res = runPeersTool(t, home, "peer_context", `{"agent":"DapperPanda_developer"}`)
	if res.IsError || !strings.Contains(res.Content, `"name":"DapperPanda_developer_agent"`) || strings.Contains(res.Content, "init-4") || strings.Contains(res.Content, "seat_id") {
		t.Fatalf("peer_context by the composite must show the seat id only: %s", res.Content)
	}

	// room_say: a mention of a seat id is known (no unknown_mentions), and
	// the digest of room_history names the speakers by their ids.
	res = runPeersTool(t, home, "room_say", `{"text":"@DapperPanda_developer_agent over to you"}`)
	if res.IsError || strings.Contains(res.Content, "unknown_mentions") {
		t.Fatalf("a seat id mention is known: %s", res.Content)
	}
	f.mu.Lock()
	f.histMsgs = []peers.Message{{From: "init-4", Kind: peers.KindPost, Text: "@asc_dev_agent the lock order is fine"}, {From: "human", Kind: peers.KindPost, Text: "thanks"}}
	f.mu.Unlock()
	res = runPeersTool(t, home, "room_history", `{}`)
	if res.IsError || !strings.Contains(res.Content, `DapperPanda_developer_agent: @asc_dev_agent the lock order is fine`) || !strings.Contains(res.Content, `human: thanks`) || strings.Contains(res.Content, "init-4") {
		t.Fatalf("room_history must render the speakers by their ids: %s", res.Content)
	}

	// agent_spawn: the result names the agent by its id.
	f.mu.Lock()
	f.spawned = &peers.Agent{Name: "init-5", Role: "main", Workspace: "/ws/init-5"}
	f.mu.Unlock()
	f.ids["init-5"] = "CleverOtter_main_agent"
	res = runPeersTool(t, home, "agent_spawn", `{"role":"main","charter":"do the thing","name":"init-5"}`)
	if res.IsError || !strings.Contains(res.Content, `"name":"CleverOtter_main_agent"`) || strings.Contains(res.Content, `"name":"init-5"`) {
		t.Fatalf("agent_spawn must name the agent by its id: %s", res.Content)
	}

	// agent_close takes the seat id (the fleet resolves it).
	res = runPeersTool(t, home, "agent_close", `{"agent":"DapperPanda_developer_agent"}`)
	if res.IsError {
		t.Fatalf("agent_close by seat id = %s", res.Content)
	}
}

func TestBoardToolsAcceptSeatIDsAndShowThem(t *testing.T) {
	f, regs := seatIDRegistries(t, "home", "init-4", "reviewer")
	home := regs["home"]
	// The reviewer has no identity hook entry: it shows as its roster name.
	created := decodeMap(t, runPeersTool(t, home, "plan_create", `{"subject":"ship login","coordinator":"DapperPanda_developer_agent","tasks":[{"title":"write the form","owner":"dapperpanda_developer"},{"title":"wire the API","owner":"reviewer"}]}`))
	planID, _ := created["plan_id"].(string)
	if created["coordinator"] != "DapperPanda_developer_agent" {
		t.Fatalf("the coordinator shows as its seat id: %v", created)
	}
	// The Board keeps roster names.
	p, err := f.board.Plan(planID)
	if err != nil {
		t.Fatal(err)
	}
	if p.Coordinator != "init-4" || p.Tasks[0].Owner != "init-4" || p.Tasks[1].Owner != "reviewer" || p.Tasks[0].State != peers.TaskAssigned {
		t.Fatalf("the Board keeps the roster names: %+v", p)
	}
	// The wake rows mention the owners by their ids (what the Room resolves).
	f.mu.Lock()
	said := append([]sayCall(nil), f.said...)
	f.mu.Unlock()
	joined := ""
	for _, s := range said {
		joined += s.text + "\n"
	}
	if !strings.Contains(joined, "@DapperPanda_developer_agent task write the form assigned") || !strings.Contains(joined, "@reviewer task wire the API assigned") {
		t.Fatalf("the assignment rows must mention the owners by their ids:\n%s", joined)
	}
	// plan_list shows the ids.
	listed := runPeersTool(t, home, "plan_list", `{}`)
	if !strings.Contains(listed.Content, `"coordinator":"DapperPanda_developer_agent"`) || !strings.Contains(listed.Content, `"owner":"DapperPanda_developer_agent"`) || strings.Contains(listed.Content, "init-4") {
		t.Fatalf("plan_list must show the seat ids:\n%s", listed.Content)
	}
	// task_assign by the seat id: the result and the wake row name the id.
	assigned := decodeMap(t, runPeersTool(t, home, "task_assign", `{"plan_id":"`+planID+`","title":"review it","owner":"DapperPanda_developer_agent"}`))
	if assigned["owner"] != "DapperPanda_developer_agent" {
		t.Fatalf("task_assign result owner = %v", assigned["owner"])
	}
	p, _ = f.board.Plan(planID)
	if p.Tasks[2].Owner != "init-4" {
		t.Fatalf("task_assign must store the roster name, got %q", p.Tasks[2].Owner)
	}
	// task_done names the coordinator by its id in the delivery row.
	f.mu.Lock()
	f.said = nil
	f.mu.Unlock()
	done := decodeMap(t, runPeersTool(t, regs["init-4"], "task_done", `{"plan_id":"`+planID+`","task_id":"t-1","summary":"form written"}`))
	if done["owner"] != "DapperPanda_developer_agent" {
		t.Fatalf("task_done result owner = %v", done["owner"])
	}
	f.mu.Lock()
	said = append([]sayCall(nil), f.said...)
	f.mu.Unlock()
	if len(said) == 0 || !strings.Contains(said[len(said)-1].text, "@DapperPanda_developer_agent task t-1 delivered") {
		t.Fatalf("the delivery row must mention the coordinator by its id: %+v", said)
	}
}
