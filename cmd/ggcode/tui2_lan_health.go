package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
)

// wireOpenTUILanChatHealth hands the LAN hub the three inputs the legacy TUI
// registered (internal/tui/lanchat_panel.go:57-74) and the daemon still
// registers (daemon.go:956-968): the seat's model, the run-health reporter
// and the health prober. Without them presence carries no model and a seat
// that hits quota / auth / rate-limit limits stays "ok" for its peers
// (tui2-retirement audit S4#38). The model keeps following the session
// through applySessionProvider and the /model picker through applyModelSwitch.
func wireOpenTUILanChatHealth(hub *lanchat.Hub, ag *agent.Agent, cfg *config.Config) {
	if hub == nil {
		return
	}
	hub.SetHealthProber(lanChatHealthProber(ag))
	if ag != nil {
		ag.SetRunHealthHandler(lanChatRunHealthHandler(hub))
	}
	hub.SetModel(lanChatEffectiveModel(cfg, nil))
}

// lanChatHealthProber is what the hub runs while this seat is degraded: the
// agent's one-turn "ping" through the active provider. "agent not ready" when
// no agent is attached, as the legacy wrapper answered.
func lanChatHealthProber(ag *agent.Agent) lanchat.HealthProber {
	return func(ctx context.Context) error {
		if ag == nil {
			return fmt.Errorf("agent not ready")
		}
		return ag.HealthCheck(ctx)
	}
}

// lanChatRunHealthHandler maps a finished run to the hub's presence status the
// way the daemon does: quota and auth failures degrade the seat at once, a
// rate limit only after the hub's own hysteresis, a successful run clears it.
func lanChatRunHealthHandler(hub *lanchat.Hub) func(error) {
	return func(runErr error) {
		if hub == nil {
			return
		}
		if runErr == nil {
			hub.ReportAgentSuccess()
			return
		}
		hub.ReportAgentFailure(provider.ClassifyLLMError(runErr))
	}
}

// lanChatEffectiveModel is the model the seat runs with for ses: the
// session's own selection when it carries one, else the config's (the same
// precedence applySessionProvider applies to the agent).
func lanChatEffectiveModel(cfg *config.Config, ses *session.Session) string {
	if cfg == nil {
		return ""
	}
	if ses != nil {
		if m := strings.TrimSpace(ses.Model); m != "" {
			return m
		}
	}
	return cfg.Model
}
