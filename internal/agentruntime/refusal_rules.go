package agentruntime

import (
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/tool"
)

// RegisterRefusalRuleTools puts the refusal-rule tools on the registry:
// the model records a standing prohibition the user gave with
// remember_refusal, and ends one the user lifted with forget_refusal. Both
// reach ag, which owns the session's rules.
func RegisterRefusalRuleTools(registry *tool.Registry, ag *agent.Agent) {
	agent.RegisterRefusalRuleTools(registry, ag)
}
