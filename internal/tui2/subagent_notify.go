package tui2

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/subagent"
)

// idleReportSource is the sub-agent manager surface the idle wake needs.
// Production passes *subagent.Manager; tests substitute a deterministic
// fake so single/batched/running/cancel semantics stay unit-testable.
type idleReportSource interface {
	IdleWakeCh() <-chan struct{}
	DrainIdleReportsSince(cutoff time.Time) []subagent.IdleReport
	ConsumeIdleWake()
	SilenceIdleReports()
	ArmIdleReports()
}

// StartSubagentIdleWake starts the one-shot listener that wakes an IDLE
// parent when a sub-agent finishes (#5700: the legacy TUI had this, TUI2 did
// not, so a finished child only surfaced after the user spoke again).
//
// Semantics:
//   - Exactly one report run per wake edge: N concurrent finishes coalesce
//     into ONE digest turn because DrainIdleReportsSince is consume-once.
//   - No wake while a turn or a compaction is running; those reports are
//     drained by the in-run completion feed at the next iteration.
//   - No wake from the cancel flow: CancelRun silences idle reports until
//     the next submission re-arms them, so an interrupted parent is never
//     self-woken by a late report.
//   - The listener stops when the shell event loop exits (s.closed) or
//     StopSubagentIdleWake is called.
func (s *Shell) StartSubagentIdleWake(mgr *subagent.Manager) {
	if s == nil || mgr == nil {
		return
	}
	s.startSubagentIdleWake(mgr)
}

func (s *Shell) startSubagentIdleWake(source idleReportSource) {
	if s == nil || source == nil {
		return
	}
	s.idleWakeOnce.Do(func() {
		s.idleWakeMu.Lock()
		s.idleWakeMgr = source
		stop := make(chan struct{})
		s.idleWakeStop = stop
		s.idleWakeMu.Unlock()

		wake := source.IdleWakeCh()
		safego.Go("tui2-subagent-idle-wake", func() {
			for {
				var closed <-chan struct{}
				if s.closed != nil {
					closed = s.closed
				}
				select {
				case <-stop:
					return
				case <-closed:
					return
				case _, ok := <-wake:
					if !ok {
						return
					}
					s.subagentIdleWake(source)
				}
			}
		})
	})
}

// StopSubagentIdleWake stops the idle-wake listener. Idempotent; the shell
// event loop also closes s.closed, which has the same effect.
func (s *Shell) StopSubagentIdleWake() {
	if s == nil {
		return
	}
	s.idleWakeMu.Lock()
	stop := s.idleWakeStop
	s.idleWakeMu.Unlock()
	if stop != nil {
		s.idleWakeStopOnce.Do(func() { close(stop) })
	}
}

// subagentIdleWake hands the wake decision to the UI thread: running-state,
// lastTurnEndedAt and startTurn are UI-thread state.
func (s *Shell) subagentIdleWake(source idleReportSource) {
	s.ui(func() { s.subagentIdleDigest(source) })
}

// subagentIdleDigest drains the reports that arrived after the last turn
// ended and submits them as ONE hidden digest turn. It must run on the UI
// thread.
func (s *Shell) subagentIdleDigest(source idleReportSource) {
	if source == nil {
		return
	}
	// A busy parent must not start a concurrent turn; the in-run completion
	// feed delivers these reports at the next iteration boundary instead.
	if s.running || s.compacting || s.backend == nil {
		return
	}
	fresh := source.DrainIdleReportsSince(s.lastTurnEndedAt)
	if len(fresh) == 0 {
		return
	}
	digest := subagent.FormatIdleReportDigest(fresh)
	if strings.TrimSpace(digest) == "" {
		return
	}
	// Agent-authored wake text is not the user refusing anything and must not
	// enter (or lift) the refusal ledger, same as cron / remote prompts.
	if inhibitor, ok := s.backend.(RefusalInhibitor); ok {
		inhibitor.InhibitNextRefusalRuleWrite()
	}
	debug.Log("tui2", "sub-agent idle wake: %d fresh report(s), submitting one digest turn", len(fresh))
	// The digest row below is the items' open target (U2).
	s.fileSubagentDoneItems(fresh, len(s.entries))
	s.appendEntry(&Entry{
		Kind: EntrySystem,
		Text: fmt.Sprintf("[subagent] idle digest · %d report(s) (%s)", len(fresh), time.Now().Format("15:04:05")),
		Done: true,
	}, true)
	// Machine-written digest: not the user's own words, so the turn carries no
	// human origin (keeps reload dedupe and session-rule recording off it).
	s.startTurnAs(digest, nil, "")
}

// idleManager returns the wired idle-report source, if any.
func (s *Shell) idleManager() idleReportSource {
	if s == nil {
		return nil
	}
	s.idleWakeMu.Lock()
	defer s.idleWakeMu.Unlock()
	return s.idleWakeMgr
}

// consumeIdleWake clears the pending wake edge at run end: reports already
// queued keep their in-run delivery slot on the next run but must not fire
// the idle wake themselves (finished-parent silence).
func (s *Shell) consumeIdleWake() {
	if mgr := s.idleManager(); mgr != nil {
		mgr.ConsumeIdleWake()
	}
}

// silenceIdleWake drops pending reports and disarms the wake for the cancel
// flow; armIdleWake re-enables it on the next submission.
func (s *Shell) silenceIdleWake() {
	if mgr := s.idleManager(); mgr != nil {
		mgr.SilenceIdleReports()
	}
}

func (s *Shell) armIdleWake() {
	if mgr := s.idleManager(); mgr != nil {
		mgr.ArmIdleReports()
	}
}
