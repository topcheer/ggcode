// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package subagent

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from zz_issue2119_test.go ----

func TestIssue2119_SpawnAfterShutdownRejected(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	m.Shutdown()

	id := m.Spawn("late", "task", "", nil, context.Background())
	sa, ok := m.Get(id)
	if !ok {
		t.Fatal("spawn entry missing")
	}
	if sa.Status != StatusFailed {
		t.Fatalf("post-shutdown Spawn status = %v, want StatusFailed (was Pending forever, probe C)", sa.Status)
	}
	if sa.Error == nil {
		t.Fatal("post-shutdown Spawn must carry an error")
	}

	sa.mu.Lock()
	doneCh := sa.done
	sa.mu.Unlock()
	select {
	case <-doneCh:
	default:
		t.Fatal("rejected entry's done channel must be closed (waiters would block forever, probe C)")
	}
}

func TestIssue2119_StalePendingReclaimed(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	defer m.Shutdown()

	m.inactivityTimeout = 10 * time.Millisecond

	id := m.Spawn("ghost", "never run", "", nil, context.Background())
	if _, ok := m.Get(id); !ok {
		t.Fatal("spawn failed")
	}
	time.Sleep(60 * time.Millisecond)
	m.reapInactiveAgents()

	sa, ok := m.Get(id)
	if !ok {
		t.Fatal("entry vanished entirely (should fail visibly, not disappear)")
	}
	if sa.Status != StatusFailed {
		t.Fatalf("stale pending entry status = %v, want StatusFailed (slot leak, probe A/B)", sa.Status)
	}
	if sa.Error == nil || sa.Error.Error() == "" {
		t.Fatal("reclaimed entry must carry a diagnostic error")
	}

	for i := 0; i < m.maxConcurrent; i++ {
		nid := m.Spawn("filler", "x", "", nil, context.Background())
		if s, ok := m.Get(nid); !ok || s.Status == StatusFailed {
			t.Fatalf("slot not reclaimed: filler spawn %d rejected", i)
		}
	}
}

// ---- from zz_issue4362_test.go ----

func TestIssue4362LoadRefreshesDirMtime(t *testing.T) {
	dir := t.TempDir()
	store := &TemplateStore{dir: dir}

	tmpl := NamedAgentTemplate{Name: "reviewer", Description: "d", SystemPrompt: "p"}
	if err := store.Save(tmpl); err != nil {
		t.Fatal(err)
	}

	old := time.Now().Add(-120 * 24 * time.Hour)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}

	if _, err := store.Load("reviewer"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.ModTime().Before(time.Now().Add(-time.Hour)) {
		t.Fatal("#4362 regression: Load did not refresh the store dir mtime - read-only templates remain sweep-vulnerable")
	}

	if _, err := store.Load("reviewer"); err != nil {
		t.Fatalf("second Load after touch failed: %v", err)
	}
}

// ---- from zz_issue5013_test.go ----

// Issue #5013: sub-agent tool-call loops ran unbounded (173+ reads before
// manual cancel) because the runner hardcoded the AgentFactory maxTurns
// argument to 0 (= unbounded). RunnerConfig.MaxToolCalls must reach the
// factory so a looping sub-agent is killed with a partial result, AND - the
// call-semantics completion - a nonzero budget must also be wired through
// the agent's SetToolCallBudget so the exec layer counts actual tool
// invocations (parallel batching lets one LLM turn issue many calls; sa-18
// ran 248 calls under an explicit 12-call task budget without ever hitting
// the turn cap).

type issue5013Runner struct{}

func (r *issue5013Runner) RunStream(ctx context.Context, prompt string, onEvent func(provider.StreamEvent), origin ...string) error {
	onEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "done"})
	onEvent(provider.StreamEvent{Type: provider.StreamEventDone})
	return nil
}

