package subagent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
)

// Workstream 5a: the process-wide sub-agent Manager is scoped to the host
// session. These tests pin the switch semantics (cancel old runs, drop old
// idle reports, fresh per-session budget) and the legacy-compat path where a
// host never calls SetSession (desktop/ACP).

func TestSpawnTagsCurrentSession(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	defer m.Shutdown()
	m.SetSession("session-a")

	id := m.Spawn("worker", "task", "task", nil, context.Background())
	snap, ok := m.Snapshot(id)
	if !ok {
		t.Fatalf("snapshot for %s not found", id)
	}
	if snap.SessionID != "session-a" {
		t.Fatalf("snapshot SessionID = %q, want session-a", snap.SessionID)
	}
	statuses := m.Statuses()
	if len(statuses) != 1 || statuses[0].SessionID != "session-a" {
		t.Fatalf("Statuses must expose the session, got %+v", statuses)
	}
}

func TestSetSessionCancelsAndHidesOldAgents(t *testing.T) {
	m := NewManager(config.SubAgentConfig{MaxConcurrent: 4})
	defer m.Shutdown()
	m.SetSession("session-a")

	runningID := m.Spawn("running", "task-a", "task-a", nil, context.Background())
	sa, _ := m.Get(runningID)
	sa.setStatus(StatusRunning)
	cancelled := false
	m.SetCancel(runningID, func() { cancelled = true })
	pendingID := m.Spawn("pending", "task-b", "task-b", nil, context.Background())
	m.Complete(m.Spawn("done", "task-c", "task-c", nil, context.Background()), "done-a", nil)

	m.SetSession("session-b")

	if !cancelled {
		t.Fatal("SetSession must cancel the old session's running agent")
	}
	for _, id := range []string{runningID, pendingID} {
		if _, ok := m.Get(id); ok {
			t.Fatalf("old-session agent %s must not survive the switch", id)
		}
	}
	if got := m.List(); len(got) != 0 {
		t.Fatalf("new session must list 0 old agents, got %d", len(got))
	}
	if m.Cancel(pendingID) {
		t.Fatal("Cancel must reject an old-session id")
	}
	if _, ok := m.FindActiveByTask("task-b", "pending"); ok {
		t.Fatal("FindActiveByTask must not match an old-session agent")
	}
}

func TestSetSessionNotFoundErrorsAreSessionAware(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	defer m.Shutdown()
	m.SetSession("session-a")
	old := m.Spawn("worker", "task", "task", nil, context.Background())

	m.SetSession("session-b")

	err := m.SendToAgent(old, AgentMessage{Message: "hello"})
	if err == nil || !strings.Contains(err.Error(), "not found in this session") {
		t.Fatalf("SendToAgent error = %v, want session-scoped not found", err)
	}
	if _, err := WaitForSnapshotWithProgress(context.Background(), m, old, time.Millisecond, nil); err == nil ||
		!strings.Contains(err.Error(), "not found in this session") {
		t.Fatalf("wait error = %v, want session-scoped not found", err)
	}
}

func TestSetSessionDropsOldIdleReports(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	defer m.Shutdown()
	m.SetSession("session-a")

	finished := m.Spawn("a", "task-a", "task-a", nil, context.Background())
	m.Complete(finished, "a-result", nil)
	if pending, _ := m.IdleReportStats(); pending != 1 {
		t.Fatalf("old session report not queued, pending=%d", pending)
	}

	m.SetSession("session-b")
	if pending, _ := m.IdleReportStats(); pending != 0 {
		t.Fatalf("old-session report must be dropped on switch, pending=%d", pending)
	}
	if reports := m.DrainIdleReports(); len(reports) != 0 {
		t.Fatalf("drain in the new session returned %d old report(s)", len(reports))
	}
	select {
	case <-m.IdleWakeCh():
		t.Fatal("the switch must clear the stale wake edge")
	default:
	}

	// A late terminal transition of an old-session run must not enqueue.
	stale := &SubAgent{ID: "sa-stale", Name: "stale", SessionID: "session-a", Status: StatusCompleted}
	m.enqueueIdleReport(stale)
	if pending, _ := m.IdleReportStats(); pending != 0 {
		t.Fatalf("a late old-session report must be dropped, pending=%d", pending)
	}

	// The new session's own reports still arrive.
	fresh := m.Spawn("b", "task-b", "task-b", nil, context.Background())
	m.Complete(fresh, "b-result", nil)
	reports := m.DrainIdleReports()
	if len(reports) != 1 || reports[0].ID != fresh || reports[0].SessionID != "session-b" {
		t.Fatalf("new-session report missing, got %+v", reports)
	}
}

