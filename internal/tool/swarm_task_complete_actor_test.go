package tool

import (
	"context"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/task"
	"github.com/topcheer/ggcode/internal/util"
)

func actorCtx(actor string) context.Context {
	if actor == "" {
		return context.Background()
	}
	return util.WithActor(context.Background(), actor)
}

func setupComplete(t *testing.T) (*swarm.Manager, *task.Manager, string, string) {
	t.Helper()
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("actor-complete", "leader")
	board, err := mgr.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatalf("task manager: %v", err)
	}
	tk := board.Create("implement", "do it", "", nil)

	claim := SwarmTaskClaimTool{Manager: mgr}
	res, err := claim.Execute(context.Background(), mustJSON(t, map[string]interface{}{
		"team_id": team.ID, "task_id": tk.ID, "owner": "tm-1",
	}))
	if err != nil || res.IsError {
		t.Fatalf("claim: %v %s", err, res.Content)
	}
	return mgr, board, team.ID, tk.ID
}

// A teammate's self-complete is a delivery: own in_progress task only, and it
// lands in pending_review (never approved/completed).
func TestSwarmTaskCompleteTeammateDeliversToPendingReview(t *testing.T) {
	mgr, board, teamID, taskID := setupComplete(t)
	complete := SwarmTaskCompleteTool{Manager: mgr}

	res, err := complete.Execute(actorCtx("tm-1"), completeInput(teamID, taskID))
	if err != nil || res.IsError {
		t.Fatalf("teammate complete: %v %s", err, res.Content)
	}
	if !strings.Contains(res.Content, "pending review") {
		t.Fatalf("teammate delivery must say pending review, got %s", res.Content)
	}
	got, _ := board.Get(taskID)
	if got.Status != task.StatusPendingReview {
		t.Fatalf("status = %q, want pending_review", got.Status)
	}
	if got.Owner != "tm-1" {
		t.Fatalf("owner = %q, want tm-1 (delivery owner retained)", got.Owner)
	}
	if got.Metadata["reviewed_by"] != "" {
		t.Fatalf("a delivery must not record a reviewer: %v", got.Metadata)
	}

	// Re-delivering an already-delivered task is an error.
	res, err = complete.Execute(actorCtx("tm-1"), completeInput(teamID, taskID))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content, "pending_review") {
		t.Fatalf("double delivery must be rejected, got %s", res.Content)
	}
}

func TestSwarmTaskCompleteTeammateCannotCompleteForeignTask(t *testing.T) {
	mgr, board, teamID, taskID := setupComplete(t)
	complete := SwarmTaskCompleteTool{Manager: mgr}

	res, err := complete.Execute(actorCtx("tm-2"), completeInput(teamID, taskID))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content, "owned by") {
		t.Fatalf("foreign-task complete must be rejected with an ownership error, got %s", res.Content)
	}
	got, _ := board.Get(taskID)
	if got.Status != task.StatusInProgress {
		t.Fatalf("rejected complete must not change status, got %q", got.Status)
	}
}

func TestSwarmTaskCompleteTeammateNeedsInProgress(t *testing.T) {
	mgr, board, teamID, taskID := setupComplete(t)
	// Reset to pending while keeping the teammate as owner (rework state).
	pending := task.StatusPending
	owner := "tm-1"
	if _, err := board.Update(taskID, task.UpdateOptions{Status: &pending, Owner: &owner}); err != nil {
		t.Fatal(err)
	}
	complete := SwarmTaskCompleteTool{Manager: mgr}
	res, err := complete.Execute(actorCtx("tm-1"), completeInput(teamID, taskID))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content, "in_progress") {
		t.Fatalf("teammate complete of a non-in_progress task must be rejected, got %s", res.Content)
	}
}

// Leader/main completion is explicit acceptance and bypasses the review queue
// for pending/in_progress work.
func TestSwarmTaskCompleteLeaderAcceptsDirectly(t *testing.T) {
	mgr, board, teamID, taskID := setupComplete(t)
	complete := SwarmTaskCompleteTool{Manager: mgr}

	res, err := complete.Execute(actorCtx("main"), completeInput(teamID, taskID))
	if err != nil || res.IsError {
		t.Fatalf("leader complete: %v %s", err, res.Content)
	}
	got, _ := board.Get(taskID)
	if got.Status != task.StatusApproved {
		t.Fatalf("leader complete status = %q, want approved", got.Status)
	}
	if got.Metadata["reviewed_by"] != "main" || got.Metadata["reviewed_at"] == "" {
		t.Fatalf("leader acceptance must be audited: %v", got.Metadata)
	}

	// A pending task is accepted directly as well.
	pendingTask := board.Create("queued", "", "", nil)
	res, err = complete.Execute(context.Background(), completeInput(teamID, pendingTask.ID))
	if err != nil || res.IsError {
		t.Fatalf("leader complete of pending: %v %s", err, res.Content)
	}
	if got, _ := board.Get(pendingTask.ID); got.Status != task.StatusApproved {
		t.Fatalf("pending leader complete status = %q, want approved", got.Status)
	}
}

func TestSwarmTaskCompleteLeaderRejectsReviewAndTerminal(t *testing.T) {
	mgr, board, teamID, taskID := setupComplete(t)
	review := task.StatusPendingReview
	if _, err := board.Update(taskID, task.UpdateOptions{Status: &review}); err != nil {
		t.Fatal(err)
	}
	complete := SwarmTaskCompleteTool{Manager: mgr}
	res, err := complete.Execute(actorCtx("leader"), completeInput(teamID, taskID))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content, "team_review_decide") {
		t.Fatalf("leader complete of pending_review must point at the review tool, got %s", res.Content)
	}

	approved := task.StatusApproved
	if _, err := board.Update(taskID, task.UpdateOptions{Status: &approved}); err != nil {
		t.Fatal(err)
	}
	res, err = complete.Execute(actorCtx("leader"), completeInput(teamID, taskID))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content, "already approved") {
		t.Fatalf("terminal complete must be rejected, got %s", res.Content)
	}
}

// Leader acceptance clears a permanent_error marker (explicit acceptance is a
// stronger signal than the parked failure).
func TestSwarmTaskCompleteLeaderClearsPermanentError(t *testing.T) {
	mgr, board, teamID, taskID := setupComplete(t)
	if _, err := board.Update(taskID, task.UpdateOptions{Metadata: map[string]string{"permanent_error": "quota"}}); err != nil {
		t.Fatal(err)
	}
	complete := SwarmTaskCompleteTool{Manager: mgr}
	res, err := complete.Execute(actorCtx("leader"), completeInput(teamID, taskID))
	if err != nil || res.IsError {
		t.Fatalf("leader complete: %v %s", err, res.Content)
	}
	got, _ := board.Get(taskID)
	if _, parked := got.Metadata["permanent_error"]; parked {
		t.Fatalf("leader acceptance must clear permanent_error: %v", got.Metadata)
	}
}
