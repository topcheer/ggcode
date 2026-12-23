package main

import (
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/topcheer/ggcode/internal/acpclient"
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/cron"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/task"
	"github.com/topcheer/ggcode/internal/tui2"
)

// Session continuity for the opentui frontend (tui2-retirement PR-K1): the
// four legacy-TUI behaviours the audit found missing around session switches
// and exit - crash-recovery/continuation notices plus crash-replay guard
// seeding (S2#88), the per-session cron store (S2#104/S6#35), SIGHUP as a
// graceful quit (S2#109/S6#75) and the exit cleanup (S2#99/S6#70/#73).
// activateTUISession in tui2_open.go is the single activation hook every
// switch path goes through; the helpers below are what it calls.

// sessionContinuityNotices ports the legacy TUI's switchToSession notices
// (the deleted legacy TUI's commands_slash.go) to the tui2 activation hook: a session
// whose last run did not end cleanly gets a crash-recovery notice, a session
// whose last run was interrupted gets a continuation notice. Both are consumed
// from the run journal, so each shows exactly once (the dedup window). Like
// the legacy TUI the text is also added to the agent context as a user message
// BEFORE the backend re-attaches persistence, so the model sees it but it is
// never written to the session file. A crash additionally seeds the
// crash-replay guard from the interrupted run's side-effect sidecar (#6179:
// the tui2 resume path used to skip this), so a replayed side-effecting tool
// call is refused instead of re-run.
func sessionContinuityNotices(ag *agent.Agent, sessionID string) []string {
	if ag == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	var notices []string
	if recoveryMsg, _ := agentruntime.CheckCrashRecovery(sessionID); recoveryMsg != "" {
		ag.AddMessage(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: recoveryMsg}}})
		agentruntime.SeedCrashDedupWindow(ag, sessionID)
		notices = append(notices, recoveryMsg)
	}
	if contMsg := agentruntime.CheckContinuation(sessionID); contMsg != "" {
		ag.AddMessage(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: contMsg}}})
		notices = append(notices, contMsg)
	}
	return notices
}

// rebindOpenTUICron points the cron scheduler at the active session's job
// store, like the legacy REPL's switchSessionCron: the previous session's
// timers stop and the new session's persisted jobs load, so /cron and the
// cron tools always act on the session being served (tui2-retirement
// S2#104/S6#35).
func rebindOpenTUICron(scheduler *cron.Scheduler, sessionID, workspaceDir string) {
	if scheduler == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	sessionPath, legacyPath := agentruntime.CronStorePaths(sessionID)
	scheduler.SwitchSession(sessionPath, legacyPath, workspaceDir)
	debug.Log("tui2", "cron scheduler rebound to session %s (workspace=%s)", sessionID, workspaceDir)
}

// openTUISystemNotices appends continuity notices to the startup transcript
// as system rows after the session's own messages, so they are the latest
// thing the user sees - the legacy chat appended its system item the same way.
func openTUISystemNotices(msgs []tui2.Message, notices []string) []tui2.Message {
	for _, notice := range notices {
		if strings.TrimSpace(notice) != "" {
			msgs = append(msgs, tui2.Message{Role: "system", Text: notice})
		}
	}
	return msgs
}

// appendOpenTUISystemNotices is openTUISystemNotices for a live switch: the
// rows land after SetMessages has replaced the transcript. Runs on the UI
// thread like the rest of the session-select callback.
func appendOpenTUISystemNotices(sh *tui2.Shell, notices []string) {
	if sh == nil {
		return
	}
	for _, notice := range notices {
		if strings.TrimSpace(notice) != "" {
			sh.AppendMessage(tui2.Message{Role: "system", Text: notice})
		}
	}
}

// tui2AfterActivateDeps carries the runtime objects the post-activation chain
// touches. runOpenTUI builds it from pointers that are captured by closure and
// resolved at call time, so a path may run before the swarm manager or the
// shell exists (they are nil then, and every step below is nil-safe).
type tui2AfterActivateDeps struct {
	SwarmMgr   *swarm.Manager
	Shell      *tui2.Shell
	ShareHost  *agentruntime.TunnelHost
	Store      session.Store
	Backend    *tui2.AgentBackend
	Cfg        *config.Config
	WorkingDir string
	// Task board and resume-reconciliation note (PR-K2, #6188): restored
	// for the session being entered, exactly as the switch path did on its own.
	TaskMgr     *task.Manager
	ResumeNotes *resumeNoteHolder
}