func TestIssue5013MaxToolCallsReachesFactory(t *testing.T) {
	captured := []int{}
	mgr := NewManager(config.SubAgentConfig{MaxConcurrent: 1, Timeout: time.Second})
	id := mgr.Spawn("worker", "task", "task", nil, context.Background())

	Run(context.Background(), RunnerConfig{
		Task:       "task",
		Manager:    mgr,
		SubAgentID: id,
		AgentFactory: func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) AgentRunner {
			captured = append(captured, maxTurns)
			return &issue5013Runner{}
		},
		MaxToolCalls: 42,
	})

	if len(captured) != 1 {
		t.Fatalf("AgentFactory called %d times, want 1", len(captured))
	}
	if captured[0] != 42 {
		t.Fatalf("AgentFactory maxTurns = %d, want 42 (MaxToolCalls passthrough, #5013)", captured[0])
	}
}

// issue5013BudgetProbe captures the SetToolCallBudget wiring the runner is
// expected to perform for nonzero budgets.
type issue5013BudgetProbe struct {
	issue5013Runner
	budgets []int
}

func (p *issue5013BudgetProbe) SetToolCallBudget(budget int) {
	p.budgets = append(p.budgets, budget)
}

func TestIssue5013MaxToolCallsWiresPerCallBudget(t *testing.T) {
	// The tool layer no longer maps an omitted/<=0 budget to a default
	// (spawns are unbounded unless max_tool_calls is given). The direct-Run
	// contract that still holds is the wiring one: N>0 must reach BOTH gates
	// (turns + per-call budget).
	probe := &issue5013BudgetProbe{}
	mgr := NewManager(config.SubAgentConfig{MaxConcurrent: 1, Timeout: time.Second})
	id := mgr.Spawn("worker", "task", "task", nil, context.Background())

	Run(context.Background(), RunnerConfig{
		Task:       "task",
		Manager:    mgr,
		SubAgentID: id,
		AgentFactory: func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) AgentRunner {
			if maxTurns != 12 {
				t.Fatalf("AgentFactory maxTurns = %d, want 12", maxTurns)
			}
			return probe
		},
		MaxToolCalls: 12,
	})

	if len(probe.budgets) != 1 || probe.budgets[0] != 12 {
		t.Fatalf("SetToolCallBudget calls = %v, want [12] (exec-layer per-call gate, #5013 call semantics)", probe.budgets)
	}
}

func TestIssue5013ZeroMaxToolCallsLeavesBudgetUnset(t *testing.T) {
	// Legacy RunnerConfig.MaxToolCalls=0 keeps the turn-derived default:
	// the per-call gate must NOT be armed (a 0-call budget would kill the
	// run on its first tool call - check() would see totalCalls >= budget
	// with budget 0... budget<=0 means unlimited inside toolCallBudget,
	// but SetBudget(0) would still override the derived default with 0,
	// which effectiveBudget() maps to defaultBudget; arming it would be
	// dead state at best, so the contract is "not called").
	probe := &issue5013BudgetProbe{}
	mgr := NewManager(config.SubAgentConfig{MaxConcurrent: 1, Timeout: time.Second})
	id := mgr.Spawn("worker", "task", "task", nil, context.Background())

	Run(context.Background(), RunnerConfig{
		Task:       "task",
		Manager:    mgr,
		SubAgentID: id,
		AgentFactory: func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) AgentRunner {
			return probe
		},
	})

	if len(probe.budgets) != 0 {
		t.Fatalf("SetToolCallBudget calls = %v, want none for MaxToolCalls=0 (turn-derived default preserved)", probe.budgets)
	}
}

