// task regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agentruntime

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/swarm"
)

// ---- from zz_issue1158_test.go ----

func TestWorkingTaskStartMessageNeverReplaysStaleHistoryTail(t *testing.T) {
	snap := swarm.TeammateSnapshot{
		ID:          "tm-7",
		Name:        "worker",
		CurrentTask: "task one",

		Events: []swarm.TeammateEvent{
			{Type: swarm.TeammateEventText, Text: "stale tail from previous task"},
		},
	}

	msgID, text, ok := workingTaskStartMessage(snap)
	if !ok {
		t.Fatal("expected announcement for non-empty current task")
	}
	if strings.Contains(text, "stale tail from previous task") {
		t.Fatalf("announcement must not contain stale history text, got %q", text)
	}
	if !strings.Contains(text, "[task started] task one") {
		t.Fatalf("announcement should state the new task, got %q", text)
	}
	if !strings.HasPrefix(msgID, "tm-tm-7-task-") {
		t.Fatalf("msgID should be per-task, got %q", msgID)
	}
}

func TestWorkingTaskStartMessageDistinctPerConsecutiveTasks(t *testing.T) {
	prevEvents := []swarm.TeammateEvent{
		{Type: swarm.TeammateEventText, Text: "task one output"},
	}
	taskOne := swarm.TeammateSnapshot{
		ID:          "tm-3",
		CurrentTask: "first task",
		Events:      prevEvents,
	}
	id1, _, _ := workingTaskStartMessage(taskOne)

	taskTwo := swarm.TeammateSnapshot{
		ID:          "tm-3",
		CurrentTask: "second task",
		Events:      append(prevEvents, swarm.TeammateEvent{Type: swarm.TeammateEventText, Text: "second done"}),
	}
	id2, text2, ok := workingTaskStartMessage(taskTwo)
	if !ok {
		t.Fatal("expected announcement for second task")
	}
	if id1 == id2 {
		t.Fatalf("consecutive tasks must get distinct message IDs, both %q", id1)
	}
	if strings.Contains(text2, "task one output") {
		t.Fatalf("second task announcement leaks first task history: %q", text2)
	}

	id1b, _, _ := workingTaskStartMessage(taskOne)
	if id1 != id1b {
		t.Fatalf("same task state must yield stable msgID: %q vs %q", id1, id1b)
	}
}

func TestWorkingTaskStartMessageSkipsEmptyTask(t *testing.T) {
	if _, _, ok := workingTaskStartMessage(swarm.TeammateSnapshot{ID: "tm-1"}); ok {
		t.Fatal("empty current task must not produce an announcement")
	}
	if _, _, ok := workingTaskStartMessage(swarm.TeammateSnapshot{ID: "tm-1", CurrentTask: "   "}); ok {
		t.Fatal("whitespace-only current task must not produce an announcement")
	}
}

// ---- from zz_issue4178_test.go ----

func TestSuggestionTaskKeyStripsDatePrefix(t *testing.T) {
	day1 := `- [2026-10-14] release the app (tools: run_command×5, edit_file×2) — recurring workflow; consider create_skill to persist it as an invocable skill`
	day3 := `- [2026-10-16] release the app (tools: git_commit×3) — recurring workflow; consider create_skill to persist it as an invocable skill`

	k1, k3 := SuggestionTaskKey(day1), SuggestionTaskKey(day3)
	if k1 != k3 {
		t.Fatalf("same workflow on different days must dedupe: %q vs %q", k1, k3)
	}
	if want := "release the app"; k1 != want {
		t.Fatalf("key must be the bare task text, got %q (want %q)", k1, want)
	}
	if strings.HasPrefix(k1, "[") || strings.Contains(k1, "2026") {
		t.Fatalf("key must not carry the date prefix: %q", k1)
	}

	plain := `release the app (tools: run_command×5)`
	if got := SuggestionTaskKey(plain); got != "release the app" {
		t.Fatalf("plain line key: got %q", got)
	}

	if got := SuggestionTaskKey("  release the app  "); got != "release the app" {
		t.Fatalf("bare line key: got %q", got)
	}

	if got := SuggestionTaskKey("- [unterminated task text"); got != "- [unterminated task text" {
		t.Fatalf("malformed prefix should keep the raw line, got %q", got)
	}
}

func TestMergeSkillSuggestionsCrossDayReplace(t *testing.T) {
	existing := "- [2026-10-14] release the app (tools: run_command×5) — recurring workflow; consider create_skill to persist it as an invocable skill"
	fresh := "- [2026-10-16] release the app (tools: git_commit×3) — recurring workflow; consider create_skill to persist it as an invocable skill"

	merged := mergeSkillSuggestions(existing, fresh)
	if got := strings.Count(merged, "release the app"); got != 1 {
		t.Fatalf("cross-day re-suggestion must replace in place, found %d lines:\n%s", got, merged)
	}
	if !strings.Contains(merged, "[2026-10-16]") {
		t.Fatalf("merged list must keep the freshest line:\n%s", merged)
	}
}

// ---- from zz_sa117_crash_resume_test.go ----

func TestCrashResumeTaskExtraction(t *testing.T) {
	cases := []struct {
		name string
		info *agent.CrashRecoveryInfo
		want string
	}{
		{"nil info", nil, ""},
		{"empty prompt", &agent.CrashRecoveryInfo{SessionID: "s1"}, ""},
		{"real task", &agent.CrashRecoveryInfo{SessionID: "s1", UserPrompt: "refactor the parser"}, "refactor the parser"},
		{"corrupt placeholder", &agent.CrashRecoveryInfo{SessionID: "s1", UserPrompt: "<journal corrupted: run-abc.json>"}, ""},
		{"placeholder prefix lookalike", &agent.CrashRecoveryInfo{SessionID: "s1", UserPrompt: "<journal corrupted"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := crashResumeTask(tc.info); got != tc.want {
				t.Fatalf("crashResumeTask(%v) = %q, want %q", tc.info, got, tc.want)
			}
		})
	}
}
