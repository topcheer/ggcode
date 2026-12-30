// task regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package swarm

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/task"
)

// ---- from issue1295_test.go ----

type failingAgent struct {
	mu    sync.Mutex
	calls int
}

func (a *failingAgent) RunStream(_ context.Context, _ string, _ func(provider.StreamEvent), origin ...string) error {
	a.mu.Lock()
	a.calls++
	a.mu.Unlock()

	return errors.New("Post \"https://relay/v1\": EOF")
}

func (a *failingAgent) getCalls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls
}

func TestIssue1295_PoisonTaskParkedAfterRetryCap(t *testing.T) {
	freshTeammateBreaker(t, "tm-1") // the failures below trip tm-1's breaker; do not leak that
	agent := &failingAgent{}
	tm := &Teammate{
		ID:     "tm-1",
		Name:   "worker",
		Status: TeammateIdle,
		Inbox:  make(chan MailMessage, 16),
	}
	team := &Team{
		ID:        "team-1",
		Name:      "test",
		LeaderID:  "leader",
		Teammates: map[string]*Teammate{"tm-1": tm},
		Tasks:     task.NewManager(),
	}

	tk := team.Tasks.Create("poison", "deterministically fails", "", nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tm.ctx = ctx

	mgr := newTestManager()

	mgr.mu.Lock()
	mgr.teams[team.ID] = team
	mgr.mu.Unlock()
	go runTeammateLoop(ctx, tm, team, agent, mgr, nil, 30*time.Minute)

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		got, ok := team.Tasks.Get(tk.ID)
		if ok && got.Status == task.StatusCompleted {
			if got.Metadata["permanent_error"] != "max_retries_exceeded" {
				t.Fatalf("completed without retry cap: metadata=%v", got.Metadata)
			}
			if got.Metadata["retry_attempts"] != "3" {
				t.Fatalf("retry_attempts metadata = %q, want 3", got.Metadata["retry_attempts"])
			}
			if calls := agent.getCalls(); calls != maxTransientTaskRetries {
				t.Fatalf("agent ran %d times, want exactly %d (then parked)", calls, maxTransientTaskRetries)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("poison task never parked; agent calls=%d", agent.getCalls())
}

// ---- from zz_issue2118_test.go ----

func TestIssue2118_PanicRollbackCountsRetries(t *testing.T) {
	team := &Team{
		ID:        "team-2118",
		Name:      "test",
		LeaderID:  "leader",
		Teammates: map[string]*Teammate{},
		Tasks:     task.NewManager(),
	}
	mgr := newTestManager()
	mgr.mu.Lock()
	mgr.teams[team.ID] = team
	mgr.mu.Unlock()

	tk := team.Tasks.Create("poison-panic", "panics", "", nil)

	inProgress := task.StatusInProgress
	if _, err := team.Tasks.Update(tk.ID, task.UpdateOptions{Status: &inProgress}); err != nil {
		t.Fatal(err)
	}
	tm := &Teammate{ID: "tm-1", Name: "worker", ctx: context.Background()}
	tm.mu.Lock()
	tm.CurrentTaskID = tk.ID
	tm.mu.Unlock()

	rollbackClaimedTask(mgr, team, tm)
	got, ok := team.Tasks.Get(tk.ID)
	if !ok {
		t.Fatal("task vanished")
	}
	if got.Status != task.StatusPending {
		t.Fatalf("after first rollback status = %v, want pending", got.Status)
	}
	if got.Metadata["retry_attempts"] != "1" {
		t.Fatalf("retry_attempts = %q, want 1 (panic path must count)", got.Metadata["retry_attempts"])
	}

	pending := task.StatusPending
	if _, err := team.Tasks.Update(tk.ID, task.UpdateOptions{
		ExpectedStatus: &pending,
		Status:         &inProgress,
		Metadata:       map[string]string{"retry_attempts": "2"},
	}); err != nil {
		t.Fatal(err)
	}
	rollbackClaimedTask(mgr, team, tm)
	got, ok = team.Tasks.Get(tk.ID)
	if !ok {
		t.Fatal("task vanished")
	}
	if got.Status != task.StatusCompleted {
		t.Fatalf("cap-exceeded panic rollback must park the task, got status %v", got.Status)
	}
	if got.Metadata["permanent_error"] != "max_retries_exceeded" {
		t.Fatalf("parked task missing permanent_error marker: %v", got.Metadata)
	}
}

func TestIssue2118_RollbackVanishedTaskSafe(t *testing.T) {
	team := &Team{ID: "team-v", Tasks: task.NewManager()}
	mgr := newTestManager()
	mgr.mu.Lock()
	mgr.teams[team.ID] = team
	mgr.mu.Unlock()
	tm := &Teammate{ID: "tm-2", ctx: context.Background()}
	tm.mu.Lock()
	tm.CurrentTaskID = "no-such-task"
	tm.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		rollbackClaimedTask(mgr, team, tm)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("rollback on vanished task hung")
	}
}

// ---- from zz_issue2579_test.go ----

func TestIssue2579_RollbackSparesCompletedTask(t *testing.T) {
	team := &Team{
		ID:        "team-2579",
		Name:      "test",
		LeaderID:  "leader",
		Teammates: map[string]*Teammate{},
		Tasks:     task.NewManager(),
	}
	mgr := newTestManager()
	mgr.mu.Lock()
	mgr.teams[team.ID] = team
	mgr.mu.Unlock()

	tk := team.Tasks.Create("done-task", "already finished", "", nil)
	if _, err := team.Tasks.Update(tk.ID, task.UpdateOptions{Status: strPtr(task.StatusInProgress)}); err != nil {
		t.Fatal(err)
	}
	if _, err := team.Tasks.Update(tk.ID, task.UpdateOptions{Status: strPtr(task.StatusCompleted)}); err != nil {
		t.Fatal(err)
	}

	tm := &Teammate{ID: "tm-1", Name: "worker", ctx: context.Background()}
	tm.mu.Lock()
	tm.CurrentTaskID = tk.ID
	tm.mu.Unlock()

	rollbackClaimedTask(mgr, team, tm)

	got, ok := team.Tasks.Get(tk.ID)
	if !ok {
		t.Fatal("task vanished")
	}
	if got.Status != task.StatusCompleted {
		t.Fatalf("#2579: completed task flipped to %v by stale panic rollback (guard missing?)", got.Status)
	}
	if _, injected := got.Metadata["retry_attempts"]; injected {
		t.Fatalf("#2579: retry_attempts injected into completed task metadata: %v", got.Metadata)
	}
}

func TestIssue2579_ParkingBranchSparesCompletedTask(t *testing.T) {
	team := &Team{
		ID:        "team-2579b",
		Name:      "test",
		LeaderID:  "leader",
		Teammates: map[string]*Teammate{},
		Tasks:     task.NewManager(),
	}
	mgr := newTestManager()
	mgr.mu.Lock()
	mgr.teams[team.ID] = team
	mgr.mu.Unlock()

	tk := team.Tasks.Create("capped-done", "finished with transient retries", "", nil)

	inProgress := task.StatusInProgress
	if _, err := team.Tasks.Update(tk.ID, task.UpdateOptions{ExpectedStatus: strPtr(task.StatusPending), Status: &inProgress}); err != nil {
		t.Fatal(err)
	}
	completed := task.StatusCompleted
	if _, err := team.Tasks.Update(tk.ID, task.UpdateOptions{Metadata: map[string]string{"retry_attempts": "2"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := team.Tasks.Update(tk.ID, task.UpdateOptions{Status: &completed}); err != nil {
		t.Fatal(err)
	}

	tm := &Teammate{ID: "tm-2", Name: "worker", ctx: context.Background()}
	tm.mu.Lock()
	tm.CurrentTaskID = tk.ID
	tm.mu.Unlock()

	rollbackClaimedTask(mgr, team, tm)

	got, ok := team.Tasks.Get(tk.ID)
	if !ok {
		t.Fatal("task vanished")
	}
	if got.Status != task.StatusCompleted {
		t.Fatalf("#2579: completed task flipped to %v by parking branch", got.Status)
	}
	if got.Metadata["error"] == "teammate panicked repeatedly" {
		t.Fatalf("#2579: success task metadata overwritten by panic metadata: %v", got.Metadata)
	}
}

func strPtr(s task.TaskStatus) *task.TaskStatus { return &s }

// ---- from zz_issue4367_test.go ----

// freshTeammateBreaker gives the teammate a clean circuit breaker for the
// duration of the test and drops it again afterwards. The breakers are a
// package global keyed by teammate ID, and most tests share the ID "tm-1",
// so one test's recorded failures must not bar the next test's claims.
func freshTeammateBreaker(t *testing.T, id string) {
	t.Helper()
	prev, ok := teammateBreakers.LoadAndDelete(id)
	t.Cleanup(func() {
		teammateBreakers.Delete(id)
		if ok {
			teammateBreakers.Store(id, prev)
		}
	})
}

func TestIssue4367CurrentTaskIDWrittenBeforePanicableCalls(t *testing.T) {
	src, err := os.ReadFile("idle_runner.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	writeIdx := strings.Index(s, "tm.CurrentTaskID = claimed.ID")
	probeIdx := strings.Index(s, "teammateConsumeProbe(tm.ID)")
	if writeIdx < 0 {
		t.Fatal("CurrentTaskID write to claimed.ID not found in idle_runner.go")
	}
	if probeIdx < 0 {
		t.Fatal("teammateConsumeProbe call not found")
	}
	if writeIdx > probeIdx {
		t.Fatal("#4367 regression: CurrentTaskID write comes AFTER teammateConsumeProbe - the panic-window rollback is dead again")
	}
}

func TestIssue4367RollbackPathRevertsClaimedTask(t *testing.T) {
	mgr := newTestManager()
	snap := mgr.CreateTeam("t4367", "leader")
	defer func() { _ = mgr.DeleteTeam(snap.ID) }()
	mgr.mu.Lock()
	team := mgr.teams[snap.ID]
	mgr.mu.Unlock()

	board, err := mgr.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatal(err)
	}
	created := board.Create("t4367", "d", "", nil)
	inProgress := task.StatusInProgress
	pending := task.StatusPending
	owner := "tm-4367"
	if _, err := board.Update(created.ID, task.UpdateOptions{Status: &inProgress, Owner: &owner}); err != nil {
		t.Fatal(err)
	}
	tm := &Teammate{ID: owner}
	tm.mu.Lock()
	tm.CurrentTaskID = created.ID
	tm.mu.Unlock()
	rollbackClaimedTask(mgr, team, tm)
	got, ok := board.Get(created.ID)
	if !ok || got.Status != pending {
		t.Fatalf("after rollback task must be pending, got %+v ok=%v", got, ok)
	}

	owner2 := "tm2"
	if _, err := board.Update(created.ID, task.UpdateOptions{ExpectedStatus: &pending, Status: &inProgress, Owner: &owner2}); err != nil {
		t.Fatalf("re-claim after rollback failed: %v", err)
	}
}
func TestIssue4367PanicInOnEventAfterClaimRollsBackToPending(t *testing.T) {
	freshTeammateBreaker(t, "tm-1")
	agent := &countingAgent{}
	tm := &Teammate{
		ID:     "tm-1",
		Name:   "worker",
		Status: TeammateIdle,
		Inbox:  make(chan MailMessage, 16),
	}

	taskMgr := task.NewManager()
	team := &Team{
		ID:        "team-1",
		Name:      "test",
		LeaderID:  "leader",
		Teammates: map[string]*Teammate{"tm-1": tm},
		Tasks:     taskMgr,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tm.ctx = ctx

	mgr := newTestManager()
	mgr.mu.Lock()
	mgr.teams["team-1"] = team
	mgr.mu.Unlock()

	onEvent := func(ev Event) {
		panic("onEvent exploded in the #4367 window")
	}

	repanicked := make(chan interface{}, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				repanicked <- r
			}
		}()
		runTeammateLoop(ctx, tm, team, agent, mgr, onEvent, 30*time.Minute)
	}()

	created := taskMgr.Create("probe", "probe description", "", nil)

	select {
	case r := <-repanicked:
		if s, ok := r.(string); !ok || s != "onEvent exploded in the #4367 window" {
			t.Fatalf("unexpected repanic value: %v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("loop did not panic-recover within 5s")
	}

	got, ok := taskMgr.Get(created.ID)
	if !ok {
		t.Fatal("task vanished from board")
	}
	if got.Status != task.StatusPending {
		t.Fatalf("task status = %s, want pending - panic-window rollback failed (#4367)", got.Status)
	}
	if got.Owner != "" {
		t.Fatalf("task owner = %q, want empty after rollback", got.Owner)
	}

	if calls := agent.getCalls(); calls != 0 {
		t.Fatalf("agent was invoked %d times, want 0 (panic must precede execution)", calls)
	}
}
