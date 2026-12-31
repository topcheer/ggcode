package main

import (
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
)

// applyRootStartupModelWiring is the startup model wiring the daemon applies
// (daemon.go: ApplyResolvedLimitsToAgent, StartAsyncRelayModelLimitRefresh,
// SetProbeKey), factored so the TUI path can be pinned by a test. The probe
// key matters most: InferContextWindowFromError (internal/provider)
// attributes an overflow error to one vendor/base URL/model through it, and
// with an empty key it returns 0 - so reactive compaction on overflow could
// not adjust the window until the first /model switch happened to set the
// key through ApplyProviderToAgent.
func applyRootStartupModelWiring(ag *agent.Agent, cfg *config.Config, resolved *config.ResolvedEndpoint) {
	if ag == nil || resolved == nil {
		return
	}
	agentruntime.ApplyResolvedLimitsToAgent(ag, resolved)
	agentruntime.StartAsyncRelayModelLimitRefresh(cfg, resolved, ag, nil)
	ag.SetProbeKey(provider.MakeProbeKey(resolved.VendorID, resolved.BaseURL, resolved.Model))
}

// openRootSessionStore opens the default session store for the root command.
// fullLoad (--full, the daemon's flag) makes a resumed session load every
// message; the store otherwise renders only the last 24h window of a file
// with recentMessageThreshold+ records (internal/session/store.go).
func openRootSessionStore(fullLoad bool) (*session.JSONLStore, error) {
	store, err := session.NewDefaultStore()
	if err != nil {
		return nil, err
	}
	if fullLoad {
		store.SetFullLoad(true)
	}
	return store, nil
}

// rootSharedWorkspaceProbe is the process-level probe sub-agent prompts read
// (agentruntime.BuildSubAgentSystemPrompt): the "another agent shares this
// workspace" alert, the same text the daemon installs after its hub exists.
// The hub is resolved at call time because the probe outlives the wiring
// order: a nil hub yields no alert.
func rootSharedWorkspaceProbe(hub *lanchat.Hub, workingDir, language string) func() string {
	return func() string {
		if hub == nil {
			return ""
		}
		return lanchat.SharedWorkspaceAlert(hub, hub.NodeID(), workingDir, lanchat.DirHasVCS(workingDir), language)
	}
}
