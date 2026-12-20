package tool

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/task"
)

// The review gate the master protocol relies on: a teammate's delivery lands
// in pending_review (owned by the teammate), approve accepts exactly that
// task, and changes sends it back to pending with the same owner for rework.
func TestTeamReviewGate_PerTaskApproveAndRework(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("gate", "leader")
	tmSnap, err := mgr.SpawnTeammate(team.ID, "worker", "32", nil)
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	board, err := mgr.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatalf("task manager: %v", err)
	}

	// Simulate the runner's delivery: claim -> in_progress, finish ->
	// pending_review with the archived result.
	deliver := func(subject, result string) string {
		created := board.Create(subject, "do it", "", nil)
		inProgress := task.StatusInProgress
		owner := tmSnap.ID
		if _, err := board.Update(created.ID, task.UpdateOptions{Status: &inProgress, Owner: &owner}); err != nil {
			t.Fatalf("claim %s: %v", created.ID, err)
		}
		review := task.StatusPendingReview
		if _, err := board.Update(created.ID, task.UpdateOptions{Status: &review, Metadata: map[string]string{"result": result}}); err != nil {
			t.Fatalf("deliver %s: %v", created.ID, err)
		}
		return created.ID
	}
	first := deliver("implement gate", "VERIFIED: go test ./... passed")
	second := deliver("write docs", "draft only, not verified")

	decide := TeamReviewDecideTool{Manager: mgr}

	// approve without task_id falls back to the teammate's latest task -
	// here that is deliberately ambiguous, so per-task review is the contract.
	res, err := decide.Execute(context.Background(), mustJSON(t, map[string]interface{}{
		"team_id": team.ID, "task_id": first, "verdict": "approve",
	}))
	if err != nil || res.IsError {
		t.Fatalf("approve: %v %s", err, res.Content)
	}
	approved, _ := board.Get(first)
	if approved.Status != task.StatusApproved {
		t.Fatalf("approved task status = %q, want approved", approved.Status)
	}
	if approved.Metadata["reviewed_by"] != "leader" || approved.Metadata["reviewed_at"] == "" {
		t.Fatalf("approve must record reviewer/time: %v", approved.Metadata)
	}
	// Approving one task must not accept a sibling delivery.
	other, _ := board.Get(second)
	if other.Status != task.StatusPendingReview {
		t.Fatalf("sibling task status = %q, want pending_review (per-task review)", other.Status)
	}
	if res, _ := decide.Execute(context.Background(), mustJSON(t, map[string]interface{}{
		"team_id": team.ID, "task_id": first, "verdict": "approve",
	})); !res.IsError {
		t.Fatalf("second approve of an approved task must be rejected, got %s", res.Content)
	}

	// changes without a note is refused
	if res, _ := decide.Execute(context.Background(), mustJSON(t, map[string]interface{}{
		"team_id": team.ID, "task_id": second, "verdict": "changes",
	})); !res.IsError {
		t.Fatalf("changes without note must be refused, got %s", res.Content)
	}

	res, err = decide.Execute(context.Background(), mustJSON(t, map[string]interface{}{
		"team_id": team.ID, "task_id": second, "verdict": "changes", "note": "add tests",
	}))
	if err != nil || res.IsError {
		t.Fatalf("changes: %v %s", err, res.Content)
	}
	if !strings.Contains(res.Content, "Changes") {
		t.Fatalf("want bounce confirmation, got %s", res.Content)
	}
	reworked, _ := board.Get(second)
	if reworked.Status != task.StatusPending {
		t.Fatalf("rework task status = %q, want pending", reworked.Status)
	}
	if reworked.Owner != tmSnap.ID {
		t.Fatalf("rework task owner = %q, want original owner %q", reworked.Owner, tmSnap.ID)
	}
	if reworked.Metadata["review_state"] != "changes_requested" || reworked.Metadata["review_rejections"] != "1" {
		t.Fatalf("rework review metadata missing: %v", reworked.Metadata)
	}
	if reworked.Metadata["review_note"] != "add tests" {
		t.Fatalf("review note not recorded: %v", reworked.Metadata)
	}

	// The teammate re-delivers the same task; that keeps the rejection count.
	inProgress := task.StatusInProgress
	owner := tmSnap.ID
	if _, err := board.Update(second, task.UpdateOptions{Status: &inProgress, Owner: &owner}); err != nil {
		t.Fatalf("re-claim: %v", err)
	}
	review := task.StatusPendingReview
	if _, err := board.Update(second, task.UpdateOptions{Status: &review}); err != nil {
		t.Fatalf("re-deliver: %v", err)
	}
	res, err = decide.Execute(context.Background(), mustJSON(t, map[string]interface{}{
		"team_id": team.ID, "task_id": second, "verdict": "approve",
	}))
	if err != nil || res.IsError || !strings.Contains(res.Content, "APPROVED") {
		t.Fatalf("approve after rework: %v %s", err, res.Content)
	}
	assertBoardStatus(t, board, second, task.StatusApproved)
	if got, _ := board.Get(second); got.Metadata["review_rejections"] != "1" {
		t.Fatalf("approve must not reset the rejection audit: %v", got.Metadata)
	}
}

