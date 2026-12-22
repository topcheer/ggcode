package subagent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/util"
)

// IdleReport is the one-shot wake-up report a child sub-agent delivers to
// its parent when it enters a terminal (idle) state (#5700). Exactly one
// report is queued per child, at its first terminal transition; the report
// is dequeued exactly once by whichever consumer wins the drain (the
// parent's in-run completion feed or the idle wake), so consecutive idles
// never double-wake the parent.
type IdleReport struct {
	ID   string
	Name string
	// SessionID is the session that spawned the child (workstream 5a); the
	// queue only ever delivers reports of the manager's current session, so a
	// finished run can never wake a parent that moved on to another session.
	SessionID string
	Status    Status
	// Summary is the short output preview (bounded by idleReportSummaryRunes)
	// kept for the legacy TUI's report listing.
	Summary string
	// Result is the run's full result (or full error text) as stored on the
	// agent - already bounded by the manager's result cap, with a receipt
	// path inside when the original output was larger. The parent gets it
	// verbatim in the completion notice (in-run and idle-wake) so it never
	// has to spend a harvest turn on wait_agent to read what the child said.
	Result string
	At     time.Time
}

const (
	// maxIdleReports bounds the pending idle-report queue (#5700
	// multi-child backpressure). Overflow drops the newest report and
	// counts it; the child's full result stays retrievable via
	// wait_agent/list_agents polling, which is the documented fallback.
	maxIdleReports = 64

	// idleReportSummaryRunes bounds the per-report output preview carried
	// in the queue for the UI listing; the full output travels in Result.
	idleReportSummaryRunes = 400
)

// enqueueIdleReport records sa's terminal transition into the idle-report
// queue. First-transition-wins: the per-agent flag under sa.mu makes
// double-Complete, Complete-after-Cancel and watchdog races enqueue at most
// one report per child. Caller must not hold sa.mu or idleMu.
func (m *Manager) enqueueIdleReport(sa *SubAgent) {
	sa.mu.Lock()
	if sa.idleReportSent {
		sa.mu.Unlock()
		return
	}
	sa.idleReportSent = true
	rep := IdleReport{
		ID:        sa.ID,
		Name:      sa.Name,
		SessionID: sa.SessionID,
		Status:    sa.Status,
		At:        time.Now(),
	}
	switch {
	case sa.Error != nil && sa.Result != "":
		// A failed run keeps its partial output and says why it failed; the
		// parent used to see only the output and re-spawn blindly.
		rep.Summary = util.Truncate(sa.Result, idleReportSummaryRunes)
		rep.Result = sa.Result + "\n\n[error] " + sa.Error.Error()
	case sa.Result != "":
		rep.Summary = util.Truncate(sa.Result, idleReportSummaryRunes)
		rep.Result = sa.Result
	case sa.Error != nil && !errors.Is(sa.Error, context.Canceled):
		// A user cancel carries nothing to read: the status line says CANCELLED.
		rep.Summary = util.Truncate(sa.Error.Error(), idleReportSummaryRunes)
		rep.Result = sa.Error.Error()
	}
	sa.mu.Unlock()

	m.idleMu.Lock()
	defer m.idleMu.Unlock()
	if m.idleSilenced {
		debug.Log("subagent", "idle-report silenced (parent cancelled), dropping report for %s (poll via wait_agent)", rep.ID)
		return
	}
	if m.idleSession != "" && rep.SessionID != m.idleSession {
		// A run that outlived its session (cancelled on switch, finishing
		// late) must never inject its result into the new session.
		debug.Log("subagent", "idle-report for old session %q dropped (current %q), agent %s", rep.SessionID, m.idleSession, rep.ID)
		return
	}
	if len(m.idleQueue) >= maxIdleReports {
		m.idleDropped++
		debug.Log("subagent", "idle-report queue full (%d): dropping report for %s (poll via wait_agent)", maxIdleReports, rep.ID)
		return
	}
	m.idleQueue = append(m.idleQueue, rep)
	select {
	case m.idleWake <- struct{}{}:
	default:
	}
}

