// summary regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package subagent

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/topcheer/ggcode/internal/util"
)

// ---- from zz_5589_liveness_test.go ----

// TestLivenessSnapshotRunningFields pins issue #5589: snapshot() must surface
// LastActivity and ToolExecuting so callers can distinguish a stuck agent from
// one that is actively progressing through tool execution.
func TestLivenessSnapshotRunningFields(t *testing.T) {
	sa := &SubAgent{
		ID:     "sa-liveness",
		Name:   "liveness",
		Status: StatusRunning,
		done:   make(chan struct{}),
	}

	snap := sa.snapshot()
	if !snap.LastActivity.IsZero() {
		t.Fatalf("fresh agent snapshot LastActivity = %v, want zero", snap.LastActivity)
	}
	if snap.ToolExecuting {
		t.Fatal("fresh agent snapshot ToolExecuting = true, want false")
	}

	started := time.Now()
	sa.setToolExecuting(true)
	snap = sa.snapshot()
	if !snap.ToolExecuting {
		t.Fatal("executing snapshot ToolExecuting = false, want true")
	}
	if snap.LastActivity.IsZero() {
		t.Fatal("executing snapshot LastActivity is zero, want set at tool start")
	}
	if snap.LastActivity.Before(started.Add(-time.Second)) || snap.LastActivity.After(time.Now().Add(time.Second)) {
		t.Fatalf("executing snapshot LastActivity = %v, want ~%v", snap.LastActivity, started)
	}

	sa.setToolExecuting(false)
	snap = sa.snapshot()
	if snap.ToolExecuting {
		t.Fatal("post-execution snapshot ToolExecuting = true, want false")
	}
	if snap.LastActivity.IsZero() {
		t.Fatal("post-execution snapshot LastActivity is zero, want preserved")
	}
}

// TestLivenessFormatProgressSummarySuffixes pins issue #5589: the wait/progress
// summary must mark an actively executing tool as (running) and otherwise show
// the idle age since last activity, with no suffix when LastActivity is zero.
func TestLivenessFormatProgressSummarySuffixes(t *testing.T) {
	running := Snapshot{
		Status:        StatusRunning,
		CurrentTool:   "edit_file",
		ToolExecuting: true,
		LastActivity:  time.Now(),
	}
	if got := formatProgressSummary(running); !strings.Contains(got, "(running)") {
		t.Fatalf("executing summary must contain (running), got %q", got)
	}

	idle := Snapshot{
		Status:       StatusRunning,
		LastActivity: time.Now().Add(-5 * time.Minute),
	}
	if got := formatProgressSummary(idle); !strings.Contains(got, "(idle 5m") {
		t.Fatalf("idle summary must contain (idle ...), got %q", got)
	}

	fresh := Snapshot{Status: StatusPending}
	got := formatProgressSummary(fresh)
	if strings.Contains(got, "(running)") || strings.Contains(got, "(idle") {
		t.Fatalf("zero LastActivity summary must not carry liveness suffixes, got %q", got)
	}
}

// ---- from zz_progress_summary_runesafe_test.go ----

func TestFormatProgressSummaryRuneSafeTruncation(t *testing.T) {

	long := strings.Repeat("进度", 50)
	snap := Snapshot{Status: StatusRunning, ProgressSummary: long}
	got := formatProgressSummary(snap)
	if !utf8.ValidString(got) {
		t.Fatalf("summary must be valid UTF-8 after truncation, got invalid string: %q", got)
	}
	if !strings.HasSuffix(strings.TrimSpace(got), "...") {
		t.Fatalf("truncated summary must end with ..., got %q", got)
	}

	lines := strings.SplitN(got, "\n", 2)
	if len(lines) != 2 {
		t.Fatalf("summary line missing: %q", got)
	}
	if n := utf8.RuneCountInString(strings.TrimSpace(lines[1])); n > 80 {
		t.Fatalf("summary must be at most 80 runes, got %d", n)
	}
	if !strings.HasSuffix(strings.TrimSpace(lines[1]), "...") {
		t.Fatalf("truncated summary must end with ..., got %q", lines[1])
	}
	if !utf8.ValidString(lines[1]) {
		t.Fatalf("summary segment must be valid UTF-8: %q", lines[1])
	}

	short := strings.Repeat("进度", 10)
	snap2 := Snapshot{Status: StatusRunning, ProgressSummary: short}
	if !strings.Contains(formatProgressSummary(snap2), short) {
		t.Fatal("a summary that fits must not be truncated")
	}

	if got := util.Truncate(strings.Repeat("a", 81), 80); got != strings.Repeat("a", 77)+"..." {
		t.Fatalf("ASCII parity broken: %q", got)
	}
}
