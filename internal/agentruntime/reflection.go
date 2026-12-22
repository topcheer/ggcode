package agentruntime

import (
	"fmt"
	"slices"
	"strings"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/cron"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/memory"
)

// SetupReflection installs the shared run-reflection pipeline on the agent:
// cron outcome reporting (#5530), experience capture, skill suggestions and
// missed-skill notices, snippet distillation, preference capture and the
// auto-memory insight merge. tui2 and the legacy TUI wire the same function
// so behaviour stays at parity (tui2-retirement Phase 0 B1). The diagnostics
// use the "reflection" debug tag (routed to the TUI logger).
func SetupReflection(a *agent.Agent, cronSchedulerFn func() *cron.Scheduler) {
	if a == nil {
		return
	}
	a.SetReflectionFunc(func(stats agent.RunStats) {
		// Cron no-diff terminal-state wiring (#5530): report every completed
		// run's produced-diff signal before the ShouldReflect gate - an idle
		// no-op round (no tool calls, no edits) is exactly the shape that gate
		// skips and the guard exists to detect. Cron prompts are submitted
		// with the doc-sync reminder appended, so the decoration is stripped
		// before the exact-prompt match.
		ReportCronRunOutcome(cronSchedulerFn, stats, StripDocSyncReminder)

		if !agent.ShouldReflect(stats) {
			return
		}

		repeatedTask := recordExperienceCase(a, stats)

		suggestSkillFromRun(a.WorkingDir(), stats, repeatedTask)

		detectMissedSkills(a.WorkingDir(), stats)

		distillSnippetsFromRun(a, stats)

		captureUserPreferences(a, stats)

		insights := agent.GenerateInsights(stats)
		if insights == "" {
			return
		}

		workingDir := a.WorkingDir()
		if workingDir == "" {
			return
		}

		autoMem := memory.NewProjectAutoMemory(workingDir)
		if autoMem == nil {
			return
		}

		// #5136: pre-#5118 insight entries still embed raw prompts and are
		// re-injected into future prompts - cure them once, idempotently.
		agent.ScrubPromptLeakedMemoryEntries(workingDir)

		if corpus := stats.AssistantCorpus(); corpus != "" {
			autoMem.ScanConsumption(corpus)
			if globalMem := memory.NewAutoMemory(); globalMem != nil {
				globalMem.ScanConsumption(corpus)
			}
		}

		key := "run-insights"

		existing, err := autoMem.LoadKey(key)
		if err != nil {

			debug.Log("reflection", "reflection: failed to load existing insights, skipping save: %v", err)
			return
		}
		if existing != "" {
			insights = agent.MergeInsights(existing, insights)
		}

		if err := autoMem.SaveMemory(key, insights); err != nil {
			debug.Log("reflection", "reflection: failed to save insights: %v", err)
		} else {

			autoMem.RecordOutcome(key, runOutcome(stats))
			debug.Log("reflection", "reflection: saved insights (%d chars, %d tools, %d files, %d commands, outcome=%s)",
				len(insights), len(stats.ToolCalls), len(stats.FilesEdited), len(stats.CommandsRun), runOutcome(stats))
		}
	})
}

func runOutcome(stats agent.RunStats) string {
	switch {
	case stats.Success && stats.ErrorCount == 0:
		return "success"
	case !stats.Success:
		return "failed"
	default:
		return "partial"
	}
}

func recordExperienceCase(a *agent.Agent, stats agent.RunStats) (repeatedTask bool) {
	workingDir := a.WorkingDir()
	if workingDir == "" {
		return false
	}
	store := memory.NewProjectExperienceStore(workingDir)
	if store == nil {
		return false
	}

	outcome := runOutcome(stats)

	var b strings.Builder
	fmt.Fprintf(&b, "%d LLM turns, %d tool calls", stats.Iterations, len(stats.ToolCalls))
	if top := topToolCalls(stats.ToolCalls, 3); top != "" {
		fmt.Fprintf(&b, " (top: %s)", top)
	}
	b.WriteString(".")
	if len(stats.FilesEdited) > 0 {
		fmt.Fprintf(&b, " Edited: %s.", strings.Join(stats.FilesEdited, ", "))
	}
	if cmds := successfulCommandsLabel(stats); cmds != "" {
		fmt.Fprintf(&b, " Commands: %s.", cmds)
	}
	if stats.ErrorCount > 0 && len(stats.Errors) > 0 {
		fmt.Fprintf(&b, " First error: %s.", strings.Join(strings.Fields(stats.Errors[0]), " "))
	}

	_, updated, err := store.Record(stats.UserPrompt, b.String(), outcome, stats.FilesEdited)
	if err != nil {
		debug.Log("reflection", "experience: record failed: %v", err)
		return false
	}
	return updated
}

func captureUserPreferences(a *agent.Agent, stats agent.RunStats) {
	full := stats.UserPromptFull
	if full == "" {
		full = stats.UserPrompt
	}
	memory.CapturePreferences(a.WorkingDir(), full)
}

func topToolCalls(calls map[string]int, n int) string {
	type tc struct {
		name  string
		count int
	}
	var list []tc
	for name, count := range calls {
		if count > 0 {
			list = append(list, tc{name, count})
		}
	}
	if len(list) == 0 {
		return ""
	}
	slices.SortFunc(list, func(x, y tc) int {
		if x.count != y.count {
			return y.count - x.count
		}
		return strings.Compare(x.name, y.name)
	})
	if len(list) > n {
		list = list[:n]
	}
	parts := make([]string, len(list))
	for i, c := range list {
		parts[i] = fmt.Sprintf("%s(%d)", c.name, c.count)
	}
	return strings.Join(parts, ", ")
}

// DocSyncReminderSuffix is the documentation-sync reminder WithDocSyncReminder
// appends to cron prompts; the cron outcome correlation strips exactly this
// (#5530).
const DocSyncReminderSuffix = "\n\n[Reminder] If this task involves code changes, update related documentation (docs/guide/, README.md, docs/design/) to keep them in sync."

// WithDocSyncReminder appends the documentation-sync reminder to a cron prompt
// unless the prompt already mentions documentation keywords.
func WithDocSyncReminder(prompt string) string {
	lower := strings.ToLower(prompt)
	for _, kw := range []string{"doc", "文档", "readme", "changelog", "release note"} {
		if strings.Contains(lower, kw) {
			return prompt
		}
	}
	return prompt + DocSyncReminderSuffix
}

// StripDocSyncReminder inverts WithDocSyncReminder: it removes the exact
// reminder suffix when present so the raw prompt (e.g. a cron job's prompt)
// can be correlated back to its originating job by exact match (#5530).
// Prompts without the suffix are returned unchanged.
func StripDocSyncReminder(prompt string) string {
	if strings.HasSuffix(prompt, DocSyncReminderSuffix) {
		return strings.TrimSuffix(prompt, DocSyncReminderSuffix)
	}
	return prompt
}