// refreshIdleReport backfills a queued report's preview and result when a
// late result arrives for an agent whose report was enqueued with an empty
// summary (Complete's backfill path). No-op when no report is queued for the
// agent.
func (m *Manager) refreshIdleReport(sa *SubAgent) {
	sa.mu.Lock()
	id, result := sa.ID, sa.Result
	sa.mu.Unlock()
	if result == "" {
		return
	}
	m.idleMu.Lock()
	defer m.idleMu.Unlock()
	for i := range m.idleQueue {
		if m.idleQueue[i].ID == id && m.idleQueue[i].Summary == "" {
			m.idleQueue[i].Summary = util.Truncate(result, idleReportSummaryRunes)
			m.idleQueue[i].Result = result
			return
		}
	}
}

func (m *Manager) consumeWakeLocked() {
	select {
	case <-m.idleWake:
	default:
	}
}

// DrainIdleReports atomically drains every pending report (consume-once:
// drained reports are never returned again) and clears the wake edge.
// This is the in-run delivery path: the parent's completion feed drains
// the queue at each conversation-loop iteration boundary, so reports
// enqueued mid-turn are delivered in-turn instead of being lost (#5700).
func (m *Manager) DrainIdleReports() []IdleReport {
	m.idleMu.Lock()
	defer m.idleMu.Unlock()
	m.consumeWakeLocked()
	if len(m.idleQueue) == 0 {
		return nil
	}
	if m.idleSession == "" {
		out := m.idleQueue
		m.idleQueue = nil
		return out
	}
	out := make([]IdleReport, 0, len(m.idleQueue))
	for _, r := range m.idleQueue {
		if r.SessionID == m.idleSession {
			out = append(out, r)
		}
		// Reports of any other session are stale: dropped, never delivered.
	}
	m.idleQueue = nil
	if len(out) == 0 {
		return nil
	}
	return out
}

// DrainIdleReportsSince consumes only reports enqueued after cutoff and
// keeps older ones queued. The idle wake uses this split so reports that
// were already pending when the parent's previous run ended (delivered by
// the next run's in-run feed) do not self-wake a freshly finished parent,
// while reports arriving while the parent is idle wake it exactly once
// with a batched digest (#5700 finished-parent silence). Reports of any
// other session are never returned (workstream 5a).
func (m *Manager) DrainIdleReportsSince(cutoff time.Time) []IdleReport {
	m.idleMu.Lock()
	defer m.idleMu.Unlock()
	m.consumeWakeLocked()
	var fresh []IdleReport
	kept := m.idleQueue[:0]
	for _, r := range m.idleQueue {
		if m.idleSession != "" && r.SessionID != m.idleSession {
			// Stale report from a previous session: drop, never deliver.
			continue
		}
		if r.At.After(cutoff) {
			fresh = append(fresh, r)
		} else {
			kept = append(kept, r)
		}
	}
	m.idleQueue = kept
	return fresh
}

// IdleWakeCh exposes the edge-triggered wake signal (capacity 1) for
// channel-based consumers. Signalled on enqueue; consumed by any drain.
func (m *Manager) IdleWakeCh() <-chan struct{} {
	return m.idleWake
}

// ConsumeIdleWake clears a pending wake edge without dropping queued
// reports. Called when a parent run ends: reports already queued keep
// their in-run delivery slot at the next run's iteration boundary, but
// they must not fire the idle wake themselves.
func (m *Manager) ConsumeIdleWake() {
	m.idleMu.Lock()
	m.consumeWakeLocked()
	m.idleMu.Unlock()
}

