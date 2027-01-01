package main

import (
	"os"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/cron"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/restart"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// The agent-requested restart fires when the turn that armed it has gone
// idle: the tool's result halts the agent loop, but the turn's own unwinding
// (the final session sync, the receipts) must land first. The poll runs on the
// UI loop; a turn that never goes idle (an autonomous loop, a stuck tool) is
// cut at the hard cap, as the legacy TUI's restart arm did (#5367).
const (
	tui2RestartPoll    = 500 * time.Millisecond
	tui2RestartGrace   = 2 // idle polls before the exec: one tick of post-turn flush
	tui2RestartHardCap = 5 * time.Minute
)

// tui2RestartShell is the shell surface the requester drives: the real
// *tui2.Shell, or a fake in tests.
type tui2RestartShell interface {
	Running() bool
	Post(fn func())
	AppendSystemNote(text string)
}

// tui2RestartRequester is the open TUI's toolpkg.RestartRequester. The agent's
// `restart` tool (reason required, #5753 arm record, resume nudge) execs the
// running binary on the current session through the same restartOpenTUI the
// human /restart and the IM /restart run. The legacy Bubble Tea REPL wired it
// (internal/tui/repl.go); the tui2 runtime lost it in the retirement (S2 row
// 117) and the tool - hidden while it has no requester - never reached the
// model, which had to ask the human to restart.
type tui2RestartRequester struct {
	sh         tui2RestartShell
	restartNow func(debugMode bool)
	hardCap    time.Duration
	poll       time.Duration
	// name is the requesting agent ("home" or a seat name): the Room notice
	// names it, since every agent of the process can request the restart.
	name string
	// announce posts the Room notice before the exec (nil: no Room).
	announce func(from, text string)
}

// RequestRestart announces the reason in the transcript and arms the exec for
// the end of the turn (see the constants above). Called from the agent
// goroutine; everything after the announcement runs on the UI loop.
func (rq *tui2RestartRequester) RequestRestart(reason string, debugMode bool) {
	if debugMode {
		_ = os.Setenv("GGCODE_DEBUG", "1")
	}
	debug.Log("restart", "agent-requested restart armed (fires when the turn goes idle, hard cap %s): %s", rq.hardCap, reason)
	if r := strings.TrimSpace(reason); r != "" {
		rq.sh.AppendSystemNote("Restarting: " + r + " (your session resumes automatically)")
	}
	// The other agents of the process share its fate: tell the Room before
	// the exec so an in-flight turn elsewhere can wrap up (the hard cap still
	// cuts it - the restart is not a home privilege, see wireSeatTools).
	if rq.announce != nil {
		rq.announce(rq.name, "restart requested by "+rq.name+": "+strings.TrimSpace(reason)+
			" (execs when "+rq.name+"'s turn goes idle, hard cap "+rq.hardCap.String()+
			"; other in-flight turns may be interrupted; sessions resume automatically)")
	}
	armedAt := time.Now()
	idle := 0
	var tick func()
	tick = func() {
		if rq.sh.Running() {
			idle = 0
			waited := time.Since(armedAt)
			if waited < rq.hardCap {
				time.AfterFunc(rq.poll, func() { rq.sh.Post(tick) })
				return
			}
			debug.Log("restart", "restart armed %s behind a continuously active turn; firing hard cap", waited.Round(time.Second))
			rq.sh.AppendSystemNote("Restart armed " + waited.Round(time.Second).String() + " ago never went idle (turn kept running); firing the hard cap now. In-flight turn work may be interrupted.")
		} else if idle++; idle < tui2RestartGrace {
			// The turn returned: let its post-turn flush land before the exec.
			time.AfterFunc(rq.poll, func() { rq.sh.Post(tick) })
			return
		}
		debug.Log("restart", "agent-requested restart: turn idle, firing")
		rq.restartNow(debugMode)
	}
	rq.sh.Post(tick)
}

// ExecTargetPath is the binary the restart execs (#5367: a wrapper or an
// installed copy is visible at arm time).
func (rq *tui2RestartRequester) ExecTargetPath() string {
	binary, err := restart.ResolveBinary()
	if err != nil {
		return ""
	}
	return binary
}

// ExecTargetRevision is the running image's vcs.revision (the target's own
// revision is read from the file by the tool).
func (rq *tui2RestartRequester) ExecTargetRevision() string { return restart.SelfRevision() }

// wireOpenTUIRestartTool gives the registry's `restart` builtin the open TUI's
// requester, the resume-nudge scheduler (nil disables the nudge) and the
// pre-arm smoke gate (#5553). Without a requester the tool stays hidden
// (Available() false) and the model has to ask the human to restart. name is
// the requesting agent and announce its Room notice hook (nil: no Room).
func wireOpenTUIRestartTool(registry *toolpkg.Registry, sh tui2RestartShell, nudger *cron.Scheduler, restartNow func(bool), name string, announce func(from, text string)) {
	if registry == nil || sh == nil {
		return
	}
	rt, ok := registry.Get("restart")
	if !ok {
		return
	}
	rtt, ok := rt.(*toolpkg.RestartTool)
	if !ok {
		return
	}
	rtt.Requester = &tui2RestartRequester{sh: sh, restartNow: restartNow, hardCap: tui2RestartHardCap, poll: tui2RestartPoll, name: name, announce: announce}
	if nudger != nil {
		rtt.Nudger = nudger
	}
	rtt.Smoke = toolpkg.RestartSmoke
}

// roomNoticePoster returns the Room announcer for restart arms; nil without a
// fleet (no Room to tell).
func roomNoticePoster(fleet *peers.Fleet) func(from, text string) {
	if fleet == nil {
		return nil
	}
	return func(from, text string) {
		if room := fleet.Room(); room != nil {
			_, _ = room.Post(from, text, peers.KindNotice)
		}
	}
}
