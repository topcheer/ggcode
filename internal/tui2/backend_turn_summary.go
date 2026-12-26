package tui2

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/topcheer/ggcode/internal/checkpoint"
	"github.com/topcheer/ggcode/internal/diff"
	"github.com/topcheer/ggcode/internal/metrics"
	"github.com/topcheer/ggcode/internal/util"
)

// TurnMetricsDigest formats the just-completed turn's metrics for the
// transcript. It mirrors the legacy TUI's per-turn digest and uses the same
// metrics package so both frontends agree on TTFT, duration, tokens and tools.
func (b *AgentBackend) TurnMetricsDigest(lang string) string {
	b.mu.Lock()
	ses := b.ses
	turnIndex := b.usageTurnIndex
	live := append([]metrics.MetricEvent(nil), b.liveMetrics...)
	b.mu.Unlock()

	var events []metrics.MetricEvent
	if ses != nil {
		events = append(events, ses.MetricsSnapshot()...)
	}
	events = append(events, live...)
	if turnIndex <= 0 {
		for _, ev := range events {
			if ev.TurnIndex > turnIndex {
				turnIndex = ev.TurnIndex
			}
		}
	}
	turn, ok := metrics.TurnSummaryForIndex(events, turnIndex)
	if !ok {
		return ""
	}
	// zh-TW shares the zh-CN digest formatter until a Traditional variant exists.
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "zh", "zh-cn", "zh-tw":
		lang = "zh-CN"
	default:
		lang = "en"
	}
	return metrics.FormatTurnDigest(lang, turn)
}

// RunChangeSummary lists the files edited during the last run with net
// additions/deletions from the checkpoint manager, matching the legacy TUI's
// post-run system line.
func (b *AgentBackend) RunChangeSummary() string {
	defer b.beginTurn()()
	if b.ag == nil {
		return ""
	}
	stats := b.ag.LastRunStats()
	if stats == nil || len(stats.FilesEdited) == 0 {
		return ""
	}

	cpMgr := b.ag.CheckpointManager()
	runFiles := make(map[string]bool, len(stats.FilesEdited))
	for _, f := range stats.FilesEdited {
		runFiles[f] = true
	}

	var changes map[string]*runFileChange
	if cpMgr != nil {
		changes = accumulateRunChanges(cpMgr.List(), stats.RunID(), runFiles)
	}
	if changes == nil {
		changes = make(map[string]*runFileChange)
	}
	for _, f := range stats.FilesEdited {
		if _, ok := changes[f]; !ok {
			changes[f] = &runFileChange{}
		}
	}
	if len(changes) == 0 {
		return ""
	}

	workingDir := b.ag.WorkingDir()
	totalAdded, totalDeleted := 0, 0
	newFiles := make([]string, 0, len(changes))
	modFiles := make([]string, 0, len(changes))
	for f, fc := range changes {
		if fc.isNew {
			newFiles = append(newFiles, f)
		} else {
			modFiles = append(modFiles, f)
		}
	}
	sort.Strings(newFiles)
	sort.Strings(modFiles)
	ordered := append(newFiles, modFiles...)

	var lines []string
	for _, f := range ordered {
		fc := changes[f]
		display := shortenRunPath(f, workingDir)
		switch {
		case fc.isNew:
			lines = append(lines, fmt.Sprintf("  A  %s  (new file)", display))
		case fc.added > 0 || fc.deleted > 0:
			lines = append(lines, fmt.Sprintf("  M  %s  (+%d -%d)", display, fc.added, fc.deleted))
		default:
			lines = append(lines, fmt.Sprintf("  M  %s", display))
		}
		totalAdded += fc.added
		totalDeleted += fc.deleted
	}
	header := fmt.Sprintf("Files changed in this run (%d %s, +%d -%d):",
		len(changes), pluralRunFile(len(changes)), totalAdded, totalDeleted)
	return header + "\n" + strings.Join(lines, "\n")
}

type runFileChange struct {
	added   int
	deleted int
	isNew   bool
	edits   int
}

func accumulateRunChanges(cps []checkpoint.Checkpoint, runID string, runFiles map[string]bool) map[string]*runFileChange {
	existedWithContent := make(map[string]bool)
	for _, cp := range cps {
		if runID != "" && cp.RunID == runID {
			continue
		}
		if cp.OldContent != "" {
			existedWithContent[cp.FilePath] = true
		}
	}

	changes := make(map[string]*runFileChange)
	firstOld := make(map[string]string)
	lastNew := make(map[string]string)
	for _, cp := range cps {
		if !runFiles[cp.FilePath] {
			continue
		}
		if runID != "" && cp.RunID != runID {
			continue
		}
		if _, ok := firstOld[cp.FilePath]; !ok {
			firstOld[cp.FilePath] = cp.OldContent
		}
		lastNew[cp.FilePath] = cp.NewContent
		fc := changes[cp.FilePath]
		if fc == nil {
			fc = &runFileChange{}
			changes[cp.FilePath] = fc
		}
		fc.edits++
	}
	for f, fc := range changes {
		old, nw := firstOld[f], lastNew[f]
		fc.added, fc.deleted = diff.CountChanges(old, nw)
		fc.isNew = old == "" && !existedWithContent[f]
	}
	return changes
}

func shortenRunPath(absPath, workingDir string) string {
	if workingDir != "" {
		if rel, err := filepath.Rel(workingDir, absPath); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return rel
		}
	}
	if home := util.HomeDir(); home != "" {
		if absPath == home || strings.HasPrefix(absPath, home+string(os.PathSeparator)) {
			return "~" + absPath[len(home):]
		}
	}
	return absPath
}

func pluralRunFile(n int) string {
	if n == 1 {
		return "file"
	}
	return "files"
}
