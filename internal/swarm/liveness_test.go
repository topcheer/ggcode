package swarm

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/task"
)

// livenessManager returns a manager isolated under a temp board root. The
// poll interval is long: tests that spawn a teammate must decide exactly
// when a claim happens (via task_available or a short interval), otherwise
// a background poll can claim the fixture tasks mid-assertion.
func livenessManager(t *testing.T) *Manager {
	t.Helper()
	m, _ := testManager(t)
	m.BoardRoot = t.TempDir()
	m.cfg.PollInterval = time.Hour
	t.Cleanup(m.Shutdown)
	return m
}

// ownedBoardTask creates a board task and drives it into the requested
// status/owner in one update.
func ownedBoardTask(t *testing.T, board *task.Manager, subject string, status task.TaskStatus, owner string, meta map[string]string) task.Task {
	t.Helper()
	created := board.Create(subject, "", "", nil)
	ownerCopy := owner
	updated, err := board.Update(created.ID, task.UpdateOptions{
		Status:   &status,
		Owner:    &ownerCopy,
		Metadata: meta,
	})
	if err != nil {
		t.Fatalf("set up task %s: %v", subject, err)
	}
	return updated
}

func getBoardTask(t *testing.T, board *task.Manager, id string) task.Task {
	t.Helper()
	tk, ok := board.Get(id)
	if !ok {
		t.Fatalf("task %s vanished from the board", id)
	}
	return tk
}

// US1-1/2/3/4/5: a shutting-down teammate's queued and running work returns
// to the claimable board, pending_review deliveries stay for the leader, and
// other owners are untouched. One board update + one leader notification.
func TestShutdownTeammateReassignsOnlyItsOwnWork(t *testing.T) {
	m := livenessManager(t)
	team := m.CreateTeam("liveness", "leader-1")
	board, err := m.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatalf("ensure board: %v", err)
	}
	snap, err := m.SpawnTeammate(team.ID, "worker", "32", nil)
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}

	inProgress := ownedBoardTask(t, board, "running", task.StatusInProgress, snap.ID, nil)
	queued := ownedBoardTask(t, board, "queued", task.StatusPending, snap.ID, nil)
	rework := ownedBoardTask(t, board, "rework", task.StatusPending, snap.ID,
		map[string]string{"review_state": "changes_requested", "review_rejections": "1"})
	review := ownedBoardTask(t, board, "delivered", task.StatusPendingReview, snap.ID,
		map[string]string{"review_state": "pending_review"})
	approved := ownedBoardTask(t, board, "accepted", task.StatusApproved, snap.ID, nil)
	foreign := ownedBoardTask(t, board, "other owner", task.StatusInProgress, "tm-other", nil)

	var mu sync.Mutex
	var events []Event
	m.SetOnUpdate(func(ev Event) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	var notified []string
	m.SetDoneSummarySink(func(teamID, teammateID, taskID, summary string) {
		if teammateID != "swarm" {
			t.Errorf("liveness notification sender = %q, want swarm", teammateID)
		}
		if !strings.HasPrefix(summary, "[liveness]") {
			t.Errorf("notification is not a liveness note: %q", summary)
		}
		notified = append(notified, summary)
	})

	if err := m.ShutdownTeammate(team.ID, snap.ID); err != nil {
		t.Fatalf("shutdown teammate: %v", err)
	}

	for _, want := range []struct {
		name string
		id   string
	}{
		{"running", inProgress.ID},
		{"queued", queued.ID},
		{"rework", rework.ID},
	} {
		tk := getBoardTask(t, board, want.id)
		if tk.Status != task.StatusPending {
			t.Errorf("%s task status = %s, want pending", want.name, tk.Status)
		}
		if tk.Owner != "" {
			t.Errorf("%s task owner = %q, want cleared", want.name, tk.Owner)
		}
		if tk.Metadata[metaReassignedFrom] != snap.ID {
			t.Errorf("%s task %s = %q, want %q", want.name, metaReassignedFrom, tk.Metadata[metaReassignedFrom], snap.ID)
		}
		if tk.Metadata[metaReassignReason] != reassignReasonShutdown {
			t.Errorf("%s task %s = %q, want %q", want.name, metaReassignReason, tk.Metadata[metaReassignReason], reassignReasonShutdown)
		}
		if _, err := time.Parse(time.RFC3339, tk.Metadata[metaReassignedAt]); err != nil {
			t.Errorf("%s task %s is not RFC3339: %q", want.name, metaReassignedAt, tk.Metadata[metaReassignedAt])
		}
	}

	// pending_review is a finished delivery awaiting a verdict, not lost work.
	gotReview := getBoardTask(t, board, review.ID)
	if gotReview.Status != task.StatusPendingReview || gotReview.Owner != snap.ID {
		t.Errorf("pending_review task changed: status=%s owner=%q", gotReview.Status, gotReview.Owner)
	}
	if gotReview.Metadata[metaReassignReason] != "" {
		t.Errorf("pending_review task must not get a reassign marker: %v", gotReview.Metadata)
	}
	// Accepted + foreign-owned work is out of scope.
	if got := getBoardTask(t, board, approved.ID); got.Status != task.StatusApproved || got.Owner != snap.ID {
		t.Errorf("approved task changed: status=%s owner=%q", got.Status, got.Owner)
	}
	if got := getBoardTask(t, board, foreign.ID); got.Status != task.StatusInProgress || got.Owner != "tm-other" {
		t.Errorf("foreign task changed: status=%s owner=%q", got.Status, got.Owner)
	}

	mu.Lock()
	sawBoardUpdated := false
	for _, ev := range events {
		if ev.Type == "team_board_updated" && ev.TeamID == team.ID {
			sawBoardUpdated = true
		}
	}
	mu.Unlock()
	if !sawBoardUpdated {
		t.Error("reassignment did not emit a team_board_updated event")
	}
	if len(notified) != 1 {
		t.Fatalf("leader notifications = %d, want exactly 1 batched note", len(notified))
	}
	for _, id := range []string{inProgress.ID, queued.ID, rework.ID} {
		if !strings.Contains(notified[0], id) {
			t.Errorf("leader notification missing reassigned task %s: %q", id, notified[0])
		}
	}
}

