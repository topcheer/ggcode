// teammate regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package swarm

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/task"
)

// ---- from zz_board_persist_restart_test.go ----

// Regression (field report 2026-11-23: "teammate re-picks finished tasks
// after restart"). The teammate idle loop mutates the board with plain
// tm.Update (claim -> in_progress, then completed) and never calls
// EmitBoardUpdated, which used to be the ONLY persistence trigger. So
// board.json on disk stayed at the creation snapshot (all pending) and the
// next RestoreTeam re-claimed and re-ran finished work.
//
// Reproduce at the board layer with the exact idle-loop call shape, then
// restore on a fresh Manager and assert the task is still completed.
func TestBoardPersist_TeammateCompletionSurvivesRestart(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	m1 := zz4781Manager(t)
	team := m1.CreateTeam("persist-team", "leader-1")
	tmA, err := m1.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatal(err)
	}
	created := tmA.Create("finished work", "desc", "", nil)

	// Idle-loop claim + complete: plain Update, no EmitBoardUpdated, no
	// tool-layer involvement - exactly idle_runner.go:303 / :417.
	inProgress := task.StatusInProgress
	owner := "tm-1"
	if _, err := tmA.Update(created.ID, task.UpdateOptions{Status: &inProgress, Owner: &owner}); err != nil {
		t.Fatalf("claim: %v", err)
	}
	completed := task.StatusCompleted
	if _, err := tmA.Update(created.ID, task.UpdateOptions{Status: &completed}); err != nil {
		t.Fatalf("complete: %v", err)
	}

	// Restart: a fresh Manager restores the same (same-session) board.
	m2 := zz4781Manager(t)
	if _, err := m2.RestoreTeam(team.ID); err != nil {
		t.Fatalf("restore: %v", err)
	}
	tmB, err := m2.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := tmB.Get(created.ID)
	if !ok {
		t.Fatal("task missing after restore")
	}
	if got.Status != task.StatusCompleted {
		t.Fatalf("finished task must stay completed across restart, got %q (it would be re-claimed and re-run)", got.Status)
	}
}

// The counter-case that must keep working: a task that was genuinely mid-flight
// when the process died is still rolled back to pending on restore so the work
// resumes instead of leaking in_progress forever.
func TestBoardPersist_InterruptedTaskStillRollsBack(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	m1 := zz4781Manager(t)
	team := m1.CreateTeam("rollback-team", "leader-1")
	tmA, err := m1.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatal(err)
	}
	created := tmA.Create("interrupted work", "desc", "", nil)
	inProgress := task.StatusInProgress
	owner := "tm-1"
	if _, err := tmA.Update(created.ID, task.UpdateOptions{Status: &inProgress, Owner: &owner}); err != nil {
		t.Fatalf("claim: %v", err)
	}

	m2 := zz4781Manager(t)
	if _, err := m2.RestoreTeam(team.ID); err != nil {
		t.Fatalf("restore: %v", err)
	}
	tmB, err := m2.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := tmB.Get(created.ID)
	if got.Status != task.StatusPending {
		t.Fatalf("interrupted task must roll back to pending on restore, got %q", got.Status)
	}
}

// ---- from zz_cancelall_timeout_test.go ----

func TestCancelAllPerTeammateTimeoutBudget(t *testing.T) {
	doneChs := make([]chan struct{}, 0, 3)
	stuck := make(chan struct{})
	readyBefore := make(chan struct{})
	readyAfter := make(chan struct{})
	close(readyBefore)
	close(readyAfter)

	const window = 50 * time.Millisecond

	timedOut := false
	consumed := 0
	for _, ch := range append(doneChs, readyBefore, stuck, readyAfter) {
		if timedOut {
			select {
			case <-ch:
				consumed++
			default:
			}
			continue
		}
		timer := time.NewTimer(window)
		select {
		case <-ch:
			consumed++
		case <-timer.C:
			timedOut = true
		}
		timer.Stop()
	}

	if !timedOut {
		t.Fatalf("stuck channel must trip the timeout")
	}

	if consumed != 2 {
		t.Fatalf("healthy channels must be consumed even around a stuck one, consumed=%d", consumed)
	}
}

func TestCancelAllHealthyChannelsNeverTimeOut(t *testing.T) {

	chs := []chan struct{}{make(chan struct{}), make(chan struct{}), make(chan struct{})}
	for _, ch := range chs {
		close(ch)
	}
	timedOut := false
	consumed := 0
	for _, ch := range chs {
		if timedOut {
			select {
			case <-ch:
				consumed++
			default:
			}
			continue
		}
		timer := time.NewTimer(swarmCancelTimeout)
		select {
		case <-ch:
			consumed++
		case <-timer.C:
			timedOut = true
		}
		timer.Stop()
	}
	if timedOut || consumed != len(chs) {
		t.Fatalf("healthy list: timedOut=%v consumed=%d want false/%d", timedOut, consumed, len(chs))
	}
}

