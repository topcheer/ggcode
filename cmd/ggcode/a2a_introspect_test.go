package main

// 5b2c: TUI2/daemon minimal A2A introspection. Pins the pure builders and
// the Sources slice without starting an A2A server or an agent loop.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/a2a"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/task"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

func TestA2AChildrenFromMapsAndAttachesEvents(t *testing.T) {
	// nil list + nil source: present-but-empty face, no panic.
	if ch := a2aChildrenFrom(nil, nil); ch == nil || len(ch.Subagents) != 0 {
		t.Fatalf("nil children = %+v", ch)
	}
	direct := []*subagent.SubAgent{
		{ID: "sa-1", Name: "research", Task: "explore", DisplayTask: "Explore repo", Status: subagent.StatusRunning, CurrentTool: "grep", Model: "m", ToolCallCount: 3},
		nil,
	}
	ch := a2aChildrenFrom(direct, nil)
	if len(ch.Subagents) != 1 {
		t.Fatalf("children count = %d want 1: %+v", len(ch.Subagents), ch.Subagents)
	}
	got := ch.Subagents[0]
	if got.ID != "sa-1" || got.Name != "research" || got.TaskHead != "Explore repo" || got.State != "running" || got.CurrentTool != "grep" || got.ToolCalls != 3 {
		t.Fatalf("child = %+v", got)
	}
	if got.Events != nil {
		t.Fatalf("nil source must not attach events: %+v", got.Events)
	}

	// Real manager as the event source: live tail reaches the children face.
	mgr := subagent.NewManager(config.SubAgentConfig{})
	defer mgr.Shutdown()
	id := mgr.Spawn("probe", "do something", "", nil, nil)
	mgr.EmitForTest(id, subagent.AgentEvent{Type: subagent.AgentEventText, Text: "planning"})
	live := a2aChildrenFrom(mgr.List(), mgr)
	if len(live.Subagents) != 1 || len(live.Subagents[0].Events) != 1 || !strings.Contains(live.Subagents[0].Events[0].Head, "planning") {
		t.Fatalf("live children = %+v", live.Subagents)
	}
}

func TestA2AInflightFromFiltersRunning(t *testing.T) {
	if a2aInflightFrom(nil) != nil {
		t.Fatal("nil list must yield nil inflight")
	}
	if a2aInflightFrom([]*subagent.SubAgent{{ID: "x", Status: subagent.StatusPending}}) != nil {
		t.Fatal("pending-only list must yield nil inflight")
	}
	started := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	list := []*subagent.SubAgent{
		{ID: "x", Status: subagent.StatusPending},
		{ID: "sa-1", Status: subagent.StatusRunning, Task: "explore repo", CurrentTool: "grep", StartedAt: started},
	}
	inf := a2aInflightFrom(list)
	if inf == nil || inf.Tool != "grep" || inf.ParamsHead != "explore repo" || inf.StartedAt != "2026-12-21T10:00:00Z" {
		t.Fatalf("inflight = %+v", inf)
	}
}

