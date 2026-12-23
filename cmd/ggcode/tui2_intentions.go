package main

import (
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/intentions"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
)

// wireOpenTUIIntentions wires the prospective intention layer (#5260, S6#38)
// into the default TUI the way the daemon (daemon.go) and the desktop host
// (desktop/wailskit/chat.go) do: the per-$HOME store
// (~/.ggcode/intentions/intentions.json, shared by every seat on the
// machine), a poll engine bound to the working directory, and the single
// `intention` tool on the registry the shell's agent was built with
// (runOpenTUI's registry is core.Registry, the instance ag.ToolRegistry()
// returns). The returned stop function ends the engine with the runtime; it
// is nil when nothing started (no shell or no registry).
//
// The engine's emit deliberately does not reuse the session cron scheduler's
// Emit the daemon binds to: runOpenTUI builds that scheduler with a nil
// enqueue and only installs the metadata-aware cron path afterwards (#6229),
// so a bare cronScheduler.Emit drops every fired intention on the floor here.
// A fired cue goes through sh.SubmitCron(prompt, queueIfBusy) directly: the
// prompt enters the session like a cron firing - a "[cron] firing" system
// row, a turn started on the shell's UI thread, queued silently while the
// agent is busy - carrying the intention's full provenance.
//
// Fixed cost with an empty store: one goroutine polling every 2 s (a failed
// os.ReadFile), no prompt and no file written - the same cost the daemon pays,
// kept so an intention captured later in the session polls without a restart.
func wireOpenTUIIntentions(sh *tui2.Shell, registry *toolpkg.Registry, workingDir string) (stop func()) {
	if sh == nil || registry == nil {
		return nil
	}
	store := intentions.NewStore(intentions.DefaultStorePath(), "")
	engine := intentions.NewEngine(store, workingDir, sh.SubmitCron)
	agentruntime.RegisterIntentionTools(registry, store, engine)
	engine.Start()
	return engine.Stop
}
