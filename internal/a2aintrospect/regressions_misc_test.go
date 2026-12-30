// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package a2aintrospect

import (
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/a2a"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/subagent"
)

// ---- from zz_5635_category_test.go ----

// #5635 take-ownership: category pull on the Sources pipeline - the
// formalized mounts/state/content layering the user ruled on. Category
// expands to its faces subset; an explicit faces list intersects; an
// unknown category is an error, not a silent empty snapshot.
func TestIssue5635_CategoryPull(t *testing.T) {
	src := &Sources{
		Status: func() *a2a.RuntimeStatus { return &a2a.RuntimeStatus{Model: "glm-5.3"} },
		Env:    func() *a2a.RuntimeEnv { return &a2a.RuntimeEnv{Workspace: "/w", Provider: "test"} },
		Plan:   func() *a2a.RuntimePlan { return &a2a.RuntimePlan{} },
		Now:    func() time.Time { return time.Unix(0, 0).UTC() },
	}

	// mounts = env only
	snap, err := src.RuntimeSnapshotV3(a2a.SnapshotRequest{Category: "mounts"})
	if err != nil {
		t.Fatal(err)
	}
	if snap.Env == nil {
		t.Fatal("mounts category must keep the env face")
	}
	if snap.Status != nil || snap.Plan != nil {
		t.Fatalf("mounts category must drop non-env faces: status=%v plan=%v", snap.Status, snap.Plan)
	}

	// state = status+inflight+children+schedule+plan
	snap, err = src.RuntimeSnapshotV3(a2a.SnapshotRequest{Category: "state"})
	if err != nil {
		t.Fatal(err)
	}
	if snap.Status == nil || snap.Plan == nil {
		t.Fatal("state category must keep status and plan")
	}
	if snap.Env != nil {
		t.Fatal("state category must drop the env face")
	}

	// faces intersects category
	snap, err = src.RuntimeSnapshotV3(a2a.SnapshotRequest{Category: "state", Faces: []string{"status"}})
	if err != nil {
		t.Fatal(err)
	}
	if snap.Status == nil {
		t.Fatal("faces filter within state must keep status")
	}
	if snap.Plan != nil {
		t.Fatal("faces filter within state must drop plan")
	}

	// unknown category errors instead of an empty snapshot
	if _, err := src.RuntimeSnapshotV3(a2a.SnapshotRequest{Category: "bogus"}); err == nil {
		t.Fatal("unknown category must error")
	}
}

// env face carries the memory key index (#5657 followup plan): keys only,
// no bodies - cross-seat knowledge visibility without content exposure.
func TestEnvFaceMemoryKeysSerialized(t *testing.T) {
	src := &Sources{
		Env: func() *a2a.RuntimeEnv {
			return &a2a.RuntimeEnv{Workspace: "/w", MemoryKeys: []string{"build-process", "api-gotcha"}}
		},
		Now: func() time.Time { return time.Unix(0, 0).UTC() },
	}
	snap, err := src.RuntimeSnapshotV3(a2a.SnapshotRequest{Depth: a2a.DepthBrief})
	if err != nil {
		t.Fatal(err)
	}
	if snap.Env == nil || len(snap.Env.MemoryKeys) != 2 || snap.Env.MemoryKeys[0] != "build-process" {
		t.Fatalf("env memory keys not carried: %+v", snap.Env)
	}
}

// #5657-followup item 7: plan.Teams - brief keeps member states, full
// depth adds the board tasks.
func TestPlanTeamsBriefVsFull(t *testing.T) {
	src := &Sources{
		Plan: func() *a2a.RuntimePlan {
			return &a2a.RuntimePlan{Teams: []a2a.RuntimeTeamView{{
				TeamID: "t1", Name: "team", TaskCount: 1,
				Members: []a2a.RuntimeTeamMate{{Nick: "tm-1", State: "working", CurrentTask: "task-9"}},
				Tasks:   []a2a.RuntimeBoardTask{{ID: "task-9", Subject: "do it", Status: "pending", Assignee: "tm-1"}},
			}}}
		},
		Now: func() time.Time { return time.Unix(0, 0).UTC() },
	}
	brief, err := src.RuntimeSnapshotV3(a2a.SnapshotRequest{Depth: a2a.DepthBrief})
	if err != nil {
		t.Fatal(err)
	}
	if len(brief.Plan.Teams) != 1 || len(brief.Plan.Teams[0].Members) != 1 {
		t.Fatalf("brief must keep team + member states: %+v", brief.Plan.Teams)
	}
	if len(brief.Plan.Teams[0].Tasks) != 0 {
		t.Fatal("brief must strip team board tasks")
	}
	full, err := src.RuntimeSnapshotV3(a2a.SnapshotRequest{Depth: a2a.DepthFull})
	if err != nil {
		t.Fatal(err)
	}
	if len(full.Plan.Teams[0].Tasks) != 1 || full.Plan.Teams[0].Tasks[0].ID != "task-9" {
		t.Fatalf("full must keep board tasks: %+v", full.Plan.Teams)
	}
}

// ---- from zz_issue5597_test.go ----

