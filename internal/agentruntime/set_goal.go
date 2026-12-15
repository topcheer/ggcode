package agentruntime

import (
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/tool"
)

// RegisterSetGoalTool puts the autopilot goal declaration on the registry: the
// model declares its goal by calling set_goal, and the call reaches ag.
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
}
