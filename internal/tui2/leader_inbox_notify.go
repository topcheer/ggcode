package tui2

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

const (
	// leaderInboxSummaryRunes bounds one report's summary line in the
	// idle-wake digest.
	leaderInboxSummaryRunes = 200
	// leaderInboxContentRunes bounds one report's body. Reports are
	// self-contained notes; the full text stays retrievable through the
	// worker's own result channel.
	leaderInboxContentRunes = 800
)

// StartLeaderInboxIdleWake starts the listener that wakes an IDLE leader when
// a worker report lands in the session leader inbox (workstream 3b).
//
// Why: the agent's turn-start feed only injects reports when a turn begins,
// so an idle leader never sees a worker's report_to_leader push until the
// user speaks again. This listener turns one inbox wake edge into at most one
// batched digest turn.
//
// Semantics (symmetric with StartSubagentIdleWake):
//   - Exactly one digest turn per wake: Drain is consume-once, so N reports
//     coalesce into a single digest turn.
//   - No wake while a turn or compaction runs; those reports are delivered by
//     the agent's in-run turn-start feed at the next iteration.
//   - CancelRun silences the wake (CancelRun -> LeaderInboxStore.SilenceWake)
//     until the next submission re-arms it, so an interrupted leader is never
//     woken by a late worker report.
//   - The listener stops with the shell event loop (s.closed) or via
//     StopLeaderInboxIdleWake.
func (s *Shell) StartLeaderInboxIdleWake(store *toolpkg.LeaderInboxStore, sessionID func() string) {
	if s == nil || store == nil || sessionID == nil {
		return
	}
	s.leaderWakeOnce.Do(func() {
		s.leaderWakeMu.Lock()
		s.leaderWakeStore = store
		s.leaderWakeSession = sessionID
		stop := make(chan struct{})
		s.leaderWakeStop = stop
		s.leaderWakeMu.Unlock()

		wake := store.WakeCh()
		safego.Go("tui2-leader-inbox-idle-wake", func() {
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
					s.leaderInboxWake()
				}
			}
		})
	})
}

// StopLeaderInboxIdleWake stops the listener. Idempotent; the shell event loop
// closing s.closed has the same effect.
func (s *Shell) StopLeaderInboxIdleWake() {
	if s == nil {
		return
	}
	s.leaderWakeMu.Lock()
	stop := s.leaderWakeStop
	s.leaderWakeMu.Unlock()
	if stop != nil {
		s.leaderWakeStopOnce.Do(func() { close(stop) })
	}
}

// leaderInboxWake hands the wake decision to the UI thread: running-state,
// lastTurnEndedAt and startTurn are UI-thread state.
func (s *Shell) leaderInboxWake() {
	s.ui(func() { s.leaderInboxIdleDigest() })
}

// leaderInboxIdleDigest drains the session inbox and submits the reports as
// ONE hidden digest turn. Must run on the UI thread.
func (s *Shell) leaderInboxIdleDigest() {
	s.leaderWakeMu.Lock()
	store := s.leaderWakeStore
	sessionID := s.leaderWakeSession
	s.leaderWakeMu.Unlock()
	if store == nil || sessionID == nil {
		return
	}
	// A busy leader must not start a concurrent turn; the agent's turn-start
	// feed delivers these reports in-run instead.
	if s.running || s.compacting || s.backend == nil {
		return
	}
	sid := strings.TrimSpace(sessionID())
	if sid == "" {
		return
	}
	msgs := store.Drain(sid)
	if len(msgs) == 0 {
		return
	}
	digest := FormatLeaderInboxDigest(msgs)
	if strings.TrimSpace(digest) == "" {
		return
	}
	// Agent-authored wake text is not the user refusing anything and must not
	// enter (or lift) the refusal ledger, same as cron / remote prompts.
	if inhibitor, ok := s.backend.(RefusalInhibitor); ok {
		inhibitor.InhibitNextRefusalRuleWrite()
	}
	debug.Log("tui2", "leader inbox idle wake: %d report(s), submitting one digest turn", len(msgs))
	s.appendEntry(&Entry{
		Kind: EntrySystem,
		Text: fmt.Sprintf("[leader] idle digest · %d report(s) (%s)", len(msgs), time.Now().Format("15:04:05")),
		Done: true,
	}, true)
	// Machine-written digest: not the user's own words, so the turn carries no
	// human origin (keeps reload dedupe and session-rule recording off it).
	s.startTurnAs(digest, nil, "")
}

// FormatLeaderInboxDigest renders drained leader-inbox reports as the single
// synthetic user turn that wakes an idle leader. Each entry carries From,
// Kind, Summary and a truncated Content so the leader can act without a
// second pull (the reports are consumed by this delivery).
func FormatLeaderInboxDigest(msgs []toolpkg.InboxMessage) string {
	if len(msgs) == 0 {
		return ""
	}
	var b strings.Builder
	if len(msgs) == 1 {
		b.WriteString("A worker report arrived in your leader inbox while you were idle:\n")
	} else {
		fmt.Fprintf(&b, "%d worker reports arrived in your leader inbox while you were idle:\n", len(msgs))
	}
	for _, m := range msgs {
		from := strings.TrimSpace(m.From)
		if from == "" {
			from = "worker"
		}
		kind := strings.TrimSpace(m.Kind)
		if kind == "" {
			kind = "worker"
		}
		line := fmt.Sprintf("- %s (%s)", from, kind)
		if m.Seq != 0 {
			line = fmt.Sprintf("- [#%d] %s (%s)", m.Seq, from, kind)
		}
		summary := truncateRunes(m.Summary, leaderInboxSummaryRunes)
		if summary != "" {
			line += ": " + summary
		}
		b.WriteString(line + "\n")
		content := truncateRunes(m.Content, leaderInboxContentRunes)
		if content != "" && content != summary {
			b.WriteString("  " + strings.ReplaceAll(content, "\n", "\n  ") + "\n")
		}
	}
	b.WriteString("These reports were consumed by this delivery - leader_inbox will not return them again. Act on anything that unblocks your current task; otherwise continue what you were doing.")
	return b.String()
}

// leaderWake returns the wired wake store, if any.
func (s *Shell) leaderWake() *toolpkg.LeaderInboxStore {
	if s == nil {
		return nil
	}
	s.leaderWakeMu.Lock()
	defer s.leaderWakeMu.Unlock()
	return s.leaderWakeStore
}

// consumeLeaderWake clears a pending wake edge at run end: reports already
// queued keep their in-run turn-start delivery slot but must not fire the
// idle wake themselves (finished-leader silence).
func (s *Shell) consumeLeaderWake() {
	if store := s.leaderWake(); store != nil {
		store.ConsumeWake()
	}
}

// silenceLeaderWake disarms the idle wake for the cancel flow; worker reports
// still enqueue (they are never dropped) and the next submission re-arms the
// wake.
func (s *Shell) silenceLeaderWake() {
	if store := s.leaderWake(); store != nil {
		store.SilenceWake()
	}
}

// armLeaderWake re-enables the idle wake after a cancel silenced it.
func (s *Shell) armLeaderWake() {
	if store := s.leaderWake(); store != nil {
		store.ArmWake()
	}
}
