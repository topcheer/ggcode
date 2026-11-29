package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/util"
)

// maxSidebarSubAgents caps how many sub-agent rows the sidebar lists.
const maxSidebarSubAgents = 8

// subAgentSidebarLinger is how long a finished run (done / failed /
// cancelled) stays listed before it is dropped from the sidebar. The section
// exists to make live work visible; terminal rows only linger so the user can
// see a run finish, then get out of the way.
const subAgentSidebarLinger = 30 * time.Second

func isTerminalSubAgentStatus(st subagent.Status) bool {
	switch st {
	case subagent.StatusCompleted, subagent.StatusFailed, subagent.StatusCancelled:
		return true
	}
	return false
}

// subAgentSidebarIcon returns the status bullet shown before each sub-agent
// row (same icon vocabulary as the Swarm Teams section).
func subAgentSidebarIcon(status subagent.Status) string {
	switch status {
	case subagent.StatusRunning:
		return "▶"
	case subagent.StatusPending:
		return "◌"
	case subagent.StatusCompleted:
		return "✓"
	case subagent.StatusFailed:
		return "✗"
	default: // StatusCancelled
		return "⊘"
	}
}

// subAgentSidebarStatusLabel maps a Status to the short word shown in the row.
func subAgentSidebarStatusLabel(status subagent.Status) string {
	switch status {
	case subagent.StatusRunning:
		return "running"
	case subagent.StatusPending:
		return "pending"
	case subagent.StatusCompleted:
		return "done"
	case subagent.StatusFailed:
		return "failed"
	default:
		return "cancelled"
	}
}

// subAgentSidebarDetail returns the second line under a sub-agent row: what
// it is doing right now (current tool, else progress summary) for live runs,
// or the error for failed ones. Empty means no detail line.
func subAgentSidebarDetail(sa subagent.Snapshot) string {
	switch sa.Status {
	case subagent.StatusRunning, subagent.StatusPending:
		if tool := strings.TrimSpace(sa.CurrentTool); tool != "" {
			return tool
		}
		if tool := strings.TrimSpace(sa.CurrentPhase); tool != "" {
			return tool
		}
		return strings.TrimSpace(sa.ProgressSummary)
	case subagent.StatusFailed:
		return strings.TrimSpace(sa.Error)
	default:
		return ""
	}
}

// subAgentSidebarRows renders one sub-agent as one or two lines:
// name / status, then the detail line (current tool or error) when present.
func subAgentSidebarRows(sa subagent.Snapshot, width int) []string {
	name := strings.TrimSpace(sa.Name)
	if name == "" {
		name = sa.ID
	}
	line := fmt.Sprintf("  %s %s %s", subAgentSidebarIcon(sa.Status), name, subAgentSidebarStatusLabel(sa.Status))
	rows := []string{util.Truncate(line, width)}
	if detail := subAgentSidebarDetail(sa); detail != "" {
		rows = append(rows, util.Truncate("    "+detail, width))
	}
	return rows
}

// sortSubAgentSnapsForSidebar orders live runs first (running before pending,
// oldest first), then finished ones newest-first, so a run sinks below the
// ones still working and leaves the list once its linger window ends.
func sortSubAgentSnapsForSidebar(snaps []subagent.Snapshot) {
	rank := func(s subagent.Snapshot) int {
		switch s.Status {
		case subagent.StatusRunning:
			return 0
		case subagent.StatusPending:
			return 1
		default:
			return 2
		}
	}
	sort.SliceStable(snaps, func(i, j int) bool {
		ri, rj := rank(snaps[i]), rank(snaps[j])
		if ri != rj {
			return ri < rj
		}
		if ri < 2 {
			return snaps[i].CreatedAt.Before(snaps[j].CreatedAt)
		}
		return snaps[i].EndedAt.After(snaps[j].EndedAt)
	})
}

// refreshSubAgentSnapshot re-caches the sub-agent roster for the sidebar.
// Snapshot copies a handful of small structs under the manager lock, so this
// is cheap enough to run per sub-agent update message (which the manager
// already throttles to ~100 ms per live agent).
func (m *Model) refreshSubAgentSnapshot() {
	if m.subAgentMgr == nil {
		return
	}
	agents := m.subAgentMgr.List()
	snaps := make([]subagent.Snapshot, 0, len(agents))
	for _, sa := range agents {
		if snap, ok := m.subAgentMgr.Snapshot(sa.ID); ok {
			snaps = append(snaps, snap)
		}
	}
	sortSubAgentSnapsForSidebar(snaps)
	m.subAgentSnaps = snaps
}