func TestSetSessionPerSessionSpawnBudget(t *testing.T) {
	m := NewManager(config.SubAgentConfig{MaxConcurrent: 8, MaxTotal: 2})
	defer m.Shutdown()

	m.SetSession("session-a")
	for i := 0; i < 2; i++ {
		id := m.Spawn("a", "task", "task", nil, context.Background())
		if IsSyntheticID(id) {
			t.Fatalf("spawn %d in session-a rejected unexpectedly", i)
		}
	}
	rejected := m.Spawn("a", "task", "task", nil, context.Background())
	if !IsSyntheticID(rejected) {
		t.Fatal("session-a must exhaust its max_total budget")
	}

	m.SetSession("session-b")
	fresh := m.Spawn("b", "task-b", "task-b", nil, context.Background())
	if IsSyntheticID(fresh) {
		t.Fatal("session-b must start with an independent spawn budget")
	}
	second := m.Spawn("b", "task-c", "task-c", nil, context.Background())
	if IsSyntheticID(second) {
		t.Fatal("session-b must allow its second spawn")
	}
	if third := m.Spawn("b", "task-d", "task-d", nil, context.Background()); !IsSyntheticID(third) {
		t.Fatal("session-b must exhaust its own max_total budget")
	}

	// Switching back resets the budget for the re-activated session.
	m.SetSession("session-a")
	if id := m.Spawn("a", "task-e", "task-e", nil, context.Background()); IsSyntheticID(id) {
		t.Fatal("re-activated session must get a fresh budget")
	}
}

func TestSetSessionPerSessionConcurrentLimit(t *testing.T) {
	m := NewManager(config.SubAgentConfig{MaxConcurrent: 1})
	defer m.Shutdown()

	m.SetSession("session-a")
	first := m.Spawn("a", "task-a", "task-a", nil, context.Background())
	if IsSyntheticID(first) {
		t.Fatal("first spawn rejected")
	}
	if reject := m.Spawn("a2", "task-a2", "task-a2", nil, context.Background()); !IsSyntheticID(reject) {
		t.Fatal("session-a must hit the concurrent limit")
	}

	m.SetSession("session-b")
	if id := m.Spawn("b", "task-b", "task-b", nil, context.Background()); IsSyntheticID(id) {
		t.Fatal("session-b must not inherit session-a's concurrency usage")
	}
}

func TestSetSessionSameIDIsNoopAndEmptyRestoresLegacy(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	defer m.Shutdown()

	// Legacy path: no SetSession call - one process-wide namespace.
	legacy := m.Spawn("legacy", "task", "task", nil, context.Background())
	if got := m.List(); len(got) != 1 {
		t.Fatalf("legacy list = %d agents, want 1", len(got))
	}

	m.SetSession("session-a")
	if scoped := m.Spawn("scoped", "task-a", "task-a", nil, context.Background()); IsSyntheticID(scoped) {
		t.Fatal("spawn in session-a rejected")
	}
	m.SetSession("session-a")
	if got := len(m.List()); got != 1 {
		t.Fatalf("same-id SetSession must be a no-op, list=%d", got)
	}

	// Switching to empty restores the legacy unscoped namespace and clears
	// the cancelled session's records.
	m.SetSession("")
	if got := m.List(); len(got) != 0 {
		t.Fatalf("unscoped manager must not resurrect session-a agents, got %d", len(got))
	}
	after := m.Spawn("after", "task", "task", nil, context.Background())
	if snap, ok := m.Snapshot(after); !ok || snap.SessionID != "" {
		t.Fatalf("unscoped spawn must carry no session id, got %+v ok=%v", snap, ok)
	}
	_ = legacy
}

func TestRecordTokenUsageAccumulatesPerAgent(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	defer m.Shutdown()
	id := m.Spawn("worker", "task", "task", nil, context.Background())

	m.RecordTokenUsage(id, provider.TokenUsage{InputTokens: 120, OutputTokens: 30})
	m.RecordTokenUsage(id, provider.TokenUsage{InputTokens: 5, OutputTokens: 7})
	m.RecordTokenUsage("sa-missing", provider.TokenUsage{InputTokens: 99, OutputTokens: 99})

	snap, ok := m.Snapshot(id)
	if !ok {
		t.Fatal("snapshot not found")
	}
	if snap.InputTokens != 125 || snap.OutputTokens != 37 {
		t.Fatalf("tokens = %d/%d, want 125/37", snap.InputTokens, snap.OutputTokens)
	}
}

func TestSweepResultReceiptsRemovesOnlyStaleTxt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".ggcode", "subagent-results")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-45 * 24 * time.Hour)
	fresh := time.Now().Add(-1 * time.Hour)
	write := func(name string, mtime time.Time) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		return path
	}
	stale := write("sa-old.txt", old)
	kept := write("sa-new.txt", fresh)
	other := write("notes.md", old)
	if err := os.MkdirAll(filepath.Join(dir, "nested.txt"), 0o755); err != nil {
		t.Fatal(err)
	}

	removed, err := SweepResultReceipts(ResultReceiptMaxAge)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale receipt must be removed, stat err=%v", err)
	}
	for _, path := range []string{kept, other, filepath.Join(dir, "nested.txt")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("sweep must keep %s: %v", path, err)
		}
	}
}

func TestSweepResultReceiptsMissingDirIsNotAnError(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	removed, err := SweepResultReceipts(ResultReceiptMaxAge)
	if err != nil {
		t.Fatalf("missing receipt dir must not error: %v", err)
	}
	if removed != 0 {
		t.Fatalf("removed = %d, want 0", removed)
	}
}
