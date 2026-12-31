// parked regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package swarm

import (
	"testing"

	"github.com/topcheer/ggcode/internal/task"
)

// ---- from zz_issue2786_test.go ----

func TestIssue2786_ParkedBlockerKeepsDependentsBlocked(t *testing.T) {
	tmMgr := task.NewManager()

	blocker := tmMgr.Create("blocker", "quota dead", "", nil)
	if _, err := tmMgr.Update(blocker.ID, task.UpdateOptions{
		Status:   strPtr(task.StatusCompleted),
		Metadata: map[string]string{"permanent_error": "quota", "error": "429"},
	}); err != nil {
		t.Fatal(err)
	}

	dependent := tmMgr.Create("dependent", "needs blocker output", "", nil)
	dependent, err := tmMgr.Update(dependent.ID, task.UpdateOptions{
		AddBlockedBy: []string{blocker.ID},
	})
	if err != nil {
		t.Fatal(err)
	}

	if allBlockersComplete(tmMgr, dependent) {
		t.Fatal("#2786: parked blocker (completed+permanent_error) must keep dependents blocked - they would execute on nonexistent output")
	}
}

func TestIssue2786_MaxRetriesParkingKeepsDependentsBlocked(t *testing.T) {
	tmMgr := task.NewManager()

	blocker := tmMgr.Create("blocker", "poison task", "", nil)
	if _, err := tmMgr.Update(blocker.ID, task.UpdateOptions{
		Status: strPtr(task.StatusCompleted),
		Metadata: map[string]string{
			"permanent_error": "max_retries_exceeded",
			"retry_attempts":  "3",
		},
	}); err != nil {
		t.Fatal(err)
	}

	dependent := tmMgr.Create("dependent", "waits", "", nil)
	dependent, err := tmMgr.Update(dependent.ID, task.UpdateOptions{
		AddBlockedBy: []string{blocker.ID},
	})
	if err != nil {
		t.Fatal(err)
	}

	if allBlockersComplete(tmMgr, dependent) {
		t.Fatal("#2786: max_retries-parked blocker must keep dependents blocked")
	}
}

func TestIssue2786_GenuineCompletionStillUnblocks(t *testing.T) {
	tmMgr := task.NewManager()

	blocker := tmMgr.Create("blocker", "real work", "", nil)
	if _, err := tmMgr.Update(blocker.ID, task.UpdateOptions{Status: strPtr(task.StatusCompleted)}); err != nil {
		t.Fatal(err)
	}

	dependent := tmMgr.Create("dependent", "waits", "", nil)
	dependent, err := tmMgr.Update(dependent.ID, task.UpdateOptions{
		AddBlockedBy: []string{blocker.ID},
	})
	if err != nil {
		t.Fatal(err)
	}

	if !allBlockersComplete(tmMgr, dependent) {
		t.Fatal("genuine completion must unblock dependents (regression guard)")
	}
}

// ---- from zz_issue2786b_test.go ----

func TestIssue2786_MixedBlockersOneParkedStaysLocked(t *testing.T) {
	tmMgr := task.NewManager()

	good := tmMgr.Create("good", "real success", "", nil)
	completed := task.StatusCompleted
	if _, err := tmMgr.Update(good.ID, task.UpdateOptions{Status: &completed}); err != nil {
		t.Fatal(err)
	}
	bad := tmMgr.Create("bad", "quota dead", "", nil)
	if _, err := tmMgr.Update(bad.ID, task.UpdateOptions{
		Status:   &completed,
		Metadata: map[string]string{"permanent_error": "auth"},
	}); err != nil {
		t.Fatal(err)
	}

	dep := task.Task{ID: "dependent-mixed", Subject: "needs both", BlockedBy: []string{good.ID, bad.ID}}
	if allBlockersComplete(tmMgr, dep) {
		t.Fatal("#2786: dependent unlocked when one of several blockers is parked")
	}
}
