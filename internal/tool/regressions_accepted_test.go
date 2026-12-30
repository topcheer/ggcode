// accepted regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"context"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/task"
)

// ---- from zz_issue2590_test.go ----

func TestIssue2590_RevspecSyntaxAccepted(t *testing.T) {
	legal := []string{
		"HEAD", "HEAD~1", "HEAD~20", "HEAD^", "HEAD^^", "HEAD^2",
		"main~3", "HEAD@{2}", "refs/tags/v1.0.0~2", "abc123", "release$v2",
	}
	for _, rev := range legal {
		if err := validateRevspec(rev); err != nil {
			t.Errorf("validateRevspec(%q) = %v, want nil (legal revspec)", rev, err)
		}
	}
}

func TestIssue2590_InjectionVectorStillRefused(t *testing.T) {
	refused := []string{"-L10,20", "--reverse", "HEAD..main", "HEAD...main"}
	for _, rev := range refused {
		if err := validateRevspec(rev); err == nil {
			t.Errorf("validateRevspec(%q) = nil, want error (option injection / range)", rev)
		}
	}

	if err := validateRevspec("HEAD~1\x01"); err == nil {
		t.Error("embedded control character in revspec not refused")
	}
}

func TestIssue2590_BlameErrorWordingHasNoStartPointLeak(t *testing.T) {
	err := validateRevspec("-L10,20")
	if err == nil || !strings.Contains(err.Error(), "revision") {
		t.Fatalf("revspec error should speak revision language, got: %v", err)
	}
	if strings.Contains(err.Error(), "start_point") {
		t.Fatalf("revspec error leaks start_point wording: %v", err)
	}
}

// ---- from zz_r14_teamreview_test.go ----

func TestR14DigestRendersPendingReviewTasks(t *testing.T) {
	items := []teamReviewItem{
		{TaskID: "task-1", Owner: "tm-1", Subject: "fix login bug", HasResult: true, Summary: "fixed\nwith tests", Confident: true},
		{TaskID: "task-2", Owner: "tm-2", Subject: "write e2e", HasResult: true, Summary: "draft only", Confident: false},
		{TaskID: "task-3", Owner: "tm-3", HasResult: false},
	}
	out := renderTeamReviewDigest(items)
	for _, want := range []string{
		"3 task(s) pending review",
		"task-1 [VERIFIED] owner: tm-1",
		"task-2 [unverified] owner: tm-2",
		"task-3 [unverified] owner: tm-3",
		"task: fix login bug",
		"(no result archived)",
		"team_review_decide",
		"task_id",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("digest missing %q:\n%s", want, out)
		}
	}
	if renderTeamReviewDigest(nil) != "No tasks pending review.\n" {
		t.Error("empty digest must say no tasks pending review")
	}
}

func TestR14SummarizeAndConfidence(t *testing.T) {
	long := strings.Repeat("line\n", 10)
	s := summarizeResult(long, 3, 600)
	if got := strings.Count(s, "line"); got != 3 {
		t.Errorf("want 3 lines, got %d", got)
	}
	if !resultClaimsVerification("did stuff\nall tests passed (3/3)") {
		t.Error("tail 'passed' must set confidence")
	}
	if resultClaimsVerification("tests passed early\n" + strings.Repeat("then everything broke and nothing was rechecked ", 20)) {
		t.Error("only the tail should count for confidence")
	}
}

func TestR14LatestTaskLookupAndAcceptedStatus(t *testing.T) {
	tm := task.NewManager()
	mine := tm.Create("fix bug", "desc", "fixing", map[string]string{"owner": "tm-1"})
	inProgress := task.TaskStatus("in_progress")
	if _, err := tm.Update(mine.ID, task.UpdateOptions{Status: &inProgress, Owner: strPtr("tm-1")}); err != nil {
		t.Fatal(err)
	}
	other := tm.Create("other task", "", "", nil)
	if _, err := tm.Update(other.ID, task.UpdateOptions{Owner: strPtr("tm-9")}); err != nil {
		t.Fatal(err)
	}
	got, ok := latestTeammateTask(tm, "tm-1")
	if !ok || got.ID != mine.ID {
		t.Fatalf("latestTeammateTask = %+v ok=%v", got, ok)
	}

	review := task.TaskStatus("pending_review")
	if _, err := tm.Update(got.ID, task.UpdateOptions{Status: &review}); err != nil {
		t.Fatal(err)
	}
	approved := task.TaskStatus("approved")
	if _, err := tm.Update(got.ID, task.UpdateOptions{Status: &approved}); err != nil {
		t.Fatal(err)
	}
	final, _ := tm.Get(got.ID)
	if final.Status != "approved" {
		t.Errorf("task not approved: %s", final.Status)
	}
	if !task.IsAcceptedStatus(final.Status) {
		t.Error("approved must count as accepted")
	}
	if _, ok := latestTeammateTask(tm, "tm-nope"); ok {
		t.Error("unknown teammate must not match any task")
	}
	if _, ok := latestTeammateTask(nil, "tm-1"); ok {
		t.Error("nil manager must not match")
	}
}

func TestR14DecideValidation(t *testing.T) {

	res, err := TeamReviewDecideTool{}.Execute(context.Background(), []byte(`{"team_id":"t","teammate_id":"tm-1","verdict":"approve"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content, "not available") {
		t.Errorf("nil manager must error: %+v", res)
	}
}

func strPtr(s string) *string { return &s }
