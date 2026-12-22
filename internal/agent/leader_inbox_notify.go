package agent

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
)

const (
	// leaderInboxSummaryRunes bounds one report's summary line in the
	// injected batch; the report's content itself goes in verbatim (see
	// injectLeaderInboxReports) so the leader never needs a second turn to
	// read what the worker wrote.
	leaderInboxSummaryRunes = 200
	// leaderInboxSeenCap bounds the defensive duplicate-suppression set. The
	// feed contract is consume-once (tool.LeaderInboxStore.Drain), so this
	// map only guards against a misbehaving feed; it must not grow without
	// limit over a long session.
	leaderInboxSeenCap = 1024
)

// LeaderInboxEntry is one pending worker->leader report surfaced at the
// start of a leader turn. The feed that produces entries is consume-once
// (drain semantics), so an entry is delivered to the model exactly once.
type LeaderInboxEntry struct {
	Seq     uint64
	From    string
	Kind    string // "subagent" (agent-*), "teammate" (tm-*), or "worker"
	Summary string
	Content string
	At      time.Time
}

// SetLeaderInboxFeed installs the turn-start feed that drains pending
// worker->leader reports for the current session. The feed is called once
// per conversation-loop iteration, before the model request; it must return
// (and consume) only reports that are still pending. TUI2 wires it to
// tool.LeaderInboxStore.Drain, keeping the manual leader_inbox tool as the
// explicit pull path.
func (a *Agent) SetLeaderInboxFeed(fn func() []LeaderInboxEntry) {
	a.mu.Lock()
	a.leaderInboxFeed = fn
	a.leaderInboxNotifiedMu.Lock()
	// A replacement feed (session rebind / re-wiring) starts a new sequence
	// space; stale ids must not suppress its first batch.
	a.leaderInboxNotified = nil
	a.leaderInboxNotifiedMu.Unlock()
	a.mu.Unlock()
}

// injectLeaderInboxReports delivers pending worker->leader reports as ONE
// synthetic user message at the start of a turn. A report drained by the
// feed is consumed by construction; the seen-set is a defensive guard
// against a feed that returns the same message twice.
func (a *Agent) injectLeaderInboxReports() bool {
	a.mu.RLock()
	feed := a.leaderInboxFeed
	a.mu.RUnlock()
	if feed == nil {
		return false
	}
	entries := feed()
	if len(entries) == 0 {
		return false
	}

	a.leaderInboxNotifiedMu.Lock()
	defer a.leaderInboxNotifiedMu.Unlock()
	if a.leaderInboxNotified == nil || len(a.leaderInboxNotified) >= leaderInboxSeenCap {
		a.leaderInboxNotified = make(map[uint64]bool)
	}
	fresh := make([]LeaderInboxEntry, 0, len(entries))
	for _, e := range entries {
		if e.Seq != 0 {
			if a.leaderInboxNotified[e.Seq] {
				continue
			}
			a.leaderInboxNotified[e.Seq] = true
		}
		fresh = append(fresh, e)
	}
	if len(fresh) == 0 {
		return false
	}

	var b strings.Builder
	if len(fresh) == 1 {
		b.WriteString("A worker report arrived in your leader inbox:\n")
	} else {
		b.WriteString(fmt.Sprintf("%d worker reports arrived in your leader inbox:\n", len(fresh)))
	}
	for _, e := range fresh {
		from := strings.TrimSpace(e.From)
		if from == "" {
			from = "worker"
		}
		kind := strings.TrimSpace(e.Kind)
		if kind == "" {
			kind = "worker"
		}
		line := fmt.Sprintf("- %s (%s)", from, kind)
		if e.Seq != 0 {
			line = fmt.Sprintf("- [#%d] %s (%s)", e.Seq, from, kind)
		}
		if s := truncateRunes(strings.TrimSpace(e.Summary), leaderInboxSummaryRunes); s != "" {
			line += ": " + s
		}
		b.WriteString(line + "\n")
		// Content verbatim: a truncated note sent the leader to the worker's
		// result channel for the rest, i.e. another full-context turn.
		if c := strings.TrimSpace(e.Content); c != "" && c != strings.TrimSpace(e.Summary) {
			b.WriteString("  " + strings.ReplaceAll(c, "\n", "\n  ") + "\n")
		}
	}
	b.WriteString("These reports were pushed with report_to_leader and consumed by this delivery - leader_inbox will not return them again. Act on anything that unblocks your current task; otherwise continue what you were doing.")

	debug.Log("agent", "injecting leader inbox reports (n=%d)", len(fresh))
	a.contextManager.Add(provider.Message{
		Role: "user",
		Content: []provider.ContentBlock{{
			Type: "text",
			Text: b.String(),
		}},
	})
	return true
}