// afterActivateSession is the post-activation half of the session-switch
// chain, single-sourced for the sidebar switch, /new and the
// delete-active replacement (the delete path used to repeat only part of it,
// so the deleted session's state leaked into the replacement - #6188 review):
// the swarm namespace follows the session, the agents panel is rebuilt for it
// and the mobile/tunnel projection rebinds. openTUIBranchSession keeps its own
// copy because it switches before the shell exists; the startup path calls the
// pieces in its own order (shareHost/swarmMgr are created after the initial
// activation).
//
// The task board (PR-K2, #6188) is restored from the entered session and the
// resume-reconciliation note is recomputed and shown here too, so every path
// that activates a session - including the delete-active replacement, which
// used to skip it and inherit the deleted session's board (#6188 review) -
// ends up with the right board and note.
func afterActivateSession(deps tui2AfterActivateDeps, ses *session.Session) {
	if ses == nil {
		return
	}
	restoreOpenTUITaskBoard(deps.TaskMgr, ses)
	if deps.ResumeNotes != nil {
		if note := reconcileOpenTUIResume(deps.ResumeNotes, ses, deps.WorkingDir); note != "" && deps.Shell != nil {
			deps.Shell.AppendSystemNote(note)
		}
	}
	rebindOpenTUISwarm(deps.SwarmMgr, ses.ID)
	if deps.Shell != nil {
		deps.Shell.ResetAgents()
		// D4 (S4#54): the phone has no sidebar, so the session switch the
		// terminal just performed is projected as a system line - same wording
		// and translation as the "Switched to" toasts, no transcript row.
		if label := strings.TrimSpace(ses.Title); label != "" {
			deps.Shell.ProjectSwitchedTo(label)
		}
	}
	if deps.ShareHost != nil {
		// On the UI goroutine (selectSession -> OnSessionSelect): the seeded
		// rebind, so the snapshot's transcript read never hops to the loop
		// this call is blocking (#6233 review: 10 s stall, nil History).
		rebindOpenTUITunnelSessionFromUI(deps.Shell, deps.ShareHost, ses, deps.Store, deps.Backend, deps.Cfg, deps.WorkingDir)
	}
}

// startTUI2SignalQuit routes SIGHUP (terminal closed, ssh dropped) into the
// shell's graceful-quit path, like the deleted legacy REPL did.
// Without it the default disposition kills the process outright and none of
// runOpenTUI's defers run - session lock release, port file, run-journal
// footer, scheduler shutdown, ACP CloseAll (tui2-retirement S2#109/S6#75;
// go-opentui has no signal handling of its own). The waiter lives on its own
// goroutine so the UI thread never blocks, and acts on at most one signal.
// The returned stop function detaches the notifier once Run has returned.
func startTUI2SignalQuit(quit func()) (stop func()) {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGHUP)
	done := make(chan struct{})
	safego.Go("tui2.sighupHandler", func() { tui2SignalQuitLoop(signals, done, quit) })
	return func() {
		signal.Stop(signals)
		close(done)
	}
}

func tui2SignalQuitLoop(signals <-chan os.Signal, done <-chan struct{}, quit func()) {
	select {
	case <-signals:
		debug.Log("tui2", "SIGHUP received (terminal closed?) - initiating graceful shutdown")
		quit()
	case <-done:
	}
}

// tui2ExitTurnGrace bounds how long the exit cleanup waits for a cancelled
// turn to return before giving up on the final session sync.
const tui2ExitTurnGrace = 3 * time.Second

// tui2ExitCleanup is what runOpenTUI hands to cleanupOpenTUIExit once the
// shell's event loop has returned.
type tui2ExitCleanup struct {
	backend *tui2.AgentBackend
	shell   *tui2.Shell
	store   session.Store
	imMgr   *im.Manager
	acpMgr  *acpclient.ClientManager
	// snapshotBoard records the in-memory task board into the attached
	// session (PR-K2, #6188); it runs after the turn returned and right
	// before the final sync, so a quit mid-turn still persists the latest
	// board. Nil when no task manager is wired.
	snapshotBoard func()
}

// cleanupOpenTUIExit mirrors the legacy REPL's post-Run cleanup
// (as the deleted legacy REPL did): unbind the IM runtime (adapters and the binding
// watcher stop), close the ACP clients, persist the active session once an
// in-flight turn has returned, and delete a session that never had a user
// message together with its IM channel bindings (tui2-retirement
// S2#99/S6#70/#73). Instance unregistering stays in root.go's defer.
func cleanupOpenTUIExit(c tui2ExitCleanup) {
	if c.imMgr != nil {
		c.imMgr.UnbindSession()
	}
	if c.acpMgr != nil {
		c.acpMgr.CloseAll()
	}
	if c.backend == nil {
		return
	}
	// Whether finishTurn still ran before the loop stopped is ordering
	// dependent (the backend goroutine posts it right before returning, and
	// the app may or may not process that post before Quit takes effect), so
	// Running() cannot tell the cleanup whether the agent is still writing.
	// WaitTurnDone is the reliable signal: it returns at once when no turn
	// ever ran or the backend already returned, and otherwise waits (bounded)
	// for the agent goroutine to stop writing and close its run journal.
	if c.shell != nil && !c.shell.WaitTurnDone(tui2ExitTurnGrace) {
		debug.Log("tui2", "exit cleanup: turn still running after %s; skipping final session sync", tui2ExitTurnGrace)
		return
	}
	if c.snapshotBoard != nil {
		c.snapshotBoard()
	}
	c.backend.SyncSession()
	cleanupOpenTUIEmptySession(c.store, c.backend.Session(), c.imMgr)
}

// cleanupOpenTUIEmptySession is the legacy exit rule for the active session:
// a JSONL session without any user message is deleted (starting ggcode and
// quitting must not litter the list), and its IM channel bindings are
// released so the channels do not stay pinned to a session that no longer
// exists. A session with a user message is kept.
func cleanupOpenTUIEmptySession(store session.Store, ses *session.Session, imMgr *im.Manager) {
	jsonlStore, ok := store.(*session.JSONLStore)
	if !ok || ses == nil {
		return
	}
	wasDeleted := jsonlStore.WillCleanupIfEmpty(ses)
	if err := jsonlStore.CleanupIfEmpty(ses); err != nil {
		debug.Log("tui2", "exit cleanup: failed to delete empty session: %v", err)
		return
	}
	if wasDeleted && imMgr != nil {
		imMgr.ClearSessionBindings(ses.ID)
	}
}