// US1-2: a panic/crash runs the same reassignment. The panicking task itself
// is rolled back by the existing retry path; other work owned by the crashed
// teammate must become claimable, pending_review stays untouched.
func TestPanicReassignsOwnedWork(t *testing.T) {
	m := NewManager(
		config.SwarmConfig{},
		"sess-panic",
		nil,
		func(_ provider.Provider, _ interface{}, _ string, _ int) AgentRunner { return panicTestAgent{} },
		func(_ []string) interface{} { return nil },
	)
	m.BoardRoot = t.TempDir()
	m.cfg.PollInterval = 20 * time.Millisecond
	t.Cleanup(m.Shutdown)

	team := m.CreateTeam("panic-team", "leader-1")
	board, err := m.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatalf("ensure board: %v", err)
	}

	// Deterministic: the first spawned teammate is tm-1.
	running := ownedBoardTask(t, board, "running elsewhere", task.StatusInProgress, "tm-1", nil)
	review := ownedBoardTask(t, board, "delivered", task.StatusPendingReview, "tm-1",
		map[string]string{"review_state": "pending_review"})
	var notified []string
	m.SetDoneSummarySink(func(_, _, _, summary string) { notified = append(notified, summary) })

	if _, err := m.SpawnTeammate(team.ID, "crasher", "31", nil); err != nil {
		t.Fatalf("spawn: %v", err)
	}
	// The trigger task is claimed by the polling loop; executeTask panics.
	trigger := board.Create("panic trigger", "", "", nil)
	_ = trigger

	waitTeammateGone(t, m, team.ID, "tm-1")

	tk := getBoardTask(t, board, running.ID)
	if tk.Status != task.StatusPending {
		t.Errorf("crashed owner's running task status = %s, want pending", tk.Status)
	}
	if tk.Owner != "" {
		t.Errorf("crashed owner's running task owner = %q, want cleared", tk.Owner)
	}
	if tk.Metadata[metaReassignReason] != reassignReasonCrash {
		t.Errorf("reassign reason = %q, want %q", tk.Metadata[metaReassignReason], reassignReasonCrash)
	}
	if got := getBoardTask(t, board, review.ID); got.Status != task.StatusPendingReview {
		t.Errorf("pending_review task after crash = %s, want pending_review", got.Status)
	}
	if len(notified) == 0 {
		t.Fatal("crash reassignment did not notify the leader")
	}
}

// waitTeammateGone blocks until the teammate loop has exited. The loop
// closes tm.done on every exit path, including the panic recover.
func waitTeammateGone(t *testing.T, m *Manager, teamID, tmID string) {
	t.Helper()
	m.mu.Lock()
	team, ok := m.teams[teamID]
	m.mu.Unlock()
	if !ok {
		t.Fatalf("team %s vanished", teamID)
	}
	tm, ok := team.getTeammate(tmID)
	if !ok {
		t.Fatalf("teammate %s vanished", tmID)
	}
	tm.mu.Lock()
	done := tm.done
	tm.mu.Unlock()
	if done == nil {
		t.Fatalf("teammate %s has no done channel", tmID)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("teammate %s loop did not exit", tmID)
	}
}

