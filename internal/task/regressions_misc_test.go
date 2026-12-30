// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package task

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// ---- from zz_issue2764_test.go ----

func TestIssue2764_DigestDeterministicAcrossCalls(t *testing.T) {
	m := NewManager()
	for i := 0; i < 25; i++ {
		m.Create("task subject", "d", "af", nil)
	}
	a := m.Digest(20, 5000)
	b := m.Digest(20, 5000)
	if a == "" {
		t.Fatal("digest empty with 25 pending tasks")
	}
	if a != b {
		t.Fatalf("two digests of an unchanged board differ:\n--- A ---\n%s\n--- B ---\n%s", a, b)
	}

	for i := 1; i <= 20; i++ {
		id := fmt.Sprintf("task-%d", i)
		if !strings.Contains(a, "- "+id+" [") {
			t.Fatalf("expected %s in digest (oldest-first head), digest:\n%s", id, a)
		}
	}
	if strings.Contains(a, "task-21 ") {
		t.Fatalf("task-21 should be dropped (beyond maxTasks 20), digest:\n%s", a)
	}
}

func TestIssue2764_InProgressLeadsAndSurvivesCap(t *testing.T) {
	m := NewManager()

	for i := 0; i < 20; i++ {
		m.Create("old", "d", "af", nil)
	}

	latest := m.Create("active work", "d", "af", nil)
	inProgress := StatusInProgress
	if _, err := m.Update(latest.ID, UpdateOptions{Status: &inProgress}); err != nil {
		t.Fatalf("update: %v", err)
	}
	d := m.Digest(20, 5000)
	var body []string
	for _, ln := range strings.Split(d, "\n") {
		if strings.HasPrefix(ln, "- ") {
			body = append(body, ln)
		}
	}
	if len(body) != 20 {
		t.Fatalf("listed %d tasks, want 20", len(body))
	}
	if !strings.Contains(body[0], latest.ID) {
		t.Fatalf("in-progress task %s not first in digest:\n%s", latest.ID, d)
	}

	if strings.Contains(d, "task-20 ") {
		t.Fatalf("newest pending task-20 should be dropped, digest:\n%s", d)
	}
}

func TestIssue2764_TruncationOnLineBoundary(t *testing.T) {
	m := NewManager()
	for i := 0; i < 30; i++ {
		m.Create(strings.Repeat("x", 60), "d", "af", nil)
	}
	a := m.Digest(20, 400)
	b := m.Digest(20, 400)
	if a != b {
		t.Fatalf("truncated digests unstable:\n%s\n---\n%s", a, b)
	}
	if !strings.HasSuffix(a, "... (truncated)") {
		t.Fatalf("missing truncation marker:\n%s", a)
	}
	for _, ln := range strings.Split(a, "\n") {
		if !strings.HasPrefix(ln, "- ") && !strings.HasPrefix(ln, "Task board") && ln != "... (truncated)" {
			t.Fatalf("mid-line cut detected: %q", ln)
		}
	}
}

func TestIssue2764_ListDeterministicOrder(t *testing.T) {
	m := NewManager()

	var created []Task
	for i := 0; i < 3; i++ {
		created = append(created, m.Create("s", "d", "af", nil))
	}
	same := time.Now()
	for _, tk := range created {
		m.tasks[tk.ID].CreatedAt = same
	}

	m.Create("newest", "d", "af", nil)

	got := m.List()
	var ids []string
	for _, tk := range got {
		ids = append(ids, tk.ID)
	}
	want := "task-1,task-2,task-3,task-4"
	if strings.Join(ids, ",") != want {
		t.Fatalf("List order = %v, want %v", ids, want)
	}
}

// ---- from zz_issue4370_test.go ----

func issue4370Snapshot(t *testing.T, tasks []persistedTask) []byte {
	t.Helper()
	raw, err := json.Marshal(snapshotFormat{Version: snapshotVersion, NextID: 100, Tasks: tasks})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestIssue4370DuplicateIDSkippedNotSilentlyDropped(t *testing.T) {
	m := NewManager()
	data := issue4370Snapshot(t, []persistedTask{
		{ID: "task-1", Subject: "first", Status: StatusPending},
		{ID: "task-2", Subject: "second", Status: StatusPending},
		{ID: "task-1", Subject: "duplicate-later", Status: StatusCompleted},
	})
	if err := m.RestoreJSON(data); err != nil {
		t.Fatalf("RestoreJSON: %v", err)
	}
	got, ok := m.Get("task-1")
	if !ok {
		t.Fatal("task-1 missing after restore")
	}
	if got.Subject != "first" {
		t.Fatalf("duplicate overwrite: task-1 subject = %q, want %q (first occurrence must win)", got.Subject, "first")
	}
	if _, ok := m.Get("task-2"); !ok {
		t.Fatal("task-2 missing after restore - duplicate skip must not drop distinct tasks")
	}
}

func TestIssue4370InvalidStatusNormalizedToPending(t *testing.T) {
	m := NewManager()
	data := issue4370Snapshot(t, []persistedTask{
		{ID: "task-1", Subject: "bad-status", Status: TaskStatus("in_progress_old_spelling")},
		{ID: "task-2", Subject: "empty-status", Status: ""},
		{ID: "task-3", Subject: "valid", Status: StatusCompleted},
	})
	if err := m.RestoreJSON(data); err != nil {
		t.Fatalf("RestoreJSON: %v", err)
	}
	for _, id := range []string{"task-1", "task-2"} {
		got, ok := m.Get(id)
		if !ok {
			t.Fatalf("%s missing after restore", id)
		}
		if got.Status != StatusPending {
			t.Fatalf("%s status = %q, want pending (invalid status must be normalized)", id, got.Status)
		}
	}

	if got, _ := m.Get("task-3"); got.Status != StatusCompleted {
		t.Fatalf("task-3 status = %q, want completed (valid statuses must not be touched)", got.Status)
	}

	out, err := m.SnapshotJSON()
	if err != nil {
		t.Fatal(err)
	}
	m2 := NewManager()
	if err := m2.RestoreJSON(out); err != nil {
		t.Fatal(err)
	}
	for _, tk := range m2.List() {
		if !IsValidStatus(string(tk.Status)) {
			t.Fatalf("round trip re-persisted invalid status %q for %s", tk.Status, tk.ID)
		}
	}
}

func TestIssue4370BoardStatsConsistentAfterNormalize(t *testing.T) {
	m := NewManager()
	data := issue4370Snapshot(t, []persistedTask{
		{ID: "task-1", Subject: "was-invalid", Status: TaskStatus("weird")},
	})
	if err := m.RestoreJSON(data); err != nil {
		t.Fatalf("RestoreJSON: %v", err)
	}

	out, err := m.SnapshotJSON()
	if err != nil {
		t.Fatal(err)
	}
	completed, inProgress, pending, ok := BoardStats(out)
	if !ok || completed != 0 || inProgress != 0 || pending != 1 {
		t.Fatalf("BoardStats = (completed=%d, inProgress=%d, pending=%d, ok=%v), want pending=1 (pre-fix: all zeros)", completed, inProgress, pending, ok)
	}
}