// SilenceIdleReports drops every pending report and disarms the queue.
// Used when the parent explicitly cancels its run: pending reports are
// silenced (the opencode interrupted-parent self-wake defect), and
// reports arising from the cancel's own CancelAll are dropped too. Full
// results remain retrievable via wait_agent/list_agents polling. The
// queue re-arms on the next user-initiated submission (ArmIdleReports).
func (m *Manager) SilenceIdleReports() {
	m.idleMu.Lock()
	defer m.idleMu.Unlock()
	m.idleSilenced = true
	dropped := 0
	if m.idleSession == "" {
		dropped = len(m.idleQueue)
		m.idleQueue = nil
	} else {
		kept := m.idleQueue[:0]
		for _, r := range m.idleQueue {
			if r.SessionID == m.idleSession {
				dropped++
				continue
			}
			kept = append(kept, r)
		}
		m.idleQueue = kept
	}
	m.consumeWakeLocked()
	if dropped > 0 {
		debug.Log("subagent", "idle-reports silenced: dropped %d pending report(s) (poll via wait_agent)", dropped)
	}
}

// ArmIdleReports re-enables enqueueing after SilenceIdleReports. Wired to
// the parent's next user-initiated turn so a cancelled run never leaves
// the wake permanently disarmed.
func (m *Manager) ArmIdleReports() {
	m.idleMu.Lock()
	m.idleSilenced = false
	m.idleMu.Unlock()
}

// rebindIdleSession points the queue at a new session and drops every queued
// report that belongs to another one (workstream 5a). Called by SetSession;
// the wake edge is cleared so a stale report that was already signalled can
// never wake the new session's parent.
func (m *Manager) rebindIdleSession(sessionID string) {
	m.idleMu.Lock()
	defer m.idleMu.Unlock()
	m.idleSession = sessionID
	dropped := 0
	kept := m.idleQueue[:0]
	for _, r := range m.idleQueue {
		if r.SessionID != sessionID {
			dropped++
			continue
		}
		kept = append(kept, r)
	}
	if len(kept) == 0 {
		m.idleQueue = nil
		m.consumeWakeLocked()
	} else {
		m.idleQueue = kept
	}
	if dropped > 0 {
		debug.Log("subagent", "idle-report session rebind to %q dropped %d old report(s)", sessionID, dropped)
	}
}

// IdleReportStats reports the queue depth and the number of reports
// dropped by the bound (#5700 backpressure observability).
func (m *Manager) IdleReportStats() (pending int, dropped int) {
	m.idleMu.Lock()
	defer m.idleMu.Unlock()
	return len(m.idleQueue), m.idleDropped
}

// FormatIdleReportDigest renders drained idle reports as the single
// synthetic user turn that wakes an idle parent (#5700). Batching keeps the
// wake cost at one model turn regardless of how many children finished
// while the parent was idle. Each line carries the child's ID, name,
// terminal status and result summary so the parent can decide whether to
// harvest the full output with wait_agent.
func FormatIdleReportDigest(reports []IdleReport) string {
	if len(reports) == 0 {
		return ""
	}
	var b strings.Builder
	if len(reports) == 1 {
		b.WriteString("A sub-agent run finished while you were idle. Its full result is below:\n")
	} else {
		b.WriteString(fmt.Sprintf("%d sub-agent runs finished while you were idle. Their full results are below:\n", len(reports)))
	}
	for _, r := range reports {
		name := r.Name
		if name == "" {
			name = r.ID
		}
		status := "completed"
		if r.Status != StatusCompleted {
			status = strings.ToUpper(string(r.Status))
		}
		b.WriteString(fmt.Sprintf("\n=== %s (%s): %s ===\n", r.ID, name, status))
		body := strings.TrimSpace(r.Result)
		if body == "" {
			body = strings.TrimSpace(r.Summary)
		}
		if body == "" {
			body = "(no output was produced; list_agents shows this run's events)"
		}
		b.WriteString(body + "\n")
	}
	b.WriteString("\nThe results above are complete (a [full receipt: ...] line inside a result points at an even longer original). Use them directly; do not re-spawn, and do not call wait_agent for these runs.")
	return b.String()
}