func TestIssue5013ToolWithoutBudgetSetterStillRuns(t *testing.T) {
	// The interface assertion must be optional: factories returning agents
	// without SetToolCallBudget (test doubles, future runner types) still
	// run to completion under the turn gate alone.
	mgr := NewManager(config.SubAgentConfig{MaxConcurrent: 1, Timeout: time.Second})
	id := mgr.Spawn("worker", "task", "task", nil, context.Background())

	Run(context.Background(), RunnerConfig{
		Task:       "task",
		Manager:    mgr,
		SubAgentID: id,
		AgentFactory: func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) AgentRunner {
			return &issue5013Runner{}
		},
		MaxToolCalls: 12,
	})

	sa, ok := mgr.Get(id)
	if !ok {
		t.Fatal("sub-agent record missing after Run")
	}
	if sa.Error != nil {
		t.Fatalf("run error = %v, want clean completion", sa.Error)
	}
}

// ---- from zz_issue5700_test.go ----

// #5700: a child entering idle delivers exactly one report; consecutive
// terminal transitions (double-Complete, Complete-after-Cancel) must never
// double-enqueue, and the dequeue side is consume-once.
func TestIssue5700DoubleReportSingleDequeue(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	defer m.Shutdown()
	id := m.Spawn("worker", "task", "task", nil, context.Background())

	m.Complete(id, "", nil)
	m.Complete(id, "late result", nil)
	m.Cancel(id)

	reports := m.DrainIdleReports()
	if len(reports) != 1 {
		t.Fatalf("want exactly 1 idle report after double-Complete + Cancel, got %d", len(reports))
	}
	if reports[0].Summary != "late result" {
		t.Fatalf("backfill must refresh the queued summary, got %q", reports[0].Summary)
	}
	if reports[0].Status != StatusCompleted {
		t.Fatalf("first terminal transition wins, want completed, got %s", reports[0].Status)
	}
	if again := m.DrainIdleReports(); len(again) != 0 {
		t.Fatalf("consume-once broken: second drain returned %d", len(again))
	}
	select {
	case <-m.IdleWakeCh():
		t.Fatal("wake edge must be consumed by the drain")
	default:
	}
}

func TestIssue5700CancelEnqueuesReport(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	defer m.Shutdown()
	id := m.Spawn("worker", "task", "task", nil, context.Background())

	if !m.Cancel(id) {
		t.Fatal("Cancel must succeed on a pending agent")
	}
	reports := m.DrainIdleReports()
	if len(reports) != 1 || reports[0].Status != StatusCancelled {
		t.Fatalf("cancel transition must enqueue one cancelled report, got %+v", reports)
	}
}

// #5700 cancel-silence: explicit parent cancel drops pending reports and
// disarms the queue; the next user-initiated submission re-arms it.
func TestIssue5700CancelSilenceDropsPendingAndDisarms(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	defer m.Shutdown()
	id1 := m.Spawn("a", "task", "task", nil, context.Background())
	m.Complete(id1, "done", nil)

	m.SilenceIdleReports()

	if reports := m.DrainIdleReports(); len(reports) != 0 {
		t.Fatalf("silence must drop pending reports, got %d", len(reports))
	}
	select {
	case <-m.IdleWakeCh():
		t.Fatal("silence must clear the wake edge")
	default:
	}

	id2 := m.Spawn("b", "task", "task", nil, context.Background())
	m.Complete(id2, "done-b", nil)
	if pending, _ := m.IdleReportStats(); pending != 0 {
		t.Fatalf("silenced queue must not accept new reports, pending=%d", pending)
	}

	m.ArmIdleReports()
	id3 := m.Spawn("c", "task", "task", nil, context.Background())
	m.Complete(id3, "done-c", nil)
	if pending, _ := m.IdleReportStats(); pending != 1 {
		t.Fatalf("armed queue must accept new reports, pending=%d", pending)
	}
}

