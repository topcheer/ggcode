package tool

import (
	"context"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/task"
)

// Approving a delivery is the dependency-gate release: the task becomes
// approved, any permanent_error marker is cleared, and dependents can finally
// be claimed.
func TestTeamReviewApproveUnblocksDependentAndClearsPermanentError(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("review-deps", "leader")
	board, err := mgr.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatalf("task manager: %v", err)
	}

	blocker := board.Create("blocker", "", "", nil)
	review := task.StatusPendingReview
	owner := "tm-1"
	if _, err := board.Update(blocker.ID, task.UpdateOptions{
		Status:   &review,
		Owner:    &owner,
		Metadata: map[string]string{"permanent_error": "quota", "result": "delivered"},
	}); err != nil {
		t.Fatal(err)
	}
	dependent := board.Create("downstream", "", "", nil)
	if _, err := board.Update(dependent.ID, task.UpdateOptions{AddBlockedBy: []string{blocker.ID}}); err != nil {
		t.Fatal(err)
	}

	claim := SwarmTaskClaimTool{Manager: mgr}
	claimInput := func() []byte {
		return mustJSON(t, map[string]interface{}{"team_id": team.ID, "task_id": dependent.ID, "owner": "tm-2"})
	}
	res, err := claim.Execute(context.Background(), claimInput())
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content, "blocked by uncompleted dependencies") {
		t.Fatalf("dependent must stay blocked while the blocker is pending_review, got: %s", res.Content)
	}

	decide := TeamReviewDecideTool{Manager: mgr}
	res, err = decide.Execute(context.Background(), mustJSON(t, map[string]interface{}{
		"team_id": team.ID, "task_id": blocker.ID, "verdict": "approve",
	}))
	if err != nil || res.IsError {
		t.Fatalf("approve: %v %s", err, res.Content)
	}
	got, _ := board.Get(blocker.ID)
	if got.Status != task.StatusApproved {
		t.Fatalf("blocker status = %q, want approved", got.Status)
	}
	if _, parked := got.Metadata["permanent_error"]; parked {
		t.Fatalf("approve must clear permanent_error: %v", got.Metadata)
	}

	res, err = claim.Execute(context.Background(), claimInput())
	if err != nil || res.IsError {
		t.Fatalf("dependent must be claimable after approve: %v %s", err, res.Content)
	}
	dependentGot, _ := board.Get(dependent.ID)
	if dependentGot.Status != task.StatusInProgress {
		t.Fatalf("dependent status = %q, want in_progress", dependentGot.Status)
	}
}

// Changes/reject keeps the dependency blocked (the task is pending, not
// accepted) and keeps the original owner.
func TestTeamReviewChangesKeepsDependencyBlocked(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("review-rework", "leader")
	board, err := mgr.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatalf("task manager: %v", err)
	}
	blocker := board.Create("blocker", "", "", nil)
	review := task.StatusPendingReview
	owner := "tm-1"
	if _, err := board.Update(blocker.ID, task.UpdateOptions{Status: &review, Owner: &owner, Metadata: map[string]string{"result": "draft"}}); err != nil {
		t.Fatal(err)
	}
	dependent := board.Create("downstream", "", "", nil)
	if _, err := board.Update(dependent.ID, task.UpdateOptions{AddBlockedBy: []string{blocker.ID}}); err != nil {
		t.Fatal(err)
	}

	decide := TeamReviewDecideTool{Manager: mgr}
	res, err := decide.Execute(context.Background(), mustJSON(t, map[string]interface{}{
		"team_id": team.ID, "task_id": blocker.ID, "verdict": "changes", "note": "add tests",
	}))
	if err != nil || res.IsError {
		t.Fatalf("changes: %v %s", err, res.Content)
	}
	blockerGot, _ := board.Get(blocker.ID)
	if blockerGot.Status != task.StatusPending || blockerGot.Owner != "tm-1" {
		t.Fatalf("rework state = status %q owner %q, want pending/tm-1", blockerGot.Status, blockerGot.Owner)
	}

	claim := SwarmTaskClaimTool{Manager: mgr}
	res, err = claim.Execute(context.Background(), mustJSON(t, map[string]interface{}{
		"team_id": team.ID, "task_id": dependent.ID, "owner": "tm-2",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content, "blocked by uncompleted dependencies") {
		t.Fatalf("rework blocker must keep the dependent blocked, got: %s", res.Content)
	}
}

// approve only accepts delivered (pending_review) tasks; a queued task is not
// silently accepted by the review path.
func TestTeamReviewApproveRejectsNonReviewStatus(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("review-status", "leader")
	board, err := mgr.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatalf("task manager: %v", err)
	}
	tk := board.Create("not delivered", "", "", nil)

	decide := TeamReviewDecideTool{Manager: mgr}
	res, err := decide.Execute(context.Background(), mustJSON(t, map[string]interface{}{
		"team_id": team.ID, "task_id": tk.ID, "verdict": "approve",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content, "pending_review") {
		t.Fatalf("approving a pending task must be refused, got: %s", res.Content)
	}
	got, _ := board.Get(tk.ID)
	if got.Status != task.StatusPending {
		t.Fatalf("refused approve must not change status, got %q", got.Status)
	}
}