// US1-5: only owner-matched, non-terminal statuses are reassignable.
func TestReassignableTaskStatuses(t *testing.T) {
	cases := []struct {
		name   string
		status task.TaskStatus
		want   bool
	}{
		{"pending", task.StatusPending, true},
		{"in_progress", task.StatusInProgress, true},
		{"changes_requested", task.StatusChangesRequested, true},
		{"pending_review", task.StatusPendingReview, false},
		{"approved", task.StatusApproved, false},
		{"legacy completed", task.StatusCompleted, false},
	}
	for _, tc := range cases {
		if got := reassignableForLiveness(tc.status); got != tc.want {
			t.Errorf("%s: reassignableForLiveness = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// setTeammateStatus forces a spawned teammate into the given status. The
// idle loop would normally drive it; the watchdog tests need deterministic
// working/idle states without running an agent turn.
func setTeammateStatus(t *testing.T, m *Manager, teamID, tmID string, status TeammateStatus) {
	t.Helper()
	m.mu.Lock()
	team, ok := m.teams[teamID]
	m.mu.Unlock()
	if !ok {
		t.Fatalf("team %s vanished", teamID)
	}
	tm, ok := team.getTeammate(tmID)
	if !ok {
		t.Fatalf("teammate %s vanished", tmID)
	}
	tm.setStatus(status)
}

// setTeammateHeartbeat backdates the teammate's LastActiveAt as if its last
// run event happened at the given time.
func setTeammateHeartbeat(t *testing.T, m *Manager, teamID, tmID string, at time.Time) {
	t.Helper()
	m.mu.Lock()
	team, ok := m.teams[teamID]
	m.mu.Unlock()
	if !ok {
		t.Fatalf("team %s vanished", teamID)
	}
	tm, ok := team.getTeammate(tmID)
	if !ok {
		t.Fatalf("teammate %s vanished", tmID)
	}
	tm.mu.Lock()
	tm.LastActiveAt = at
	tm.mu.Unlock()
}

// US2-1/2/3: the scan reclaims in_progress work whose owner stopped working
// or whose task went stale, while a working owner with a fresh task is left
// alone. Owner-less in_progress work is reclaimed too. A working owner's
// heartbeat (run events) protects a task whose board row went stale: the row
// only changes on claim/delivery, so a long task streams for an hour without
// a board update and must not be run twice.
func TestStaleWatchdogScanDecisions(t *testing.T) {
	cases := []struct {
		name      string
		owner     string
		status    TeammateStatus
		age       time.Duration
		heartbeat bool
		want      bool
	}{
		{"working and fresh", "owner", TeammateWorking, time.Minute, false, false},
		{"working but stale", "owner", TeammateWorking, staleInProgressTimeout + time.Minute, false, true},
		{"working, stale row, fresh heartbeat is kept", "owner", TeammateWorking, staleInProgressTimeout + time.Minute, true, false},
		{"idle owner is reclaimed immediately", "owner", TeammateIdle, time.Minute, false, true},
		{"idle owner with a fresh heartbeat is still reclaimed", "owner", TeammateIdle, staleInProgressTimeout + time.Minute, true, true},
		{"shutting-down owner is reclaimed immediately", "owner", TeammateShuttingDown, time.Minute, false, true},
		{"unknown owner is reclaimed", "ghost", TeammateWorking, time.Minute, false, true},
		{"unowned in_progress is reclaimed", "", TeammateWorking, time.Minute, false, true},
	}
	for _, tc := range cases {
		m := livenessManager(t)
		team := m.CreateTeam("scan-"+tc.name, "leader-1")
		board, err := m.EnsureTaskManager(team.ID)
		if err != nil {
			t.Fatalf("%s: ensure board: %v", tc.name, err)
		}
		if tc.owner == "owner" {
			snap, err := m.SpawnTeammate(team.ID, "worker", "32", nil)
			if err != nil {
				t.Fatalf("%s: spawn: %v", tc.name, err)
			}
			tc.owner = snap.ID
			setTeammateStatus(t, m, team.ID, snap.ID, tc.status)
		}
		tk := ownedBoardTask(t, board, "work", task.StatusInProgress, tc.owner, nil)
		// Simulate age without sleeping: scan as if "now" is later.
		scanAt := time.Now().Add(tc.age - time.Minute)
		if tc.heartbeat {
			// The owner streamed an event a minute before the scan: the board
			// row is stale, the teammate is not.
			setTeammateHeartbeat(t, m, team.ID, tc.owner, scanAt.Add(-time.Minute))
		}

		var notified []string
		m.SetDoneSummarySink(func(_, _, _, summary string) { notified = append(notified, summary) })

		if got := m.scanStaleInProgressTasks(scanAt); got != boolToInt(tc.want) {
			t.Fatalf("%s: reaped %d task(s), want %d", tc.name, got, boolToInt(tc.want))
		}
		got := getBoardTask(t, board, tk.ID)
		if tc.want {
			if got.Status != task.StatusPending {
				t.Errorf("%s: status = %s, want pending", tc.name, got.Status)
			}
			if got.Owner != "" {
				t.Errorf("%s: owner = %q, want cleared", tc.name, got.Owner)
			}
			if got.Metadata[metaReassignReason] != reassignReasonStale {
				t.Errorf("%s: reassign_reason = %q, want %q", tc.name, got.Metadata[metaReassignReason], reassignReasonStale)
			}
			if tc.owner != "" && got.Metadata[metaReassignedFrom] != tc.owner {
				t.Errorf("%s: reassigned_from = %q, want %q", tc.name, got.Metadata[metaReassignedFrom], tc.owner)
			}
			if len(notified) != 1 {
				t.Errorf("%s: leader notifications = %d, want 1", tc.name, len(notified))
			} else if !strings.Contains(notified[0], tk.ID) {
				t.Errorf("%s: notification missing task id %s: %q", tc.name, tk.ID, notified[0])
			}
		} else {
			if got.Status != task.StatusInProgress || got.Owner != tc.owner {
				t.Errorf("%s: fresh working task changed: status=%s owner=%q", tc.name, got.Status, got.Owner)
			}
			if got.Metadata[metaReassignReason] != "" {
				t.Errorf("%s: fresh working task got a reassign marker", tc.name)
			}
			if len(notified) != 0 {
				t.Errorf("%s: unexpected leader notification", tc.name)
			}
		}
	}
}

// US2-5: only in_progress is eligible. A pending_review delivery, approved
// work, a queued pending task and a parked permanent failure are untouched
// even when their owner is gone and they are ancient.
func TestStaleWatchdogIgnoresNonInProgress(t *testing.T) {
	m := livenessManager(t)
	team := m.CreateTeam("scan-statuses", "leader-1")
	board, err := m.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatalf("ensure board: %v", err)
	}
	cases := []struct {
		status task.TaskStatus
		meta   map[string]string
	}{
		{task.StatusPending, nil},
		{task.StatusPendingReview, map[string]string{"review_state": "pending_review"}},
		{task.StatusApproved, nil},
		{task.StatusCompleted, nil},
		{task.StatusChangesRequested, nil},
	}
	ids := make([]string, 0, len(cases))
	for _, tc := range cases {
		tk := ownedBoardTask(t, board, string(tc.status), tc.status, "ghost", tc.meta)
		ids = append(ids, tk.ID)
	}
	if got := m.scanStaleInProgressTasks(time.Now().Add(24 * time.Hour)); got != 0 {
		t.Fatalf("reaped %d non-in_progress task(s), want 0", got)
	}
	for i, tc := range cases {
		if got := getBoardTask(t, board, ids[i]); got.Status != tc.status || got.Owner != "ghost" {
			t.Errorf("%s task changed: status=%s owner=%q", tc.status, got.Status, got.Owner)
		}
	}
}

// US2: the watchdog ticker is wired into the manager and exits on Shutdown.
func TestStaleWatchdogTickerRunsAndStopsOnShutdown(t *testing.T) {
	prev := staleWatchdogTick
	staleWatchdogTick = 10 * time.Millisecond
	defer func() { staleWatchdogTick = prev }()

	m := livenessManager(t)
	team := m.CreateTeam("scan-ticker", "leader-1")
	board, err := m.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatalf("ensure board: %v", err)
	}
	tk := ownedBoardTask(t, board, "orphaned", task.StatusInProgress, "ghost", nil)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got := getBoardTask(t, board, tk.ID); got.Status == task.StatusPending {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := getBoardTask(t, board, tk.ID); got.Status != task.StatusPending {
		t.Fatalf("ticker did not reclaim the orphaned task; status = %s", got.Status)
	}

	m.Shutdown()
	select {
	case <-m.staleWatchdogDone:
	case <-time.After(3 * time.Second):
		t.Fatal("stale watchdog goroutine did not exit on Shutdown")
	}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// panicTestAgent panics on every run: the teammate loop's recover is the
// crash path under test.
type panicTestAgent struct{}

func (panicTestAgent) RunStream(_ context.Context, _ string, _ func(provider.StreamEvent), _ ...string) error {
	panic("boom")
}
