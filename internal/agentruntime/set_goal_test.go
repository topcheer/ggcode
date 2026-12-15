package agentruntime

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/tool"
)

func TestRegisterSetGoalTool(t *testing.T) {
	registry := tool.NewRegistry()
	ag := agent.NewAgent(nil, registry, "", 1)
	ag.SetPermissionPolicy(permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.AutopilotMode))
	RegisterSetGoalTool(registry, ag)

	setGoal, ok := registry.Get("set_goal")
	if !ok {
		t.Fatal("set_goal is not registered")
	}
	res, err := setGoal.Execute(context.Background(), json.RawMessage(`{"goal":"ship it"}`))
	if err != nil || res.IsError {
		t.Fatalf("set_goal: %v, %q", err, res.Content)
	}
	if ag.GetAutopilotGoal() != "ship it" {
		t.Fatalf("goal = %q, want the tool call's", ag.GetAutopilotGoal())
	}

	// Without a registry or an agent there is nothing to break.
	RegisterSetGoalTool(nil, ag)
	RegisterSetGoalTool(tool.NewRegistry(), nil)
}
