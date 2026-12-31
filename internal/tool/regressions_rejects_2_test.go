// rejects regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/task"
)

// ---- from zz_step_output_ref_test.go ----

// zzDTJSON emits a JSON object so later steps can reference its fields
// via {{steps[N].key}} (the #P0 step-output data-flow feature).
type zzDTJSON struct{}

func (zzDTJSON) Name() string        { return "zz_dt_json" }
func (zzDTJSON) Description() string { return "json probe" }
func (zzDTJSON) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`)
}
func (zzDTJSON) Execute(_ context.Context, input json.RawMessage) (Result, error) {
	var args struct {
		Path string `json:"path"`
	}
	_ = json.Unmarshal(input, &args)
	return Result{Content: `{"path":"` + args.Path + `","hits":[{"file":"a.go"},{"file":"b.go"}]}`}, nil
}

func newStepRefTool(t *testing.T) *DefineTool {
	t.Helper()
	reg := NewRegistry()
	if err := reg.Register(zzDTJSON{}); err != nil {
		t.Fatal(err)
	}
	readOnlyToolNames["zz_dt_json"] = true
	t.Cleanup(func() { delete(readOnlyToolNames, "zz_dt_json") })
	return &DefineTool{WorkingDir: t.TempDir(), Registry: reg}
}

func TestStepOutputRefChainsData(t *testing.T) {
	dt := newStepRefTool(t)
	call := func(body string) Result {
		res, err := dt.Execute(context.Background(), json.RawMessage(body))
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := call(`{"action":"define","name":"chain_ok","description":"chain","steps":[
		{"tool":"zz_dt_json","args":{"path":"x.go"}},
		{"tool":"zz_dt_json","args":{"path":"{{steps[0].path}}"}}
	]}`); res.IsError {
		t.Fatalf("define: %s", res.Content)
	}
	res := call(`{"action":"call","name":"chain_ok","params":{}}`)
	if res.IsError {
		t.Fatalf("call: %s", res.Content)
	}
	// step 2 echoed back the path captured from step 1's JSON output.
	if !strings.Contains(res.Content, `"path":"x.go","hits"`) {
		t.Fatalf("step ref did not inject JSON field: %q", res.Content)
	}
	if strings.Count(res.Content, "echo:") == 0 && !strings.Contains(res.Content, "x.go") {
		t.Fatalf("expected chained value in output: %q", res.Content)
	}
	if !strings.Contains(strings.SplitN(res.Content, "--- step 2", 2)[1], `{"path":"x.go"`) {
		t.Fatalf("step 2 must receive chained input: %q", res.Content)
	}
}

func TestStepOutputRefDefineRejectsForwardAndSelf(t *testing.T) {
	dt := newStepRefTool(t)
	call := func(body string) Result {
		res, _ := dt.Execute(context.Background(), json.RawMessage(body))
		return res
	}
	if res := call(`{"action":"define","name":"fwd","description":"x","steps":[
		{"tool":"zz_dt_json","args":{"path":"{{steps[1].path}}"}},
		{"tool":"zz_dt_json","args":{"path":"y.go"}}
	]}`); !res.IsError || !strings.Contains(res.Content, "must point to an earlier step") {
		t.Fatalf("forward ref must be rejected at define: %+v", res)
	}
	if res := call(`{"action":"define","name":"selfref","description":"x","steps":[
		{"tool":"zz_dt_json","args":{"path":"{{steps[0].path}}"}}
	]}`); !res.IsError || !strings.Contains(res.Content, "must point to an earlier step") {
		t.Fatalf("self ref must be rejected at define: %+v", res)
	}
}

func TestStepOutputRefCallRejectsUnresolvable(t *testing.T) {
	dt := newStepRefTool(t)
	call := func(body string) Result {
		res, _ := dt.Execute(context.Background(), json.RawMessage(body))
		return res
	}
	if res := call(`{"action":"define","name":"miss","description":"x","steps":[
		{"tool":"zz_dt_json","args":{"path":"a.go"}},
		{"tool":"zz_dt_json","args":{"path":"{{steps[0].nope}}"}}
	]}`); res.IsError {
		t.Fatalf("valid backward ref must define fine: %s", res.Content)
	}
	if res := call(`{"action":"call","name":"miss","params":{}}`); !res.IsError || !strings.Contains(res.Content, "unresolvable step reference") {
		t.Fatalf("unresolvable key must fail the call: %+v", res)
	}
}

// ---- from zz_swarm_task_deps_test.go ----

func TestSwarmTaskDependsOnRejectsUnknownIDAndPassesCompletedDep(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("cycle", "leader")
	tm, err := mgr.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatal(err)
	}
	a := tm.Create("A", "", "", nil)

	createTool := SwarmTaskCreateTool{Manager: mgr}
	mkInput := func(dep string) json.RawMessage {
		ci, _ := json.Marshal(map[string]interface{}{
			"team_id":     team.ID,
			"subject":     "edge case",
			"description": "input validation",
			"depends_on":  []string{dep},
		})
		return ci
	}

	res, _ := createTool.Execute(context.Background(), mkInput("task-nope"))
	if !res.IsError || !strings.Contains(res.Content, "depends_on rejected") {
		t.Fatalf("unknown dependency ID must be rejected, got: %+v", res)
	}
	for _, tk := range tm.List() {
		if tk.Subject == "edge case" {
			t.Fatalf("rejected task must not remain on the board: %+v", tk)
		}
	}

	completed := task.StatusCompleted
	if _, err := tm.Update(a.ID, task.UpdateOptions{Status: &completed}); err != nil {
		t.Fatal(err)
	}
	res, _ = createTool.Execute(context.Background(), mkInput(a.ID))
	if res.IsError {
		t.Fatalf("completed dependency must not block creation: %s", res.Content)
	}
	if strings.Contains(res.Content, "blocked by uncompleted dependencies") {
		t.Fatalf("completed dependency must not produce a blocked note: %s", res.Content)
	}
}

func TestSwarmTaskDependsOnSkipsAssigneeDeliveryWhileBlocked(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("delivery", "leader")
	worker, err := mgr.SpawnTeammate(team.ID, "worker", "32", nil)
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	tm, err := mgr.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatal(err)
	}
	dep := tm.Create("prerequisite", "", "", nil)

	createTool := SwarmTaskCreateTool{Manager: mgr}
	ci, _ := json.Marshal(map[string]interface{}{
		"team_id":     team.ID,
		"subject":     "blocked handoff",
		"description": "must not be delivered while dep pending",
		"assignee":    worker.ID,
		"depends_on":  []string{dep.ID},
	})
	cr, _ := createTool.Execute(context.Background(), ci)
	if cr.IsError {
		t.Fatalf("create failed: %s", cr.Content)
	}
	if !strings.Contains(cr.Content, "blocked by uncompleted dependencies") {
		t.Fatalf("blocked assigned task must carry the blocked note, got: %s", cr.Content)
	}
	var created struct {
		ID     string `json:"ID"`
		Status string `json:"Status"`
	}
	json.Unmarshal([]byte(strings.SplitN(cr.Content, "\n", 2)[0]), &created)
	if created.Status != string(task.StatusPending) {
		t.Fatalf("blocked task must stay pending, got %q", created.Status)
	}
}

func TestSwarmTaskDependsOnCreatesChainAndGatesClaim(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("deps", "leader")
	tm, err := mgr.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatal(err)
	}
	dep := tm.Create("prerequisite", "", "", nil)

	createTool := SwarmTaskCreateTool{Manager: mgr}
	ci, _ := json.Marshal(map[string]interface{}{
		"team_id":     team.ID,
		"subject":     "downstream",
		"description": "needs the prerequisite done first",
		"depends_on":  []string{dep.ID},
	})
	cr, err := createTool.Execute(context.Background(), ci)
	if err != nil {
		t.Fatal(err)
	}
	if cr.IsError {
		t.Fatalf("create with depends_on failed: %s", cr.Content)
	}
	var created struct {
		ID string `json:"ID"`
	}
	if err := json.Unmarshal([]byte(strings.SplitN(cr.Content, "\n", 2)[0]), &created); err != nil {
		t.Fatalf("parse created task: %v\ncontent: %s", err, cr.Content)
	}
	got, ok := tm.Get(created.ID)
	if !ok || len(got.BlockedBy) != 1 || got.BlockedBy[0] != dep.ID {
		t.Fatalf("dependency edge not established: %+v", got)
	}
	if !strings.Contains(cr.Content, "blocked by uncompleted dependencies") {
		t.Fatalf("create output must explain the blocked state, got: %s", cr.Content)
	}

	claimTool := SwarmTaskClaimTool{Manager: mgr}
	claimInput := func(taskID, owner string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"team_id":%q,"task_id":%q,"owner":%q,"description":"x"}`, team.ID, taskID, owner))
	}
	res, _ := claimTool.Execute(context.Background(), claimInput(created.ID, "tm-9"))
	if !res.IsError || !strings.Contains(res.Content, "blocked by uncompleted dependencies") {
		t.Fatalf("claim must be gated while dependency pending, got: %+v", res)
	}
	if updated, _ := tm.Get(created.ID); updated.Status == task.StatusInProgress {
		t.Fatal("gated claim must not move the task to in_progress")
	}

	listTool := SwarmTaskListTool{Manager: mgr}
	li, _ := json.Marshal(map[string]string{"team_id": team.ID})
	lr, _ := listTool.Execute(context.Background(), li)
	if !strings.Contains(lr.Content, fmt.Sprintf("(blocked by: %s)", dep.ID)) {
		t.Fatalf("list must annotate blocked tasks, got: %s", lr.Content)
	}

	completed := task.StatusCompleted
	if _, err := tm.Update(dep.ID, task.UpdateOptions{Status: &completed}); err != nil {
		t.Fatal(err)
	}
	res, _ = claimTool.Execute(context.Background(), claimInput(created.ID, "tm-9"))
	if res.IsError {
		t.Fatalf("claim after dependency completion must succeed, got: %s", res.Content)
	}
	if updated, _ := tm.Get(created.ID); updated.Status != task.StatusInProgress {
		t.Fatalf("task must be in_progress after unblocked claim: %+v", updated)
	}
}
