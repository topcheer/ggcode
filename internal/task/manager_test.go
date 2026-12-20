package task

import (
	"strings"
	"testing"
)

func TestCreateAndGet(t *testing.T) {
	m := NewManager()
	created := m.Create("Fix auth bug", "Login fails on Safari", "Fixing auth bug", nil)

	if created.ID != "task-1" {
		t.Errorf("expected task-1, got %s", created.ID)
	}
	if created.Subject != "Fix auth bug" {
		t.Errorf("unexpected subject: %s", created.Subject)
	}
	if created.Status != StatusPending {
		t.Errorf("expected pending, got %s", created.Status)
	}

	got, ok := m.Get("task-1")
	if !ok {
		t.Fatal("task not found")
	}
	if got.Subject != created.Subject {
		t.Errorf("subject mismatch: %s vs %s", got.Subject, created.Subject)
	}

	_, ok = m.Get("task-999")
	if ok {
		t.Error("expected not found for nonexistent task")
	}
}

func TestList(t *testing.T) {
	m := NewManager()
	m.Create("A", "", "", nil)
	m.Create("B", "", "", nil)

	list := m.List()
	if len(list) != 2 {
		t.Fatalf("expected 2 tasks, got %d", len(list))
	}
}

func TestUpdate(t *testing.T) {
	m := NewManager()
	created := m.Create("Write tests", "", "", nil)

	inProgress := StatusInProgress
	updated, err := m.Update(created.ID, UpdateOptions{Status: &inProgress})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status != StatusInProgress {
		t.Errorf("expected in_progress, got %s", updated.Status)
	}

	completed := StatusCompleted
	updated, err = m.Update(created.ID, UpdateOptions{Status: &completed})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status != StatusCompleted {
		t.Errorf("expected completed, got %s", updated.Status)
	}
}

func TestUpdateSubject(t *testing.T) {
	m := NewManager()
	created := m.Create("Old subject", "", "", nil)

	newSubj := "New subject"
	updated, err := m.Update(created.ID, UpdateOptions{Subject: &newSubj})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Subject != "New subject" {
		t.Errorf("expected 'New subject', got %s", updated.Subject)
	}
}

func TestBlockDependencies(t *testing.T) {
	m := NewManager()
	a := m.Create("Task A", "", "", nil)
	b := m.Create("Task B", "", "", nil)

	_, err := m.Update(a.ID, UpdateOptions{AddBlocks: []string{b.ID}})
	if err != nil {
		t.Fatal(err)
	}

	gotA, _ := m.Get(a.ID)
	if len(gotA.Blocks) != 1 || gotA.Blocks[0] != b.ID {
		t.Errorf("expected A to block B, got blocks=%v", gotA.Blocks)
	}

	gotB, _ := m.Get(b.ID)
	if len(gotB.BlockedBy) != 1 || gotB.BlockedBy[0] != a.ID {
		t.Errorf("expected B blocked by A, got blockedBy=%v", gotB.BlockedBy)
	}
}

func TestUpdateMetadata(t *testing.T) {
	m := NewManager()
	created := m.Create("Task", "", "", map[string]string{"priority": "high"})

	meta := map[string]string{"assignee": "alice"}
	updated, err := m.Update(created.ID, UpdateOptions{Metadata: meta})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Metadata["priority"] != "high" {
		t.Error("existing metadata lost")
	}
	if updated.Metadata["assignee"] != "alice" {
		t.Error("new metadata not merged")
	}
}

func TestDelete(t *testing.T) {
	m := NewManager()
	m.Create("To delete", "", "", nil)

	if !m.Delete("task-1") {
		t.Error("expected delete to succeed")
	}
	if m.Delete("task-1") {
		t.Error("expected second delete to fail")
	}
}

func TestUpdateNonexistent(t *testing.T) {
	m := NewManager()
	_, err := m.Update("task-999", UpdateOptions{})
	if err == nil {
		t.Error("expected error for nonexistent task")
	}
}

func TestBlockNonexistent(t *testing.T) {
	m := NewManager()
	m.Create("A", "", "", nil)
	_, err := m.Update("task-1", UpdateOptions{AddBlocks: []string{"task-999"}})
	if err == nil {
		t.Error("expected error for nonexistent blocked task")
	}
}

