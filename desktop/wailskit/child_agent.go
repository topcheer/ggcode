package wailskit

import (
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/tool"
)

// newWailsChildAgent builds a desktop child agent (one-shot sub-agent, named
// agent, skill fork, trial fork) from the session's current parent agent.
//
// The child inherits the parent's permission policy snapshot (FR-001) and gets
// no approval handler: the desktop approval dialog is bound to the parent's
// interactive turn, so a child policy Ask must fail closed instead of routing
// a stale request into the UI. It also records its edits on the parent's
// checkpoint stack when the parent has a manager (#6377 follow-up); the
// desktop session agent does not install one today, so this is a no-op until
// it does.
func newWailsChildAgent(prov provider.Provider, reg *tool.Registry, systemPrompt string, maxTurns int, parent *agent.Agent) *agent.Agent {
	a := agent.NewAgent(prov, reg, systemPrompt, maxTurns)
	if parent == nil {
		return a
	}
	a.InheritCheckpointRecordSink(parent)
	if policy := parent.PermissionPolicy(); policy != nil {
		a.SetPermissionPolicy(policy)
	} else {
		debug.Log("desktop", "child agent created without a parent permission policy; tool permission gate is inactive")
	}
	return a
}

// newWailsSubagentFactory resolves the parent lazily: the factory closure is
// defined before the main agent exists, but every spawn happens after it.
func newWailsSubagentFactory(parent func() *agent.Agent) subagent.AgentFactory {
	return func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) subagent.AgentRunner {
		return newWailsChildAgent(prov, tools.(*tool.Registry), systemPrompt, maxTurns, parent())
	}
}
