package swarm

import (
	"testing"

	"github.com/topcheer/ggcode/internal/task"
)

// The review gate's core invariant: only accepted work unblocks dependents.
// pending_review / changes_requested are deliveries in flight, not approvals.
func TestAllBlockersCompleteReviewGate(t *testing.T) {
	cases := []struct {
		name   string
		status task.TaskStatus
		meta   map[string]string
		want   bool
	}{
		{"pending", task.StatusPending, nil, false},
		{"in_progress", task.StatusInProgress, nil, false},
		{"pending_review", task.StatusPendingReview, nil, false},
		{"changes_requested", task.StatusChangesRequested, nil, false},
		{"approved", task.StatusApproved, nil, true},
		{"legacy completed", task.StatusCompleted, nil, true},
		{"approved but parked", task.StatusApproved, map[string]string{"permanent_error": "quota"}, false},
		{"legacy completed but parked", task.StatusCompleted, map[string]string{"permanent_error": "max_retries_exceeded"}, false},
	}
	for _, tc := range cases {
		tmMgr := task.NewManager()
		blocker := tmMgr.Create("blocker", "", "", nil)
		if _, err := tmMgr.Update(blocker.ID, task.UpdateOptions{Status: &tc.status, Metadata: tc.meta}); err != nil {
			t.Fatalf("%s: set blocker: %v", tc.name, err)
		}
		dependent := tmMgr.Create("dependent", "", "", nil)
		dependent, err := tmMgr.Update(dependent.ID, task.UpdateOptions{AddBlockedBy: []string{blocker.ID}})
		if err != nil {
			t.Fatalf("%s: add dep: %v", tc.name, err)
		}
		if got := allBlockersComplete(tmMgr, dependent); got != tc.want {
			t.Errorf("%s: allBlockersComplete = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A dependency that was approved after rework unblocks downstream work; the
// same blocker in rework (pending + review_state=changes_requested) does not.
func TestDependentStaysBlockedThroughRework(t *testing.T) {
	tmMgr := task.NewManager()
	blocker := tmMgr.Create("delivery", "", "", nil)
	dependent := tmMgr.Create("downstream", "", "", nil)
	if _, err := tmMgr.Update(dependent.ID, task.UpdateOptions{AddBlockedBy: []string{blocker.ID}}); err != nil {
		t.Fatal(err)
	}
	dependent, _ = tmMgr.Get(dependent.ID)

	review := task.StatusPendingReview
	if _, err := tmMgr.Update(blocker.ID, task.UpdateOptions{Status: &review}); err != nil {
		t.Fatal(err)
	}
	if allBlockersComplete(tmMgr, dependent) {
		t.Fatal("pending_review blocker must not unblock downstream work")
	}

	// Reject -> rework: pending with review_state=changes_requested.
	pending := task.StatusPending
	if _, err := tmMgr.Update(blocker.ID, task.UpdateOptions{
		Status:   &pending,
		Metadata: map[string]string{"review_state": "changes_requested", "review_rejections": "1"},
	}); err != nil {
		t.Fatal(err)
	}
	if allBlockersComplete(tmMgr, dependent) {
		t.Fatal("rework blocker must stay blocking")
	}

	approved := task.StatusApproved
	if _, err := tmMgr.Update(blocker.ID, task.UpdateOptions{
		Status:         &approved,
		RemoveMetadata: []string{"review_state"},
	}); err != nil {
		t.Fatal(err)
	}
	if !allBlockersComplete(tmMgr, dependent) {
		t.Fatal("approved blocker must unblock downstream work")
	}
}

// Legacy boards (pre-review-gate) keep unblocking dependents.
func TestLegacyCompletedBlockerStillUnblocks(t *testing.T) {
	tmMgr := task.NewManager()
	blocker := tmMgr.Create("old done", "", "", nil)
	completed := task.StatusCompleted
	if _, err := tmMgr.Update(blocker.ID, task.UpdateOptions{Status: &completed}); err != nil {
		t.Fatal(err)
	}
	dependent := tmMgr.Create("downstream", "", "", nil)
	dependent, err := tmMgr.Update(dependent.ID, task.UpdateOptions{AddBlockedBy: []string{blocker.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if !allBlockersComplete(tmMgr, dependent) {
		t.Fatal("legacy completed blocker must unblock dependents")
	}
}