// ---- from zz_issue2787_test.go ----

func TestIssue2787_ResultSurvivesShutdownTeammate(t *testing.T) {
	m := NewManager(config.SwarmConfig{}, "sess-t", nil, nil, nil)
	team := m.CreateTeam("team-2787", "leader-1")
	tm, err := m.SpawnTeammate(team.ID, "worker-1", "", nil)
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	time.Sleep(50 * time.Millisecond)

	m.mu.Lock()
	m.results[tm.ID] = "final output"
	m.mu.Unlock()

	if err := m.ShutdownTeammate(team.ID, tm.ID); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	r, ok := m.GetTeammateResult(team.ID, tm.ID)
	if !ok || r != "final output" {
		t.Fatalf("#2787: stored result must survive ShutdownTeammate (the #1814 order), got (%q, %v)", r, ok)
	}
}

func TestIssue2787_UncollectedPeerSurvivesUnrelatedShutdown(t *testing.T) {
	m := NewManager(config.SwarmConfig{}, "sess-t", nil, nil, nil)
	team := m.CreateTeam("team-2787-peer", "leader-1")

	tmA, err := m.SpawnTeammate(team.ID, "worker-a", "", nil)
	if err != nil {
		t.Fatalf("spawn A: %v", err)
	}
	m.mu.Lock()
	m.results[tmA.ID] = "A output"
	m.mu.Unlock()
	if err := m.ShutdownTeammate(team.ID, tmA.ID); err != nil {
		t.Fatalf("shutdown A: %v", err)
	}

	tmB, err := m.SpawnTeammate(team.ID, "worker-b", "", nil)
	if err != nil {
		t.Fatalf("spawn B: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	m.mu.Lock()
	m.results[tmB.ID] = "B output"
	m.mu.Unlock()
	if err := m.ShutdownTeammate(team.ID, tmB.ID); err != nil {
		t.Fatalf("shutdown B: %v", err)
	}

	r, ok := m.GetTeammateResult(team.ID, tmA.ID)
	if !ok || r != "A output" {
		t.Fatalf("#2787: uncollected peer result must survive an unrelated shutdown, got (%q, %v)", r, ok)
	}
}

func TestIssue2787_ResultsFIFOBound(t *testing.T) {
	m := NewManager(config.SwarmConfig{}, "sess-t", nil, nil, nil)
	m.mu.Lock()
	for i := 0; i < maxStoredResults+10; i++ {
		m.storeResultLocked(fmt.Sprintf("tm-%03d", i), fmt.Sprintf("r%d", i))
	}
	got := len(m.results)
	newest := fmt.Sprintf("tm-%03d", maxStoredResults+9)
	_, okNew := m.results[newest]
	_, okOld := m.results["tm-000"]
	m.mu.Unlock()

	if got != maxStoredResults {
		t.Fatalf("#2787: FIFO bound must cap the store at %d entries, got %d", maxStoredResults, got)
	}
	if !okNew {
		t.Fatalf("#2787: newest entry %s must survive the bound", newest)
	}
	if okOld {
		t.Fatal("#2787: oldest entry tm-000 must be evicted by the FIFO bound")
	}
}

func TestIssue2787_ResultsUpdateKeepsFIFOPosition(t *testing.T) {
	m := NewManager(config.SwarmConfig{}, "sess-t", nil, nil, nil)
	m.mu.Lock()
	m.storeResultLocked("tm-a", "first")
	m.storeResultLocked("tm-b", "b1")
	m.storeResultLocked("tm-a", "second")
	stored, okA := m.results["tm-a"]
	n := len(m.results)
	orderLen := len(m.resultsOrder)
	m.mu.Unlock()

	if !okA || stored != "second" {
		t.Fatalf("#2787: re-store must update the value, got (%q, %v)", stored, okA)
	}
	if n != 2 || orderLen != 2 {
		t.Fatalf("#2787: re-store must not add FIFO positions: map=%d order=%d", n, orderLen)
	}
}

func TestIssue2787_DeleteTeamStillReclaims(t *testing.T) {
	m := NewManager(config.SwarmConfig{}, "sess-t", nil, nil, nil)
	team := m.CreateTeam("team-2787-del", "leader-1")
	tm, err := m.SpawnTeammate(team.ID, "worker-del", "", nil)
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	m.mu.Lock()
	m.storeResultLocked(tm.ID, "out")
	m.mu.Unlock()

	if err := m.DeleteTeam(team.ID); err != nil {
		t.Fatalf("delete team: %v", err)
	}
	if r, ok := m.GetTeammateResult(team.ID, tm.ID); ok || r != "" {
		t.Fatalf("#2787: DeleteTeam must reclaim the stored result entry, got (%q, %v)", r, ok)
	}
}

// ---- from zz_issue2788_test.go ----

func TestIssue2788_CancelledTeammateRejectsDelivery(t *testing.T) {
	m := NewManager(config.SwarmConfig{}, "sess-t", nil, nil, nil)
	team := m.CreateTeam("team-2788", "leader-1")
	tm, err := m.SpawnTeammate(team.ID, "worker-1", "", nil)
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	time.Sleep(50 * time.Millisecond)

	m.mu.Lock()
	t0 := m.teams[team.ID]
	m.mu.Unlock()
	t0.mu.RLock()
	tmLive := t0.Teammates[tm.ID]
	t0.mu.RUnlock()
	tmLive.mu.Lock()
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	tmLive.ctx = cancelledCtx
	tmLive.Status = TeammateShuttingDown
	tmLive.mu.Unlock()

	err = m.SendToTeammate(team.ID, tm.ID, MailMessage{Content: "work", Type: "task"})
	if err == nil {
		t.Fatal("#2788: delivery to a cancelled/shutting-down teammate must fail - the runner has exited, the message would be silently lost while SendToTeammate reports success")
	}

	tmLive.mu.Lock()
	inboxLen := len(tmLive.Inbox)
	tmLive.mu.Unlock()
	if inboxLen != 0 {
		t.Fatalf("#2788: message landed in dead inbox (len=%d)", inboxLen)
	}
}

func TestIssue2788_LiveTeammateStillReceives(t *testing.T) {
	m := NewManager(config.SwarmConfig{}, "sess-t", nil, nil, nil)
	team := m.CreateTeam("team-2788b", "leader-1")
	tm, err := m.SpawnTeammate(team.ID, "worker-2", "", nil)
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	time.Sleep(50 * time.Millisecond)

	if err := m.SendToTeammate(team.ID, tm.ID, MailMessage{Content: "ping", Type: "task"}); err != nil {
		t.Fatalf("live teammate delivery must keep working, got: %v", err)
	}
}

func TestIssue2788_ErrorPathsPreserved(t *testing.T) {
	m := NewManager(config.SwarmConfig{}, "sess-t", nil, nil, nil)
	team := m.CreateTeam("team-2788c", "leader-1")
	tm, err := m.SpawnTeammate(team.ID, "worker-3", "", nil)
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	time.Sleep(50 * time.Millisecond)

	if err := m.SendToTeammate("no-such-team", tm.ID, MailMessage{}); err == nil {
		t.Fatal("missing team must error")
	}
	if err := m.SendToTeammate(team.ID, "no-such-teammate", MailMessage{}); err == nil {
		t.Fatal("missing teammate must error")
	}
}

// ---- from zz_issue3104_test.go ----

func injectTeammate(m *Manager, teamID string, tm *Teammate) {
	m.mu.Lock()
	team := m.teams[teamID]
	m.mu.Unlock()
	team.mu.Lock()
	team.Teammates[tm.ID] = tm
	team.mu.Unlock()
}

func TestIssue3104BroadcastSkipsShuttingDownTeammate(t *testing.T) {
	m := NewManager(config.SwarmConfig{}, "sess-t", nil, nil, nil)
	team := m.CreateTeam("t3104a", "leader-1")
	healthy := &Teammate{ID: "tm-ok", Name: "ok", Status: TeammateIdle, Inbox: make(chan MailMessage, 4)}
	dying := &Teammate{ID: "tm-dying", Name: "dying", Status: TeammateShuttingDown, Inbox: make(chan MailMessage, 4)}
	injectTeammate(m, team.ID, healthy)
	injectTeammate(m, team.ID, dying)

	sent := m.BroadcastToTeam(team.ID, MailMessage{})
	if len(sent) != 1 || sent[0] != "tm-ok" {
		t.Fatalf("sent = %v, want [tm-ok] only", sent)
	}
	select {
	case <-dying.Inbox:
		t.Fatal("#3104: shutting-down teammate received a broadcast message")
	default:
	}
	select {
	case <-healthy.Inbox:
	default:
		t.Fatal("healthy teammate did not receive the broadcast")
	}
}

func TestIssue3104BroadcastSkipsCancelledCtxTeammate(t *testing.T) {

	m := NewManager(config.SwarmConfig{}, "sess-t", nil, nil, nil)
	team := m.CreateTeam("t3104b", "leader-1")
	ctx, cancel := context.WithCancel(context.Background())
	zombie := &Teammate{ID: "tm-zombie", Name: "zombie", Status: TeammateWorking, Inbox: make(chan MailMessage, 4)}
	live := &Teammate{ID: "tm-live", Name: "live", Status: TeammateWorking, Inbox: make(chan MailMessage, 4)}
	zombie.mu.Lock()
	zombie.ctx = ctx
	zombie.mu.Unlock()
	injectTeammate(m, team.ID, zombie)
	injectTeammate(m, team.ID, live)
	cancel()

	sent := m.BroadcastToTeam(team.ID, MailMessage{})
	if len(sent) != 1 || sent[0] != "tm-live" {
		t.Fatalf("sent = %v, want [tm-live] only", sent)
	}
	select {
	case <-zombie.Inbox:
		t.Fatal("#3104: ctx-cancelled teammate received a broadcast message")
	default:
	}
}

func TestIssue3104BroadcastStillDeliversToWorkingAndIdle(t *testing.T) {
	m := NewManager(config.SwarmConfig{}, "sess-t", nil, nil, nil)
	team := m.CreateTeam("t3104c", "leader-1")
	idle := &Teammate{ID: "tm-idle", Name: "i", Status: TeammateIdle, Inbox: make(chan MailMessage, 4)}
	working := &Teammate{ID: "tm-work", Name: "w", Status: TeammateWorking, Inbox: make(chan MailMessage, 4)}
	offline := &Teammate{ID: "tm-off", Name: "o", Status: TeammateShuttingDown, Inbox: make(chan MailMessage, 4)}
	injectTeammate(m, team.ID, idle)
	injectTeammate(m, team.ID, working)
	injectTeammate(m, team.ID, offline)

	sent := m.BroadcastToTeam(team.ID, MailMessage{})
	got := map[string]bool{}
	for _, id := range sent {
		got[id] = true
	}
	if len(sent) != 2 || !got["tm-idle"] || !got["tm-work"] {
		t.Fatalf("sent = %v, want exactly [tm-idle tm-work]", sent)
	}
}

// ---- from zz_issue5464_test.go ----

// policyAwareRunner records whether SetPermissionPolicy was called (#5464).
type policyAwareRunner struct {
	mu       sync.Mutex
	pol      permission.PermissionPolicy
	gotPolis bool
}

func (r *policyAwareRunner) RunStream(ctx context.Context, prompt string, onEvent func(provider.StreamEvent), origin ...string) error {
	return nil
}

func (r *policyAwareRunner) SetPermissionPolicy(p permission.PermissionPolicy) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pol = p
	r.gotPolis = true
}

type bareRunner struct{}

func (r *bareRunner) RunStream(ctx context.Context, prompt string, onEvent func(provider.StreamEvent), origin ...string) error {
	return nil
}

type stubPolicy struct{ permission.PermissionPolicy }

func TestSpawnTeammateWiresPermissionPolicy(t *testing.T) {
	runner := &policyAwareRunner{}
	m := NewManager(config.SwarmConfig{MaxTeammatesPerTeam: 4},
		"sess-t", nil, func(prov provider.Provider, tools interface{}, sp string, mt int) AgentRunner {
			return runner
		}, nil)
	m.SetPermissionPolicyGetter(func() permission.PermissionPolicy {
		return stubPolicy{}
	})

	team := m.CreateTeam("t1", "leader")

	snap, err := m.SpawnTeammate(team.ID, "w1", "", nil)
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	if snap.ID == "" {
		t.Fatal("empty teammate id")
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if !runner.gotPolis {
		t.Fatal("policy getter wired but SetPermissionPolicy not called on teammate agent")
	}
	if runner.pol == nil {
		t.Fatal("nil policy applied")
	}
}

func TestSpawnTeammateNoGetterLeavesRunnerUntouched(t *testing.T) {
	runner := &policyAwareRunner{}
	m := NewManager(config.SwarmConfig{MaxTeammatesPerTeam: 4},
		"sess-t", nil, func(prov provider.Provider, tools interface{}, sp string, mt int) AgentRunner {
			return runner
		}, nil)

	team := m.CreateTeam("t1", "leader")

	if _, err := m.SpawnTeammate(team.ID, "w1", "", nil); err != nil {
		t.Fatalf("spawn: %v", err)
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if runner.gotPolis {
		t.Fatal("no policy getter wired but SetPermissionPolicy was called")
	}
}

func TestSpawnTeammateBareRunnerNoPanic(t *testing.T) {
	m := NewManager(config.SwarmConfig{MaxTeammatesPerTeam: 4},
		"sess-t", nil, func(prov provider.Provider, tools interface{}, sp string, mt int) AgentRunner {
			return &bareRunner{}
		}, nil)
	m.SetPermissionPolicyGetter(func() permission.PermissionPolicy {
		return stubPolicy{}
	})
	team := m.CreateTeam("t1", "leader")

	if _, err := m.SpawnTeammate(team.ID, "w1", "", nil); err != nil {
		t.Fatalf("spawn: %v", err)
	}
}