func TestUpdateCycleDetectionNotSwapped(t *testing.T) {

	m := NewManager()
	a := m.Create("A", "", "", nil).ID
	b := m.Create("B", "", "", nil).ID
	c := m.Create("C", "", "", nil).ID
	if _, err := m.Update(b, UpdateOptions{AddBlockedBy: []string{a}}); err != nil {
		t.Fatalf("A blocks B: %v", err)
	}
	if _, err := m.Update(c, UpdateOptions{AddBlockedBy: []string{b}}); err != nil {
		t.Fatalf("B blocks C: %v", err)
	}
	if _, err := m.Update(a, UpdateOptions{AddBlockedBy: []string{c}}); err == nil {
		t.Fatal("cycle A→B→C→A via AddBlockedBy must be rejected (swapped-args bug)")
	}

	m2 := NewManager()
	a2 := m2.Create("A", "", "", nil).ID
	b2 := m2.Create("B", "", "", nil).ID
	c2 := m2.Create("C", "", "", nil).ID
	if _, err := m2.Update(a2, UpdateOptions{AddBlocks: []string{b2}}); err != nil {
		t.Fatalf("A blocks B: %v", err)
	}
	if _, err := m2.Update(b2, UpdateOptions{AddBlocks: []string{c2}}); err != nil {
		t.Fatalf("B blocks C: %v", err)
	}
	if _, err := m2.Update(c2, UpdateOptions{AddBlocks: []string{a2}}); err == nil {
		t.Fatal("cycle via AddBlocks must be rejected (swapped-args bug)")
	}

	m3 := NewManager()
	x := m3.Create("X", "", "", nil).ID
	y := m3.Create("Y", "", "", nil).ID
	if _, err := m3.Update(y, UpdateOptions{AddBlockedBy: []string{x}}); err != nil {
		t.Fatalf("legit edge rejected: %v", err)
	}
}

func TestUpdateCrossArrayCycleNotModified(t *testing.T) {
	m := NewManager()
	m.Create("X", "", "", nil)
	m.Create("B", "", "", nil)

	inProgress := TaskStatus(StatusInProgress)
	_, err := m.Update("task-1", UpdateOptions{
		Status:       &inProgress,
		AddBlocks:    []string{"task-2"},
		AddBlockedBy: []string{"task-2"},
	})
	if err == nil {
		t.Fatal("expected cross-array cycle rejection")
	}

	x, _ := m.Get("task-1")
	if len(x.Blocks) != 0 {
		t.Errorf("task-1 must be unmodified on error, got blocks=%v", x.Blocks)
	}
	if x.Status != StatusPending {
		t.Errorf("task-1 status must stay pending on error, got %s", x.Status)
	}
	b, _ := m.Get("task-2")
	if len(b.BlockedBy) != 0 {
		t.Errorf("task-2 must be unmodified on error, got blockedBy=%v", b.BlockedBy)
	}
}

func TestIssue2581_TransitiveCrossArrayCycleRejectedAtomically(t *testing.T) {
	m := NewManager()
	b := m.Create("B", "", "", nil)
	c := m.Create("C", "", "", nil)
	tt := m.Create("T", "", "", nil)

	if _, err := m.Update(c.ID, UpdateOptions{AddBlockedBy: []string{b.ID}}); err != nil {
		t.Fatalf("setup: %v", err)
	}

	done := StatusCompleted
	_, err := m.Update(tt.ID, UpdateOptions{
		Status:       &done,
		AddBlocks:    []string{b.ID},
		AddBlockedBy: []string{c.ID},
	})
	if err == nil {
		t.Fatal("transitive cross-array cycle must be rejected")
	}

	got, _ := m.Get(tt.ID)
	if got.Status != StatusPending {
		t.Fatalf("#2581: status half-applied: %q", got.Status)
	}
	if len(got.Blocks) != 0 {
		t.Fatalf("#2581: blocks half-applied: %v", got.Blocks)
	}
	gotB, _ := m.Get(b.ID)

	if len(gotB.BlockedBy) != 0 || len(gotB.Blocks) != 1 || gotB.Blocks[0] != c.ID {
		t.Fatalf("#2581: B edges half-applied: blocks=%v blockedBy=%v", gotB.Blocks, gotB.BlockedBy)
	}
	gotC, _ := m.Get(c.ID)
	if len(gotC.BlockedBy) != 1 || gotC.BlockedBy[0] != b.ID {
		t.Fatalf("#2581: C edges mutated: %v", gotC.BlockedBy)
	}

	if _, err2 := m.Update(tt.ID, UpdateOptions{Status: &done, AddBlocks: []string{b.ID}, AddBlockedBy: []string{c.ID}}); err2 == nil {
		t.Fatal("retry after rejection must also fail")
	}
}