// visibleSubAgentSnaps returns the cached snapshots the sidebar should show at
// now: every live run plus finished runs still inside their linger window.
func (m Model) visibleSubAgentSnaps(now time.Time) []subagent.Snapshot {
	out := make([]subagent.Snapshot, 0, len(m.subAgentSnaps))
	for _, sa := range m.subAgentSnaps {
		if isTerminalSubAgentStatus(sa.Status) && !sa.EndedAt.IsZero() && now.Sub(sa.EndedAt) >= subAgentSidebarLinger {
			continue
		}
		out = append(out, sa)
	}
	return out
}

// nextSubAgentExpiry returns the instant the oldest still-visible finished
// row drops out, and whether any such row exists.
func (m Model) nextSubAgentExpiry(now time.Time) (time.Time, bool) {
	var next time.Time
	for _, sa := range m.subAgentSnaps {
		if !isTerminalSubAgentStatus(sa.Status) || sa.EndedAt.IsZero() {
			continue
		}
		at := sa.EndedAt.Add(subAgentSidebarLinger)
		if !at.After(now) {
			at = now
		}
		if next.IsZero() || at.Before(next) {
			next = at
		}
	}
	return next, !next.IsZero()
}

// subAgentSidebarExpireCmd arms a one-shot tick for the next finished row to
// leave the linger window, so the row disappears even when nothing else is
// happening in the UI. Nil when there is nothing pending.
func (m Model) subAgentSidebarExpireCmd() tea.Cmd {
	now := time.Now()
	at, ok := m.nextSubAgentExpiry(now)
	if !ok {
		return nil
	}
	delay := max(time.Until(at), time.Millisecond)
	return tea.Tick(delay, func(time.Time) tea.Msg { return subAgentSidebarExpireMsg{} })
}

// handleSubAgentSidebarExpireMsg drops finished rows that have lingered long
// enough and re-arms for the next one (several runs may finish at different
// times while the parent stays idle).
func (m Model) handleSubAgentSidebarExpireMsg(_ subAgentSidebarExpireMsg) (Model, tea.Cmd) {
	now := time.Now()
	kept := m.subAgentSnaps[:0]
	for _, sa := range m.subAgentSnaps {
		if isTerminalSubAgentStatus(sa.Status) && !sa.EndedAt.IsZero() && now.Sub(sa.EndedAt) >= subAgentSidebarLinger {
			continue
		}
		kept = append(kept, sa)
	}
	m.subAgentSnaps = kept
	return m, m.subAgentSidebarExpireCmd()
}

// renderSidebarSubAgentSection renders the Sub-agents sidebar section: the
// one-shot runs from spawn_agent / delegate / use_namedagent / fork skills.
// Persistent swarm teammates are NOT listed here - they have their own
// Swarm Teams section. Hidden entirely while nothing is running and no run
// finished within the last subAgentSidebarLinger.
func (m Model) renderSidebarSubAgentSection() string {
	snaps := m.visibleSubAgentSnaps(time.Now())
	if len(snaps) == 0 {
		return ""
	}
	width := max(12, m.sidebarWidth()-4)
	active := 0
	for _, sa := range snaps {
		if !isTerminalSubAgentStatus(sa.Status) {
			active++
		}
	}
	title := fmt.Sprintf("Sub-agents (%d)", len(snaps))
	if active > 0 {
		title = fmt.Sprintf("Sub-agents (%d active, %d total)", active, len(snaps))
	}
	rows := []string{m.renderSidebarSectionTitle(title)}
	visible := snaps
	if len(visible) > maxSidebarSubAgents {
		visible = visible[:maxSidebarSubAgents]
	}
	for _, sa := range visible {
		rows = append(rows, subAgentSidebarRows(sa, width)...)
	}
	if hidden := len(snaps) - len(visible); hidden > 0 {
		rows = append(rows, util.Truncate(fmt.Sprintf("  … +%d more", hidden), width))
	}
	return strings.Join(rows, "\n")
}

// renderSidebarLiveSections renders the sidebar sections that track live
// workers (Swarm Teams + Sub-agents) as one block. Both sidebar layouts
// (with and without the task tracker) go through here so neither can hide
// one of them again (#5874).
func (m Model) renderSidebarLiveSections() string {
	parts := make([]string, 0, 2)
	if s := m.renderSidebarSwarmSection(); s != "" {
		parts = append(parts, s)
	}
	if s := m.renderSidebarSubAgentSection(); s != "" {
		parts = append(parts, "", s)
	}
	return strings.Join(parts, "\n")
}
