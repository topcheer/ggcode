package agentruntime

import (
	"os"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/cron"
)

// TestIssue5530StripDocSyncReminderRoundTrip pins the wrap/strip pair the
// cron outcome correlation depends on: whatever WithDocSyncReminder appends,
// StripDocSyncReminder must remove exactly, and undecorated prompts must
// pass through untouched.
func TestIssue5530StripDocSyncReminderRoundTrip(t *testing.T) {
	for _, p := range []string{
		"check deps",
		"sentinel: weekly sweep",
		"多行\n任务",
		"",
	} {
		wrapped := WithDocSyncReminder(p)
		if got := StripDocSyncReminder(wrapped); got != p {
			t.Fatalf("roundtrip failed for %q: wrapped=%q stripped=%q", p, wrapped, got)
		}
	}

	// Doc-keyword prompts are not decorated and must survive stripping.
	p := "update the readme index"
	if WithDocSyncReminder(p) != p {
		t.Fatal("doc-keyword prompt must not be wrapped")
	}
	if got := StripDocSyncReminder(p); got != p {
		t.Fatalf("undecorated prompt must pass through, got %q", got)
	}
}

// TestIssue5530ReflectionReportsWrappedCronPrompt drives the exact TUI
// composition from the reflection callback: the run stats carry the cron
// prompt WITH the doc-sync reminder appended (handleCronPromptMsg submits
// WithDocSyncReminder(prompt)), and the adapter must strip the decoration
// and record the round against the originating job.
func TestIssue5530ReflectionReportsWrappedCronPrompt(t *testing.T) {
	s := cron.NewScheduler(func(string, bool) {}, "")
	const jobPrompt = "sentinel: patrol the backlog"
	job, err := s.Create("0 * * * *", jobPrompt, true, false)
	if err != nil {
		t.Fatal(err)
	}
	// Idle no-op round: no files edited -> no-diff streak increment.
	live := func() *cron.Scheduler { return s }
	stats := agent.RunStats{UserPromptFull: WithDocSyncReminder(jobPrompt)}
	if got := ReportCronRunOutcome(live, stats, StripDocSyncReminder); got != job.ID {
		t.Fatalf("wrapped cron run must resolve to its job, got %q", got)
	}
	if j, _ := s.Get(job.ID); j.NoDiffStreak != 1 {
		t.Fatalf("no-diff round must be recorded, got %+v", j)
	}

	// Producing round: files edited -> streak reset.
	stats2 := agent.RunStats{
		UserPromptFull: WithDocSyncReminder(jobPrompt),
		FilesEdited:    []string{"internal/x.go"},
	}
	if got := ReportCronRunOutcome(live, stats2, StripDocSyncReminder); got != job.ID {
		t.Fatalf("producing cron run must resolve to its job, got %q", got)
	}
	if j, _ := s.Get(job.ID); j.NoDiffStreak != 0 {
		t.Fatalf("producing round must reset the streak, got %+v", j)
	}
}

// TestIssue5530ReflectionReportsBeforeGateAnchor pins the placement of the
// cron outcome report inside SetupReflection's callback: it must run BEFORE
// the ShouldReflect gate, because an idle no-op round (no tool calls, no
// edits) - the exact shape the no-diff guard exists to detect - is rejected
// by that gate.
func TestIssue5530ReflectionReportsBeforeGateAnchor(t *testing.T) {
	src, err := os.ReadFile("reflection.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	reportIdx := strings.Index(text, "ReportCronRunOutcome(")
	gateIdx := strings.Index(text, "ShouldReflect(")
	if reportIdx < 0 {
		t.Fatal("the reflection pipeline must report cron run outcomes (#5530)")
	}
	if gateIdx < 0 || reportIdx > gateIdx {
		t.Fatal("cron outcome report must run before the ShouldReflect gate")
	}
}