// Pin: Sources V3 aggregation - faces filter, brief clipping, cursor contract.
func TestIssue5597_SourcesV3(t *testing.T) {
	all := make([]a2a.RuntimeConversationTurn, 30)
	for i := range all {
		all[i] = a2a.RuntimeConversationTurn{Role: "user", Text: "turn"}
	}
	src := &Sources{
		Status:       func() *a2a.RuntimeStatus { return &a2a.RuntimeStatus{Busy: true} },
		Conversation: ConversationFromTurns(all),
		Schedule:     func() *a2a.RuntimeSchedule { return &a2a.RuntimeSchedule{Todos: []a2a.RuntimeTodo{{ID: "1"}}} },
	}
	// full: default 20 + cursor
	snap, _ := src.RuntimeSnapshotV3(a2a.SnapshotRequest{Depth: a2a.DepthFull})
	if len(snap.Conversation.Turns) != 20 || !snap.Conversation.Truncated || snap.Conversation.NextCursor != "20" {
		t.Fatalf("full window contract: n=%d trunc=%v cur=%q", len(snap.Conversation.Turns), snap.Conversation.Truncated, snap.Conversation.NextCursor)
	}
	// cursor page: remaining 10, no next
	snap, _ = src.RuntimeSnapshotV3(a2a.SnapshotRequest{Depth: a2a.DepthFull, CursorConv: "20"})
	if len(snap.Conversation.Turns) != 10 || snap.Conversation.Truncated {
		t.Fatalf("tail page contract: n=%d trunc=%v", len(snap.Conversation.Turns), snap.Conversation.Truncated)
	}
	// faces filter drops non-requested faces
	snap, _ = src.RuntimeSnapshotV3(a2a.SnapshotRequest{Depth: a2a.DepthFull, Faces: []string{"status"}})
	if snap.Schedule != nil || snap.Conversation != nil || snap.Status == nil {
		t.Fatalf("faces filter broken: %+v", snap)
	}
}

// ---- from zz_issue5637_test.go ----

// #5637: the PEER-side face of sub-agent live context. AttachSubagentEvents
// must fill each children-face child with the bounded event tail from the
// manager's in-memory ring, so a peer reading the children snapshot can
// watch a running sub-agent in-flight - the introspect twin of the local
// subagent_context tool.
func TestAttachSubagentEvents_FillsTailFromRing(t *testing.T) {
	mgr := subagent.NewManager(config.SubAgentConfig{})
	defer mgr.Shutdown()
	id := mgr.Spawn("probe", "", "do something", nil, nil)

	mgr.EmitForTest(id,
		subagent.AgentEvent{Type: subagent.AgentEventText, Text: "planning the fix"},
		subagent.AgentEvent{Type: subagent.AgentEventToolCall, ToolName: "read_file", ToolArgs: `{"path":"a.go"}`},
		subagent.AgentEvent{Type: subagent.AgentEventToolResult, ToolName: "read_file", Result: "contents", IsError: false},
		subagent.AgentEvent{Type: subagent.AgentEventToolResult, ToolName: "run_command", Result: "boom", IsError: true},
	)

	subs := FromSubagents(mgr.List())
	if len(subs) != 1 {
		t.Fatalf("want 1 child, got %d", len(subs))
	}
	AttachSubagentEvents(subs, mgr, 10)

	evs := subs[0].Events
	if len(evs) != 4 {
		t.Fatalf("want 4 tail events, got %d: %+v", len(evs), evs)
	}
	want := []struct{ typ, head string }{
		{"text", "planning the fix"},
		{"tool", `read_file {"path":"a.go"}`},
		{"result", "read_file: contents"},
		{"error", "run_command: boom"},
	}
	for i, w := range want {
		if evs[i].Type != w.typ || !strings.Contains(evs[i].Head, w.head) {
			t.Errorf("event[%d] = {%s %q}, want {%s containing %q}", i, evs[i].Type, evs[i].Head, w.typ, w.head)
		}
	}
}

// Tail must be bounded: asking for 2 of 4 ring entries keeps only the
// newest 2, oldest-first.
func TestAttachSubagentEvents_BoundsTail(t *testing.T) {
	mgr := subagent.NewManager(config.SubAgentConfig{})
	defer mgr.Shutdown()
	id := mgr.Spawn("probe", "", "t", nil, nil)

	var batch []subagent.AgentEvent
	for i := 0; i < 4; i++ {
		batch = append(batch, subagent.AgentEvent{Type: subagent.AgentEventText, Text: "e" + string(rune('0'+i))})
	}
	mgr.EmitForTest(id, batch...)

	subs := FromSubagents(mgr.List())
	AttachSubagentEvents(subs, mgr, 2)
	evs := subs[0].Events
	if len(evs) != 2 {
		t.Fatalf("want bounded tail of 2, got %d", len(evs))
	}
	if !strings.Contains(evs[0].Head, "e2") || !strings.Contains(evs[1].Head, "e3") {
		t.Errorf("want newest 2 (e2,e3) oldest-first, got %+v", evs)
	}
}

// nil source and empty rings are no-ops; unknown IDs inside the adapter
// loop are skipped silently (RecentEvents returns ok=false).
func TestAttachSubagentEvents_NilAndEmpty(t *testing.T) {
	subs := []a2a.RuntimeSubagent{{ID: "x", State: "running"}}
	AttachSubagentEvents(subs, nil, 10) // nil src: no panic, no events
	if subs[0].Events != nil {
		t.Errorf("nil source must not attach events, got %+v", subs[0].Events)
	}

	mgr := subagent.NewManager(config.SubAgentConfig{})
	defer mgr.Shutdown()
	id := mgr.Spawn("probe", "", "t", nil, nil)
	subs2 := FromSubagents(mgr.List())
	AttachSubagentEvents(subs2, mgr, 10) // ring empty: Events stays nil
	if len(subs2) != 1 || subs2[0].Events != nil {
		t.Errorf("empty ring must leave Events nil, got %+v", subs2)
	}
	_ = id
}