// Review gate status model: deliveries wait in pending_review; only approved
// (or legacy completed) counts as accepted. changes_requested is a valid
// board status even though rework parks the task at pending.
func TestReviewStatuses(t *testing.T) {
	for _, st := range []TaskStatus{StatusPendingReview, StatusChangesRequested, StatusApproved, StatusCompleted} {
		if !IsValidStatus(string(st)) {
			t.Errorf("status %q must be valid", st)
		}
	}
	accepted := map[TaskStatus]bool{
		StatusPending:          false,
		StatusInProgress:       false,
		StatusPendingReview:    false,
		StatusChangesRequested: false,
		StatusApproved:         true,
		StatusCompleted:        true,
	}
	for st, want := range accepted {
		if got := IsAcceptedStatus(st); got != want {
			t.Errorf("IsAcceptedStatus(%q) = %v, want %v", st, got, want)
		}
	}
	if !IsAwaitingReview(StatusPendingReview) || IsAwaitingReview(StatusApproved) {
		t.Error("IsAwaitingReview must match only pending_review")
	}
}

func TestUpdateRemoveMetadata(t *testing.T) {
	m := NewManager()
	created := m.Create("parked", "", "", map[string]string{
		"permanent_error": "quota",
		"review_state":    "changes_requested",
		"keep":            "yes",
	})

	approved := StatusApproved
	updated, err := m.Update(created.ID, UpdateOptions{
		Status:         &approved,
		RemoveMetadata: []string{"permanent_error", "review_state"},
		Metadata:       map[string]string{"reviewed_by": "leader"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, parked := updated.Metadata["permanent_error"]; parked {
		t.Error("permanent_error must be deleted, not blanked")
	}
	if _, rework := updated.Metadata["review_state"]; rework {
		t.Error("review_state must be deleted on approve")
	}
	if updated.Metadata["keep"] != "yes" || updated.Metadata["reviewed_by"] != "leader" {
		t.Errorf("unrelated/new metadata lost: %v", updated.Metadata)
	}
}

func TestDigestCountsReviewQueues(t *testing.T) {
	m := NewManager()
	pending := m.Create("waiting", "", "", nil)
	inProgress := m.Create("running", "", "", nil)
	review := m.Create("delivered", "", "", nil)
	rework := m.Create("rework", "", "", nil)
	accepted := m.Create("accepted", "", "", nil)

	set := func(id string, st TaskStatus) {
		t.Helper()
		if _, err := m.Update(id, UpdateOptions{Status: &st}); err != nil {
			t.Fatalf("set %s: %v", id, err)
		}
	}
	set(inProgress.ID, StatusInProgress)
	set(review.ID, StatusPendingReview)
	set(rework.ID, StatusChangesRequested)
	set(accepted.ID, StatusApproved)

	digest := m.Digest(0, 0)
	for _, want := range []string{
		"1 pending", "1 in_progress", "1 pending_review", "1 changes_requested",
		"- " + pending.ID + " [pending]",
		"- " + review.ID + " [pending_review]",
		"- " + rework.ID + " [changes_requested]",
	} {
		if !strings.Contains(digest, want) {
			t.Errorf("digest missing %q:\n%s", want, digest)
		}
	}
	if strings.Contains(digest, accepted.ID) {
		t.Errorf("accepted task must not be listed as open work:\n%s", digest)
	}
}

func TestDigestEmptyWhenOnlyAccepted(t *testing.T) {
	m := NewManager()
	tk := m.Create("done", "", "", nil)
	set := func(id string, st TaskStatus) {
		t.Helper()
		if _, err := m.Update(id, UpdateOptions{Status: &st}); err != nil {
			t.Fatalf("set %s: %v", id, err)
		}
	}
	set(tk.ID, StatusApproved)
	if got := m.Digest(0, 0); got != "" {
		t.Fatalf("digest = %q, want empty when nothing is open", got)
	}
}
