package main

import (
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/cron"
)

// startOpenTUIWatchTriggers starts the configured `watch:` triggers
// (docs/guide/configuration.md, File-Watch Triggers) bound to the session cron
// scheduler's emit, the way the daemon (daemon.go) and the legacy TUI
// (root.go at 850ae9aea) did: a settled change enqueues the trigger's prompt
// through the same path as a cron job, so it shows up like a cron prompt. The
// returned stop function ends the poller with the runtime and is nil when
// nothing started (no triggers, no config, no scheduler).
func startOpenTUIWatchTriggers(cfg *config.Config, workingDir string, scheduler *cron.Scheduler) (stop func()) {
	if cfg == nil || scheduler == nil || len(cfg.Watch) == 0 {
		return nil
	}
	t := agentruntime.NewFileWatchTrigger(cfg.Watch, workingDir, scheduler.Emit)
	t.Start()
	return t.Stop
}