func TestTeamReviewDigest_ListsPendingReviewTasks(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("digest", "leader")
	tmSnap, err := mgr.SpawnTeammate(team.ID, "worker", "32", nil)
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	board, err := mgr.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatalf("task manager: %v", err)
	}

	// Two deliveries from the SAME teammate must both appear: the digest is a
	// per-task queue, not latest-per-teammate.
	verified := board.Create("fix login bug", "", "", nil)
	unverified := board.Create("write e2e", "", "", nil)
	review := task.StatusPendingReview
	owner := tmSnap.ID
	if _, err := board.Update(verified.ID, task.UpdateOptions{Status: &review, Owner: &owner, Metadata: map[string]string{"result": "VERIFIED: all tests passed"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := board.Update(unverified.ID, task.UpdateOptions{Status: &review, Owner: &owner, Metadata: map[string]string{"result": "draft only"}}); err != nil {
		t.Fatal(err)
	}
	// An already approved task must not show up.
	done := board.Create("already done", "", "", nil)
	approved := task.StatusApproved
	if _, err := board.Update(done.ID, task.UpdateOptions{Status: &approved}); err != nil {
		t.Fatal(err)
	}

	res, err := TeamReviewDigestTool{Manager: mgr}.Execute(context.Background(), mustJSON(t, map[string]interface{}{"team_id": team.ID}))
	if err != nil || res.IsError {
		t.Fatalf("digest: %v %s", err, res.Content)
	}
	for _, want := range []string{
		verified.ID, "owner: " + tmSnap.ID, "fix login bug", "[VERIFIED]",
		unverified.ID, "write e2e", "[unverified]",
		"team_review_decide", "task_id",
	} {
		if !strings.Contains(res.Content, want) {
			t.Fatalf("digest must contain %q, got:\n%s", want, res.Content)
		}
	}
	if strings.Contains(res.Content, done.ID) {
		t.Fatalf("approved task must not be listed for review:\n%s", res.Content)
	}

	// A team with no deliveries says so explicitly.
	empty, err := TeamReviewDigestTool{Manager: mgr}.Execute(context.Background(), mustJSON(t, map[string]interface{}{
		"team_id": mgr.CreateTeam("no-review", "leader").ID,
	}))
	if err != nil || empty.IsError {
		t.Fatalf("empty digest: %v %s", err, empty.Content)
	}
	if !strings.Contains(empty.Content, "No tasks pending review") {
		t.Fatalf("empty digest must say no tasks pending review, got %q", empty.Content)
	}
}

// A pending_review task must be reviewable after its owner shut down and was
// removed from the team: task_id is the authority, not a live teammate.
func TestTeamReviewDecide_TaskIDWorksAfterOwnerShutdown(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("shutdown-review", "leader")
	tmSnap, err := mgr.SpawnTeammate(team.ID, "worker", "32", nil)
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	board, err := mgr.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatalf("task manager: %v", err)
	}
	tk := board.Create("orphaned delivery", "", "", nil)
	review := task.StatusPendingReview
	owner := tmSnap.ID
	if _, err := board.Update(tk.ID, task.UpdateOptions{Status: &review, Owner: &owner}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.ShutdownTeammate(team.ID, tmSnap.ID); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if _, live := mgr.GetTeam(team.ID); !live {
		t.Fatal("team must still exist")
	}

	var events []swarm.Event
	mgr.SetOnUpdate(func(ev swarm.Event) {
		if ev.Type == "team_board_updated" {
			events = append(events, ev)
		}
	})
	decide := TeamReviewDecideTool{Manager: mgr}
	res, err := decide.Execute(context.Background(), mustJSON(t, map[string]interface{}{
		"team_id": team.ID, "task_id": tk.ID, "verdict": "approve",
	}))
	if err != nil || res.IsError {
		t.Fatalf("approve after shutdown: %v %s", err, res.Content)
	}
	assertBoardStatus(t, board, tk.ID, task.StatusApproved)
	if len(events) == 0 {
		t.Fatal("approve must emit a board updated event")
	}
}

// changes/reject must deliver the note to the teammate inbox, retain the
// owner, and emit a board updated event.
func TestTeamReviewDecide_ChangesNotifiesOwnerAndEmitsBoardEvent(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("rework-events", "leader")
	tmSnap, err := mgr.SpawnTeammate(team.ID, "worker", "32", nil)
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	board, err := mgr.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatalf("task manager: %v", err)
	}
	tk := board.Create("needs rework", "", "", nil)
	review := task.StatusPendingReview
	owner := tmSnap.ID
	if _, err := board.Update(tk.ID, task.UpdateOptions{Status: &review, Owner: &owner}); err != nil {
		t.Fatal(err)
	}

	var events int
	mgr.SetOnUpdate(func(ev swarm.Event) {
		if ev.Type == "team_board_updated" {
			events++
		}
	})
	decide := TeamReviewDecideTool{Manager: mgr}
	res, err := decide.Execute(context.Background(), mustJSON(t, map[string]interface{}{
		"team_id": team.ID, "task_id": tk.ID, "verdict": "reject", "note": "wrong approach",
	}))
	if err != nil || res.IsError {
		t.Fatalf("reject: %v %s", err, res.Content)
	}
	if !strings.Contains(res.Content, "note delivered") {
		t.Fatalf("reject confirmation should report delivery, got %s", res.Content)
	}
	got, _ := board.Get(tk.ID)
	if got.Status != task.StatusPending || got.Owner != tmSnap.ID {
		t.Fatalf("rework state = status %q owner %q, want pending/%s", got.Status, got.Owner, tmSnap.ID)
	}
	if events == 0 {
		t.Fatal("reject must emit a board updated event")
	}
}

func assertBoardStatus(t *testing.T, board *task.Manager, taskID string, want task.TaskStatus) {
	t.Helper()
	got, ok := board.Get(taskID)
	if !ok {
		t.Fatalf("task %s vanished from the board", taskID)
	}
	if got.Status != want {
		t.Fatalf("task %s status = %q, want %q", taskID, got.Status, want)
	}
}

// The VERIFIED flag is what the master relies on when deciding whether a
// delivery needs re-checking. A substring test let "not VERIFIED" - and even
// "unverified", the digest's own word for an unchecked delivery - through.
func TestResultClaimsVerification_WholeWordsAndNegation(t *testing.T) {
	claims := []string{
		"VERIFIED: go test ./... passed",
		"All tests passed",
		"CI is green\n",
		"go test ./...\nok\tgithub.com/x/pkg\t0.1s",
		"I could not run the linter, but the build is green.",
	}
	for _, s := range claims {
		if !resultClaimsVerification(s) {
			t.Errorf("%q claims verification, got false", s)
		}
	}
	silent := []string{
		"not VERIFIED",
		"status: unVERIFIED",
		"unverified",
		"tests did not pass",
		"failed to verify; unable to pass",
		"ok, done with the change", // prose "ok" (no go-test tab) is not a result
		"passenger manifest updated",
		"verification pending",
		"",
	}
	for _, s := range silent {
		if resultClaimsVerification(s) {
			t.Errorf("%q must not count as a verification claim", s)
		}
	}
	// Only the tail of a long result is read.
	padded := "all tests passed\n" + strings.Repeat("line\n", 100) + "not VERIFIED"
	if resultClaimsVerification(padded) {
		t.Error("an earlier claim must not survive a negated tail")
	}

	digest := renderTeamReviewDigest([]teamReviewItem{
		{TaskID: "task-1", Owner: "tm-1", HasResult: true, Summary: "not VERIFIED", Confident: resultClaimsVerification("not VERIFIED")},
	})
	if !strings.Contains(digest, "[unverified]") || strings.Contains(digest, "[VERIFIED]") {
		t.Errorf("a negated claim must render as unverified, got:\n%s", digest)
	}
}

// US4: changes/reject keeps 3a rework below the cap, and the third rejection
// parks the task (pending + permanent_error, owner cleared, dependents still
// blocked) with one leader notification instead of an endless rework loop.
func TestTeamReviewDecide_ParksAtRejectionCap(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("reject-cap", "leader")
	tmSnap, err := mgr.SpawnTeammate(team.ID, "worker", "32", nil)
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	board, err := mgr.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatalf("task manager: %v", err)
	}

	deliver := func() string {
		tk := board.Create("needs work", "", "", nil)
		review := task.StatusPendingReview
		owner := tmSnap.ID
		if _, err := board.Update(tk.ID, task.UpdateOptions{Status: &review, Owner: &owner}); err != nil {
			t.Fatalf("deliver: %v", err)
		}
		return tk.ID
	}
	redeliver := func(id string) {
		inProgress := task.StatusInProgress
		owner := tmSnap.ID
		if _, err := board.Update(id, task.UpdateOptions{Status: &inProgress, Owner: &owner}); err != nil {
			t.Fatalf("re-claim: %v", err)
		}
		review := task.StatusPendingReview
		if _, err := board.Update(id, task.UpdateOptions{Status: &review}); err != nil {
			t.Fatalf("re-deliver: %v", err)
		}
	}

	// A downstream dependent must stay blocked through the park.
	dependent := board.Create("downstream", "", "", nil)
	id := deliver()
	if _, err := board.Update(dependent.ID, task.UpdateOptions{AddBlockedBy: []string{id}}); err != nil {
		t.Fatalf("add dependency: %v", err)
	}

	var notified []string
	mgr.SetDoneSummarySink(func(_, _, taskID, summary string) {
		notified = append(notified, taskID+": "+summary)
	})
	decide := TeamReviewDecideTool{Manager: mgr}

	for i := 1; i < maxReviewRejections; i++ {
		res, err := decide.Execute(context.Background(), mustJSON(t, map[string]interface{}{
			"team_id": team.ID, "task_id": id, "verdict": "changes", "note": "attempt fix",
		}))
		if err != nil || res.IsError {
			t.Fatalf("rejection %d: %v %s", i, err, res.Content)
		}
		got, _ := board.Get(id)
		if got.Status != task.StatusPending || got.Owner != tmSnap.ID {
			t.Fatalf("rejection %d rework state = %s/%q, want pending/%s", i, got.Status, got.Owner, tmSnap.ID)
		}
		if got.Metadata["review_rejections"] != strconv.Itoa(i) {
			t.Fatalf("rejection %d count = %q", i, got.Metadata["review_rejections"])
		}
		if _, parked := got.Metadata["permanent_error"]; parked {
			t.Fatalf("rejection %d must not park below the cap: %v", i, got.Metadata)
		}
		if len(notified) != 0 {
			t.Fatalf("rejection %d must not notify the leader yet", i)
		}
		redeliver(id)
	}

	res, err := decide.Execute(context.Background(), mustJSON(t, map[string]interface{}{
		"team_id": team.ID, "task_id": id, "verdict": "reject", "note": "third attempt still broken",
	}))
	if err != nil || res.IsError {
		t.Fatalf("cap rejection: %v %s", err, res.Content)
	}
	if !strings.Contains(res.Content, "parked") || !strings.Contains(res.Content, permanentErrorReviewExceeded) {
		t.Fatalf("cap confirmation must explain the park: %s", res.Content)
	}

	got, _ := board.Get(id)
	if got.Status != task.StatusPending {
		t.Fatalf("parked task status = %s, want pending", got.Status)
	}
	if got.Owner != "" {
		t.Fatalf("parked task owner = %q, want cleared", got.Owner)
	}
	if got.Metadata["permanent_error"] != permanentErrorReviewExceeded {
		t.Fatalf("parked task permanent_error = %q", got.Metadata["permanent_error"])
	}
	if got.Metadata["review_rejections"] != strconv.Itoa(maxReviewRejections) {
		t.Fatalf("parked task rejection count = %q, want %d", got.Metadata["review_rejections"], maxReviewRejections)
	}
	if got.Metadata["review_note"] != "third attempt still broken" {
		t.Fatalf("parked task lost the final review note: %v", got.Metadata)
	}

	if len(notified) != 1 {
		t.Fatalf("leader notifications = %d, want exactly 1 park note", len(notified))
	}
	if !strings.Contains(notified[0], id) || !strings.Contains(notified[0], permanentErrorReviewExceeded) {
		t.Fatalf("park notification missing task/error: %q", notified[0])
	}

	// The dependent must still be blocked by the parked task.
	dep, _ := board.Get(dependent.ID)
	if len(dep.BlockedBy) != 1 || dep.BlockedBy[0] != id {
		t.Fatalf("dependency edge lost: %v", dep.BlockedBy)
	}

	// A parked task refuses further verdicts (owner is gone, no rework left).
	res, err = decide.Execute(context.Background(), mustJSON(t, map[string]interface{}{
		"team_id": team.ID, "task_id": id, "verdict": "changes", "note": "again",
	}))
	if err != nil {
		t.Fatalf("verdict on parked task returned error: %v", err)
	}
	if !res.IsError || !strings.Contains(res.Content, "parked with permanent_error") {
		t.Fatalf("verdict on a parked task must be refused: %s", res.Content)
	}
}
