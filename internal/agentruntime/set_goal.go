package agentruntime

import (
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/tool"
)

// RegisterSetGoalTool puts the autopilot goal tools on the registry: the model
// declares its goal by calling set_goal, ends the session with complete_goal
// (the goal is cleared) and parks it with wait_for_external (the goal is
// kept); each call reaches ag.
func RegisterSetGoalTool(registry *tool.Registry, ag *agent.Agent) {
	if registry == nil {
		return
	}
	_ = registry.Register(&tool.SetGoalTool{
		Setter: func(goal string) (bool, string) {
			if ag == nil {
				return false, "no agent is bound to this runtime."
			}
			return ag.SetAutopilotGoalFromTool(goal)
		},
	})
	_ = registry.Register(&tool.CompleteGoalTool{
		Completer: func(summary string) (bool, string) {
			if ag == nil {
				return false, "no agent is bound to this runtime."
			}
			return ag.CompleteAutopilotGoalFromTool(summary)
		},
	})
	_ = registry.Register(&tool.WaitForExternalTool{
		Waiter: func(reason string) (bool, string) {
			if ag == nil {
				return false, "no agent is bound to this runtime."
			}
			return ag.WaitForExternalFromTool(reason)
		},
	})
}
