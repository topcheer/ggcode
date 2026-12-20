package swarm

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/task"
)

func newBoardTestManager(t *testing.T) *Manager {
	t.Helper()
	m := NewManager(config.SwarmConfig{}, "sess-t", nil,
		func(_ provider.Provider, _ interface{}, _ string, _ int) AgentRunner {
			return &mockAgentRunner{
				runStreamFn: func(ctx context.Context, _ string, _ func(provider.StreamEvent)) error {
					<-ctx.Done()
					return nil
				},
			}
		},
		func(_ []string) interface{} { return nil },
	)
	t.Cleanup(m.Shutdown)
	return m
}

func waitForFile(t *testing.T, path string, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func TestBoardPersistenceRoundTrip(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	m := newBoardTestManager(t)
	team := m.CreateTeam("persist-team", "leader-1")

	tm, err := m.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatalf("EnsureTaskManager: %v", err)
	}
	t1 := tm.Create("alpha", "first task", "", nil)
	t2 := tm.Create("beta", "second task", "", nil)
	ip := task.StatusInProgress
	if _, err := tm.Update(t1.ID, task.UpdateOptions{Status: &ip}); err != nil {
		t.Fatalf("claim t1: %v", err)
	}

	m.EmitBoardUpdated(team.ID)
	boardFile := m.boardPersistPath(team.ID)
	if !waitForFile(t, boardFile, 3*time.Second) {
		t.Fatalf("board snapshot never landed at %s", boardFile)
	}

	// Restart (#5860 namespace model): a fresh manager on the SAME
	// session namespace restores the team directly - the directory IS
	// the ownership, no lease to age out.
	m2 := newBoardTestManager(t)
	if _, err := m2.RestoreTeam(team.ID); err != nil {
		t.Fatalf("RestoreTeam(restart): %v", err)
	}
	restored, err := m2.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatalf("EnsureTaskManager(restart): %v", err)
	}
	got1, ok1 := restored.Get(t1.ID)
	got2, ok2 := restored.Get(t2.ID)
	if !ok1 || !ok2 {
		t.Fatalf("restored board lost tasks: t1=%v t2=%v", ok1, ok2)
	}

	if got1.Status != task.StatusPending {
		t.Errorf("in_progress task not rolled back to pending: got %s", got1.Status)
	}
	if got2.Status != task.StatusPending {
		t.Errorf("pending task changed status: got %s", got2.Status)
	}
	if got1.Subject != "alpha" || got2.Subject != "beta" {
		t.Errorf("restored subjects wrong: %q %q", got1.Subject, got2.Subject)
	}
}

func TestBoardPersistenceCorruptFileStartsEmpty(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	path := newBoardTestManager(t).boardPersistPath("team-99")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"version":999,"garbage":`), 0o644); err != nil {
		t.Fatal(err)
	}

	tm := newBoardTestManager(t).loadTeamBoard("team-99")
	if tasks := tm.List(); len(tasks) != 0 {
		t.Errorf("corrupt board should start empty, got %d task(s)", len(tasks))
	}
}

func TestBoardPersistenceMissingFileStartsEmpty(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	tm := newBoardTestManager(t).loadTeamBoard("team-404")
	if tasks := tm.List(); len(tasks) != 0 {
		t.Errorf("missing board should start empty, got %d task(s)", len(tasks))
	}
}

// The review queue must survive a restart: loadTeamBoard only rolls back
// in_progress (the previous owner died); pending_review / changes_requested /
// approved are durable review state.
func TestBoardPersistenceKeepsReviewStatuses(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	m := newBoardTestManager(t)
	team := m.CreateTeam("review-persist", "leader-1")
	tm, err := m.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatalf("EnsureTaskManager: %v", err)
	}

	review := tm.Create("delivered", "", "", nil)
	approved := tm.Create("accepted", "", "", nil)
	rework := tm.Create("rework", "", "", nil)
	running := tm.Create("running", "", "", nil)

	reviewSt, approvedSt, reworkSt, runningSt := task.StatusPendingReview, task.StatusApproved, task.StatusChangesRequested, task.StatusInProgress
	for id, st := range map[string]task.TaskStatus{
		review.ID:   reviewSt,
		approved.ID: approvedSt,
		rework.ID:   reworkSt,
		running.ID:  runningSt,
	} {
		if _, err := tm.Update(id, task.UpdateOptions{Status: &st}); err != nil {
			t.Fatalf("set %s: %v", id, err)
		}
	}
	if err := m.persistTeamBoardNow(team.ID, tm); err != nil {
		t.Fatalf("persist: %v", err)
	}

	m2 := newBoardTestManager(t)
	restored := m2.loadTeamBoard(team.ID)
	for id, want := range map[string]task.TaskStatus{
		review.ID:   task.StatusPendingReview,
		approved.ID: task.StatusApproved,
		rework.ID:   task.StatusChangesRequested,
		running.ID:  task.StatusPending, // only in_progress rolls back
	} {
		got, ok := restored.Get(id)
		if !ok {
			t.Fatalf("task %s lost on load", id)
		}
		if got.Status != want {
			t.Errorf("task %s status after load = %q, want %q", id, got.Status, want)
		}
	}
}
