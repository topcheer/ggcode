package agentruntime

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/tool"
)

// The three goal tools are registered together and each reaches the bound
// agent: set_goal opens the goal, wait_for_external keeps it, complete_goal
// clears it.
func TestRegisterSetGoalToolBindsAllGoalTools(t *testing.T) {
	reg := tool.NewRegistry()
	a := agent.NewAgent(&fakeApplyProvider{}, reg, "", 1)
	a.SetPermissionPolicy(permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.AutopilotMode))
	RegisterSetGoalTool(reg, a)

	goalTools := map[string]tool.Tool{}
	for _, name := range []string{"set_goal", "complete_goal", "wait_for_external"} {
		tl, ok := reg.Get(name)
		if !ok {
			t.Fatalf("%s is not registered", name)
		}
		goalTools[name] = tl
	}

	// Without an open goal complete_goal still ends the run (a scheduled run
	// that never called set_goal): it is accepted, opens nothing and clears
	// nothing - never an error the cron loop would show.
	if res, err := goalTools["complete_goal"].Execute(context.Background(), json.RawMessage(`{"summary":"x"}`)); err != nil || res.IsError {
		t.Fatalf("complete_goal without a goal = (%+v, %v), want a benign end", res, err)
	}
	if got := a.GetAutopilotGoal(); got != "" {
		t.Fatalf("goal = %q, want none opened by a goal-less complete", got)
	}

	if res, err := goalTools["set_goal"].Execute(context.Background(), json.RawMessage(`{"goal":"ship the goal tools"}`)); err != nil || res.IsError {
		t.Fatalf("set_goal = (%+v, %v)", res, err)
	}
	if res, err := goalTools["wait_for_external"].Execute(context.Background(), json.RawMessage(`{"reason":"Waiting for CI."}`)); err != nil || res.IsError {
		t.Fatalf("wait_for_external = (%+v, %v)", res, err)
	}
	if got := a.GetAutopilotGoal(); got != "ship the goal tools" {
		t.Fatalf("goal = %q, want it kept open across the wait", got)
	}
	if res, err := goalTools["complete_goal"].Execute(context.Background(), json.RawMessage(`{"summary":"Tests pass."}`)); err != nil || res.IsError {
		t.Fatalf("complete_goal = (%+v, %v)", res, err)
	}
	if a.GetAutopilotGoal() != "" {
		t.Fatal("complete_goal must clear the goal")
	}
}

// A runtime without a registry registers nothing; one without an agent still
// registers the tools, and each call then says why nothing was recorded.
func TestRegisterSetGoalToolWithoutRegistryOrAgent(t *testing.T) {
	a := agent.NewAgent(&fakeApplyProvider{}, tool.NewRegistry(), "", 1)
	RegisterSetGoalTool(nil, a) // must not panic

	reg := tool.NewRegistry()
	RegisterSetGoalTool(reg, nil)
	tl, ok := reg.Get("complete_goal")
	if !ok {
		t.Fatal("complete_goal is not registered")
	}
	res, err := tl.Execute(context.Background(), json.RawMessage(`{"summary":"x"}`))
	if err != nil || !res.IsError {
		t.Fatalf("Execute without an agent = (%+v, %v), want an error result", res, err)
	}
}
