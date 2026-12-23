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
// Emit the daemon binds to. Emit carries the daemon / wailskit signature (a
// prompt and a queue flag, no turn info), and under tui2 it delivers only
// once installOpenTUICronEnqueue has installed the scheduler's enqueue - which
// runOpenTUI does right before this wiring (#6229), so Emit is no longer a
// no-op there; the nil-enqueue Emit the scheduler is built with is what drops.
// A fired cue goes through sh.SubmitCronJob(prompt, queueIfBusy, turn info)
// instead: the explicit, enqueue-independent path, and the one that lets the
// wiring attach the intention's turn info (CronTurnInfo.Origin). The prompt
// enters the session like a cron firing - an
// "[intention] firing" system row ("[cron] firing" for the scheduler's own
// jobs), a turn started on the shell's UI thread, queued silently while the
// agent is busy - carrying the intention's full provenance, and a failed turn
// is filed as "Intention <id> failed" rather than as a cron job.
//
// Fixed cost with an empty store: one goroutine polling every 2 s (a failed
// os.ReadFile), no prompt and no file written - the same cost the daemon pays,
// kept so an intention captured later in the session polls without a restart.
// The returned stop is idempotent: runOpenTUI defers it for the early returns
// and calls it explicitly the moment the UI loop ends, before the exit cleanup
// tears the shell down - a cue firing in that window stays active for the next
// session instead of being marked fired for an emit the closed shell drops.
func wireOpenTUIIntentions(sh *tui2.Shell, registry *toolpkg.Registry, workingDir string) (stop func()) {
	if sh == nil || registry == nil {
		return nil
	}
	store := intentions.NewStore(intentions.DefaultStorePath(), "")
	engine := intentions.NewEngine(store, workingDir, func(prompt string, queueIfBusy bool) {
		if id, ok := intentions.IntentionIDFromPrompt(prompt); ok {
			sh.SubmitCronJob(prompt, queueIfBusy, tui2.CronTurnInfo{
				JobID:  "intention " + id,
				Origin: tui2.CronOriginIntention,
			})
			return
		}
		// The engine only emits fired-intention prompts; anything else takes
		// the plain cron path so it is never dropped.
		sh.SubmitCron(prompt, queueIfBusy)
	})
	agentruntime.RegisterIntentionTools(registry, store, engine)
	engine.Start()
	return engine.Stop
}
