package task

import (
	"testing"
	"time"
)

func TestTaskBoardSnapshotRestoreRoundTrip(t *testing.T) {
	m := NewManager()
	a := m.Create("first", "desc a", "doing a", map[string]string{"k": "v"})
	b := m.Create("second", "desc b", "doing b", nil)
	if _, err := m.Update(a.ID, UpdateOptions{Status: ptrStatus(StatusInProgress)}); err != nil {
		t.Fatalf("update a: %v", err)
	}
	if _, err := m.Update(b.ID, UpdateOptions{AddBlockedBy: []string{a.ID}}); err != nil {
		t.Fatalf("add dep: %v", err)
	}

	data, err := m.SnapshotJSON()
	if err != nil {
		t.Fatalf("SnapshotJSON: %v", err)
	}

	m2 := NewManager()
	if err := m2.RestoreJSON(data); err != nil {
		t.Fatalf("RestoreJSON: %v", err)
	}
	got := m2.List()
	if len(got) != 2 {
		t.Fatalf("want 2 tasks after restore, got %d", len(got))
	}
	byID := map[string]Task{}
	for _, tk := range got {
		byID[tk.ID] = tk
	}
	ra, rb := byID[a.ID], byID[b.ID]
	if ra.Status != StatusInProgress || ra.Subject != "first" || ra.Metadata["k"] != "v" {
		t.Errorf("task a not restored faithfully: %+v", ra)
	}
	if len(rb.BlockedBy) != 1 || rb.BlockedBy[0] != a.ID {
		t.Errorf("dependency edge not restored: %+v", rb)
	}
	if len(ra.Blocks) != 1 || ra.Blocks[0] != b.ID {
		t.Errorf("reverse edge not restored: %+v", ra)
	}

	c := m2.Create("third", "", "", nil)
	if c.ID == a.ID || c.ID == b.ID {
		t.Fatalf("restored manager reused an existing ID: %s", c.ID)
	}
	if numericTaskID(c.ID) <= numericTaskID(b.ID) {
		t.Errorf("new ID should advance past the highest restored ID, got %s (b=%s)", c.ID, b.ID)
	}
}

func TestTaskBoardRestoreEmptyResetsBoard(t *testing.T) {
	m := NewManager()
	m.Create("t", "", "", nil)
	if err := m.RestoreJSON(nil); err != nil {
		t.Fatalf("RestoreJSON(nil): %v", err)
	}
	if got := m.List(); len(got) != 0 {
		t.Errorf("want empty board after restoring empty snapshot, got %d tasks", len(got))
	}
	next := m.Create("fresh", "", "", nil)
	if next.ID != "task-1" {
		t.Errorf("counter should reset with the board, got %s", next.ID)
	}
}

func TestTaskBoardRestoreRejectsNewerVersionAndCorruptData(t *testing.T) {
	m := NewManager()
	keep := m.Create("live", "", "", nil)

	if err := m.RestoreJSON([]byte(`{"version":99,"next_id":1,"tasks":[]}`)); err == nil {
		t.Error("want error for future snapshot version")
	}
	if err := m.RestoreJSON([]byte(`not json`)); err == nil {
		t.Error("want error for corrupt snapshot")
	}

	if got := m.List(); len(got) != 1 || got[0].ID != keep.ID {
		t.Errorf("failed restore clobbered live board: %+v", got)
	}
}

func TestTaskBoardSnapshotIsDeterministicAndDecoupled(t *testing.T) {
	m := NewManager()
	m.Create("zeta", "", "", nil)
	m.Create("alpha", "", "", nil)
	d1, err := m.SnapshotJSON()
	if err != nil {
		t.Fatalf("SnapshotJSON: %v", err)
	}
	d2, _ := m.SnapshotJSON()
	if string(d1) != string(d2) {
		t.Error("two snapshots of an unchanged board differ")
	}

	m2 := NewManager()
	_ = m2.RestoreJSON(d1)
	tasks := m2.List()
	tasks[0].Subject = "mutated"
	if got, _ := m2.Get(tasks[0].ID); got.Subject == "mutated" {
		t.Error("List() returned live references; mutation leaked into the manager")
	}
}