func TestOpenTUIA2ASourcesEmptySeat(t *testing.T) {
	src := openTUIA2ASources(openTUIA2ADeps{})
	snap, err := src.RuntimeSnapshotV3(a2a.SnapshotRequest{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if snap.Children == nil || len(snap.Children.Subagents) != 0 {
		t.Fatalf("children face = %+v", snap.Children)
	}
	if snap.Plan == nil {
		t.Fatal("plan face must be present (empty) rather than omitted")
	}
	if len(snap.Plan.Teams) != 0 || len(snap.Plan.Tasks) != 0 || len(snap.Plan.Todos) != 0 || len(snap.Plan.GoalNodes) != 0 {
		t.Fatalf("empty seat plan = %+v", snap.Plan)
	}
	if snap.Inflight != nil {
		t.Fatalf("empty seat inflight = %+v", snap.Inflight)
	}
	// S6#23: every face is wired; an empty seat presents them empty, not nil.
	if snap.Status == nil || snap.Status.Busy || snap.Conversation == nil || len(snap.Conversation.Turns) != 0 || snap.Activity == nil || snap.Env == nil || snap.Env.Workspace != "" || snap.Schedule == nil || len(snap.Schedule.Crons) != 0 {
		t.Fatalf("empty seat must present the remaining faces empty: %+v", snap)
	}
}

func TestA2APlanFromParts(t *testing.T) {
	statuses := []swarm.TeamStatusInfo{{
		ID: "team-1", Name: "alpha", LeaderID: "leader", TaskCount: 2,
		Teammates: []swarm.TeammateStatusInfo{{Name: "Bob", Status: swarm.TeammateWorking, CurrentTask: "review"}},
	}}
	boards := []swarm.TeamBoardSnapshot{{
		ID: "team-1",
		Tasks: []swarm.TeamBoardTask{
			{ID: "bt-1", Subject: "ship it", Status: "in_progress", Assignee: "Bob"},
		},
	}}
	tasks := []task.Task{{
		ID: "t-1", Subject: "do work", Status: task.StatusInProgress, Owner: "me",
		ActiveForm: "working", Blocks: []string{"t-2"}, BlockedBy: []string{"t-0"},
	}}
	todos := []toolpkg.Todo{{ID: "1", Content: "write tests", Status: "pending"}}
	goals := []a2a.RuntimeGoalNode{{ID: "root", Level: "goal", Title: "Ship", Status: "in_progress"}}

	pl := a2aPlanFromParts(statuses, boards, tasks, todos, goals)
	if len(pl.Teams) != 1 {
		t.Fatalf("teams = %+v", pl.Teams)
	}
	tv := pl.Teams[0]
	if tv.TeamID != "team-1" || tv.Name != "alpha" || tv.LeaderID != "leader" || tv.TaskCount != 2 {
		t.Fatalf("team view = %+v", tv)
	}
	if len(tv.Members) != 1 || tv.Members[0].Nick != "Bob" || tv.Members[0].State != "working" || tv.Members[0].CurrentTask != "review" {
		t.Fatalf("team members = %+v", tv.Members)
	}
	if len(tv.Tasks) != 1 || tv.Tasks[0].ID != "bt-1" || tv.Tasks[0].Assignee != "Bob" {
		t.Fatalf("team tasks = %+v", tv.Tasks)
	}
	if len(pl.Tasks) != 1 {
		t.Fatalf("tasks = %+v", pl.Tasks)
	}
	tk := pl.Tasks[0]
	if tk.ID != "t-1" || tk.Status != "in_progress" || tk.Owner != "me" || tk.ActiveForm != "working" || len(tk.Blocks) != 1 || len(tk.BlockedBy) != 1 {
		t.Fatalf("plan task = %+v", tk)
	}
	if len(pl.Todos) != 1 || pl.Todos[0].Content != "write tests" {
		t.Fatalf("todos = %+v", pl.Todos)
	}
	if len(pl.GoalNodes) != 1 || pl.GoalNodes[0].ID != "root" {
		t.Fatalf("goal nodes = %+v", pl.GoalNodes)
	}

	// No board for a team: the team view keeps members and drops tasks.
	pl2 := a2aPlanFromParts(statuses, nil, nil, nil, nil)
	if len(pl2.Teams) != 1 || len(pl2.Teams[0].Tasks) != 0 || len(pl2.Teams[0].Members) != 1 {
		t.Fatalf("team without board = %+v", pl2.Teams)
	}
	// Fully empty parts: empty plan, not nil.
	if empty := a2aPlanFromParts(nil, nil, nil, nil, nil); empty == nil || len(empty.Teams) != 0 || len(empty.Tasks) != 0 {
		t.Fatalf("empty parts = %+v", empty)
	}
}

func TestOpenTUIA2APlanFaceReadsGoalGraphBestEffort(t *testing.T) {
	dir := t.TempDir()
	// Missing goal graph is normal: empty plan, no error/panic.
	if pl := openTUIA2APlanFace(nil, nil, nil, dir); pl == nil || len(pl.GoalNodes) != 0 {
		t.Fatalf("missing goal graph = %+v", pl)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".ggcode"), 0o755); err != nil {
		t.Fatal(err)
	}
	data := `{"nodes":{
		"m2":{"id":"m2","level":"milestone","title":"Polish","parent":"root","status":"pending","next_step":"add view"},
		"root":{"id":"root","level":"goal","title":"Ship TUI","status":"in_progress"}
	}}`
	if err := os.WriteFile(filepath.Join(dir, ".ggcode", "goal-graph.json"), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	pl := openTUIA2APlanFace(nil, nil, nil, dir)
	if len(pl.GoalNodes) != 2 {
		t.Fatalf("goal nodes = %+v", pl.GoalNodes)
	}
	// Sorted by id: "m2" before "root".
	if pl.GoalNodes[0].ID != "m2" || pl.GoalNodes[0].NextStep != "add view" || pl.GoalNodes[1].ID != "root" {
		t.Fatalf("goal node order/content = %+v", pl.GoalNodes)
	}
	// Corrupt file: still empty, still no failure.
	if err := os.WriteFile(filepath.Join(dir, ".ggcode", "goal-graph.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if pl := openTUIA2APlanFace(nil, nil, nil, dir); len(pl.GoalNodes) != 0 {
		t.Fatalf("corrupt goal graph = %+v", pl.GoalNodes)
	}
}

func TestDaemonA2ASourcesChildrenInflightOnly(t *testing.T) {
	snap, err := daemonA2ASources(nil).RuntimeSnapshotV3(a2a.SnapshotRequest{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if snap.Children == nil || len(snap.Children.Subagents) != 0 {
		t.Fatalf("daemon empty children = %+v", snap.Children)
	}
	if snap.Plan != nil {
		t.Fatalf("daemon must not offer a plan face: %+v", snap.Plan)
	}
	if snap.Inflight != nil {
		t.Fatalf("daemon empty inflight = %+v", snap.Inflight)
	}

	mgr := subagent.NewManager(config.SubAgentConfig{})
	defer mgr.Shutdown()
	id := mgr.Spawn("delegate", "fix tests", "", nil, nil)
	mgr.EmitForTest(id, subagent.AgentEvent{Type: subagent.AgentEventText, Text: "running tests"})
	snap2, err := daemonA2ASources(mgr).RuntimeSnapshotV3(a2a.SnapshotRequest{})
	if err != nil {
		t.Fatalf("snapshot with manager: %v", err)
	}
	if len(snap2.Children.Subagents) != 1 {
		t.Fatalf("daemon children = %+v", snap2.Children)
	}
	child := snap2.Children.Subagents[0]
	if child.ID != id || child.Name != "delegate" || len(child.Events) != 1 {
		t.Fatalf("daemon child = %+v", child)
	}
}

// postRuntimeSnapshot drives the real mux/middleware path of runtime/snapshot
// on an unstarted server (zero-config: no auth, introspection ON).
func postRuntimeSnapshot(t *testing.T, srv *a2a.Server) (*a2a.JSONRPCResponse, *a2a.RuntimeSnapshotV3) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"runtime/snapshot","params":{}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Mux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("runtime/snapshot HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var out a2a.JSONRPCResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("runtime/snapshot response %q: %v", rec.Body.String(), err)
	}
	if out.Error != nil {
		return &out, nil
	}
	raw, err := json.Marshal(out.Result)
	if err != nil {
		t.Fatal(err)
	}
	var snap a2a.RuntimeSnapshotV3
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("runtime/snapshot result: %v", err)
	}
	return &out, &snap
}

// The wiring is what makes runtime/snapshot answer: before it the method
// reports "Introspection source unavailable" (-32002). A2A disabled or a
// failed start leaves the server nil and the wiring no-ops.
func TestA2AIntrospectorWiring(t *testing.T) {
	newServer := func(t *testing.T) *a2a.Server {
		t.Helper()
		return a2a.NewServer(a2a.ServerConfig{}, a2a.NewTaskHandler(t.TempDir(), nil, nil))
	}

	tests := []struct {
		name string
		fn   func(t *testing.T, name string)
	}{
		{name: "NilServerNoPanic", fn: func(_ *testing.T, _ string) {
			wireOpenTUIA2AIntrospector(nil, openTUIA2ADeps{})
			wireDaemonA2AIntrospector(nil, nil)
		}},
		{name: "OpenTUILiveServerServesAllFaces", fn: func(t *testing.T, name string) {
			srv := newServer(t)
			if out, _ := postRuntimeSnapshot(t, srv); out.Error == nil || out.Error.Code != -32002 {
				t.Fatalf("%s: runtime/snapshot before wiring = %+v, want the -32002 source-unavailable error", name, out.Error)
			}
			wireOpenTUIA2AIntrospector(srv, openTUIA2ADeps{})
			out, snap := postRuntimeSnapshot(t, srv)
			if out.Error != nil {
				t.Fatalf("%s: runtime/snapshot after wiring: %+v", name, out.Error)
			}
			if snap.Children == nil || snap.Plan == nil || snap.Inflight != nil {
				t.Fatalf("%s: empty-seat TUI2 seat through the server = children %+v plan %+v inflight %+v, want the openTUI sources (children + plan present, no inflight)", name, snap.Children, snap.Plan, snap.Inflight)
			}
		}},
		{name: "DaemonLiveServerServesChildrenAndInflightOnly", fn: func(t *testing.T, name string) {
			srv := newServer(t)
			wireDaemonA2AIntrospector(srv, nil)
			out, snap := postRuntimeSnapshot(t, srv)
			if out.Error != nil {
				t.Fatalf("%s: runtime/snapshot after daemon wiring: %+v", name, out.Error)
			}
			if snap.Children == nil || snap.Inflight != nil {
				t.Fatalf("%s: empty daemon seat through the server = children %+v inflight %+v, want children present and no inflight", name, snap.Children, snap.Inflight)
			}
			if snap.Plan != nil {
				t.Fatalf("%s: daemon must not offer a plan face: %+v", name, snap.Plan)
			}
		}},
	}
	for _, tt := range tests {
		tt.fn(t, tt.name)
	}
}