// #5700 multi-child backpressure: the queue is bounded; overflow drops the
// newest report and counts it instead of blocking or growing unbounded.
func TestIssue5700QueueBoundDropsNewestWithCounter(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	defer m.Shutdown()

	total := maxIdleReports + 2
	for i := 0; i < total; i++ {
		id := m.Spawn("w", "task", "task", nil, context.Background())
		m.Complete(id, "r", nil)
	}
	pending, dropped := m.IdleReportStats()
	if pending != maxIdleReports {
		t.Fatalf("queue must hold at most %d reports, got %d", maxIdleReports, pending)
	}
	if dropped != total-maxIdleReports {
		t.Fatalf("overflow must count drops, want %d, got %d", total-maxIdleReports, dropped)
	}
	if reports := m.DrainIdleReports(); len(reports) != maxIdleReports {
		t.Fatalf("drain must return the bounded batch, got %d", len(reports))
	}
}

// #5700 finished-parent silence: only reports arriving after the cutoff
// wake the idle parent; older reports stay queued for the next run's
// in-run delivery (mid-turn enqueue not lost, not self-waking).
func TestIssue5700DrainSinceSplitsFreshAndStale(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	defer m.Shutdown()

	id1 := m.Spawn("stale", "task", "task", nil, context.Background())
	m.Complete(id1, "old", nil)
	cutoff := time.Now()
	id2 := m.Spawn("fresh", "task", "task", nil, context.Background())
	m.Complete(id2, "new", nil)

	fresh := m.DrainIdleReportsSince(cutoff)
	if len(fresh) != 1 || fresh[0].ID != id2 {
		t.Fatalf("drain-since must consume only fresh reports, got %+v", fresh)
	}
	pending, _ := m.IdleReportStats()
	if pending != 1 {
		t.Fatalf("stale report must stay queued for in-run delivery, pending=%d", pending)
	}
	kept := m.DrainIdleReports()
	if len(kept) != 1 || kept[0].ID != id1 {
		t.Fatalf("stale report must survive the fresh split, got %+v", kept)
	}
}

func TestIssue5700ConsumeIdleWakeKeepsQueue(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	defer m.Shutdown()
	id := m.Spawn("w", "task", "task", nil, context.Background())
	m.Complete(id, "done", nil)

	m.ConsumeIdleWake()

	select {
	case <-m.IdleWakeCh():
		t.Fatal("wake edge must be consumed")
	default:
	}
	if reports := m.DrainIdleReports(); len(reports) != 1 {
		t.Fatalf("consuming the wake edge must not drop queued reports, got %d", len(reports))
	}
}

// #5700: spawn rejections are terminal transitions too - the parent must
// learn its spawn bounced without polling.
func TestIssue5700SpawnRejectionEnqueuesReport(t *testing.T) {
	m := NewManager(config.SubAgentConfig{MaxConcurrent: 1})
	defer m.Shutdown()
	m.Spawn("first", "task", "task", nil, context.Background())
	rejected := m.Spawn("second", "task", "task", nil, context.Background())

	if !IsSyntheticID(rejected) {
		t.Fatalf("second spawn over the concurrent limit must be rejected, got id %q", rejected)
	}
	reports := m.DrainIdleReports()
	if len(reports) != 1 || reports[0].ID != rejected || reports[0].Status != StatusFailed {
		t.Fatalf("spawn rejection must enqueue one failed report, got %+v", reports)
	}
	if !strings.Contains(reports[0].Summary, "concurrent sub-agent limit") {
		t.Fatalf("rejection report must carry the reason, got %q", reports[0].Summary)
	}
}

// #5700 summary bound: queued reports carry a bounded summary, not the
// full (possibly 100KB) result.
func TestIssue5700SummaryBounded(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	defer m.Shutdown()
	id := m.Spawn("w", "task", "task", nil, context.Background())

	big := strings.Repeat("x", idleReportSummaryRunes*4)
	m.Complete(id, big, nil)

	reports := m.DrainIdleReports()
	if len(reports) != 1 {
		t.Fatalf("want 1 report, got %d", len(reports))
	}
	if got := len([]rune(reports[0].Summary)); got > idleReportSummaryRunes+20 {
		t.Fatalf("summary must be bounded to ~%d runes, got %d", idleReportSummaryRunes, got)
	}
}