func TestNumericTaskID(t *testing.T) {
	cases := map[string]int{
		"task-1": 1, "task-42": 42, "": 0, "task-": 0, "other": 0, "task-x": 0,
	}
	for in, want := range cases {
		if got := numericTaskID(in); got != want {
			t.Errorf("numericTaskID(%q)=%d, want %d", in, got, want)
		}
	}
}

func ptrStatus(s TaskStatus) *TaskStatus { return &s }

var _ = time.Now

func TestBoardStats(t *testing.T) {
	m := NewManager()
	a := m.Create("done task", "", "", nil)
	b := m.Create("active task", "", "", nil)
	c := m.Create("queued task", "", "", nil)
	if _, err := m.Update(a.ID, UpdateOptions{Status: ptrStatus(StatusCompleted)}); err != nil {
		t.Fatalf("complete a: %v", err)
	}
	if _, err := m.Update(b.ID, UpdateOptions{Status: ptrStatus(StatusInProgress)}); err != nil {
		t.Fatalf("start b: %v", err)
	}
	_ = c

	data, err := m.SnapshotJSON()
	if err != nil {
		t.Fatalf("SnapshotJSON: %v", err)
	}
	completed, inProgress, pending, ok := BoardStats(data)
	if !ok {
		t.Fatal("BoardStats should decode a valid snapshot")
	}
	if completed != 1 || inProgress != 1 || pending != 1 {
		t.Errorf("got completed=%d inProgress=%d pending=%d, want 1/1/1", completed, inProgress, pending)
	}

	if _, _, _, ok := BoardStats(nil); ok {
		t.Error("empty snapshot should not be ok")
	}
	if _, _, _, ok := BoardStats([]byte("{corrupt")); ok {
		t.Error("corrupt snapshot should not be ok")
	}
}

// Review-gate statuses must round-trip unchanged through board.json. Before
// the review gate they were unknown to IsValidStatus and RestoreJSON silently
// downgraded them to pending, losing the review queue on restart.
func TestTaskBoardSnapshotRestoresReviewStatuses(t *testing.T) {
	m := NewManager()
	review := m.Create("delivered", "", "", nil)
	approved := m.Create("accepted", "", "", nil)
	rework := m.Create("rework", "", "", nil)
	legacy := m.Create("legacy", "", "", nil)

	statuses := map[string]TaskStatus{
		review.ID:   StatusPendingReview,
		approved.ID: StatusApproved,
		rework.ID:   StatusChangesRequested,
		legacy.ID:   StatusCompleted,
	}
	for id, st := range statuses {
		if _, err := m.Update(id, UpdateOptions{Status: &st}); err != nil {
			t.Fatalf("set %s: %v", id, err)
		}
	}
	if _, err := m.Update(review.ID, UpdateOptions{Metadata: map[string]string{"result": "delivered text"}}); err != nil {
		t.Fatalf("archive result: %v", err)
	}

	data, err := m.SnapshotJSON()
	if err != nil {
		t.Fatalf("SnapshotJSON: %v", err)
	}
	m2 := NewManager()
	if err := m2.RestoreJSON(data); err != nil {
		t.Fatalf("RestoreJSON: %v", err)
	}
	for id, want := range statuses {
		got, ok := m2.Get(id)
		if !ok {
			t.Fatalf("task %s lost on restore", id)
		}
		if got.Status != want {
			t.Errorf("task %s status = %q, want %q (review statuses must survive restore)", id, got.Status, want)
		}
	}
	gotReview, _ := m2.Get(review.ID)
	if gotReview.Metadata["result"] != "delivered text" {
		t.Errorf("archived result lost on restore: %v", gotReview.Metadata)
	}
}
