// agent regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package subagent

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from zz_issue2783_2785_test.go ----

type saSnapshot struct {
	ID     string
	Status Status
	Result string
}

type recorder struct {
	mu     sync.Mutex
	events []saSnapshot
}

func (r *recorder) on(sa *SubAgent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sa.mu.Lock()
	r.events = append(r.events, saSnapshot{ID: sa.ID, Status: sa.Status, Result: sa.Result})
	sa.mu.Unlock()
}

func (r *recorder) snapshot() []saSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]saSnapshot, len(r.events))
	copy(out, r.events)
	return out
}

func TestIssue2783TerminalCompleteNotifies(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	defer m.Shutdown()
	rec := &recorder{}
	m.SetOnUpdate(rec.on)

	ctx := context.Background()
	id := m.Spawn("test", "test", "do something", nil, ctx)
	if _, ok := m.Get(id); !ok {
		t.Fatal("spawn failed")
	}

	if !m.Cancel(id) {
		t.Fatal("cancel failed")
	}
	rec.snapshot()

	m.Complete(id, "full output computed before cancel", nil)

	for _, ev := range rec.snapshot() {
		if ev.ID == id && ev.Result == "full output computed before cancel" {
			return
		}
	}
	t.Fatal("late Complete on terminal branch emitted no onUpdate carrying the backfilled result - UI collectors blind to the cancel-race success (#2783)")
}

func TestIssue2784PerAgentNotifyThrottle(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	defer m.Shutdown()
	rec := &recorder{}
	m.SetOnUpdate(rec.on)

	ctx := context.Background()
	idA := m.Spawn("a", "a", "work", nil, ctx)
	idB := m.Spawn("b", "b", "work", nil, ctx)
	saA, _ := m.Get(idA)
	saB, _ := m.Get(idB)

	m.notifyUpdate(saA)

	m.notifyUpdate(saB)

	sawB := false
	for _, ev := range rec.snapshot() {
		if ev.ID == idB {
			sawB = true
		}
	}
	if !sawB {
		t.Fatal("agent B's notification was suppressed by agent A's recent notification - Manager-level throttle suppresses other agents' terminal events (#2784)")
	}

	n := len(rec.snapshot())
	m.notifyUpdate(saA)
	if got := len(rec.snapshot()); got != n {
		t.Fatalf("same-agent throttle regressed: %d events before repeat, %d after", n, got)
	}
}

func TestIssue2785NeverStartedFailsWithNotification(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	defer m.Shutdown()
	m.inactivityTimeout = 50 * time.Millisecond
	rec := &recorder{}
	m.SetOnUpdate(rec.on)

	ctx := context.Background()
	id := m.Spawn("stuck", "stuck", "never starts", nil, ctx)
	sa, ok := m.Get(id)
	if !ok {
		t.Fatal("spawn failed")
	}

	sa.mu.Lock()
	sa.CreatedAt = time.Now().Add(-200 * time.Millisecond)
	sa.mu.Unlock()

	rec.snapshot()
	m.reapInactiveAgents()

	for _, ev := range rec.snapshot() {
		if ev.ID == id && ev.Status == StatusFailed {
			return
		}
	}
	t.Fatal("never-started watchdog failure emitted no notification - upper layers blind to the failure (#2785)")
}

// ---- from zz_issue5002_test.go ----

// #5002 gap 2: sub-agent runs must enable an early pre-compact trigger on the
// constructed agent so single long-task sessions compact proactively (~70% of
// the metadata-derived window) instead of relying on the reactive overflow
// path. subagent.Run is the choke point for every spawn face (spawn_agent,
// skill, trial_fork, named agents).

type earlyCompactProbeRunner struct {
	setRatio  func(float64)
	runStream func(ctx context.Context, prompt string, onEvent func(provider.StreamEvent), origin ...string) error
}

func (r *earlyCompactProbeRunner) SetEarlyCompactRatio(ratio float64) {
	if r.setRatio != nil {
		r.setRatio(ratio)
	}
}

func (r *earlyCompactProbeRunner) RunStream(ctx context.Context, prompt string, onEvent func(provider.StreamEvent), origin ...string) error {
	if r.runStream != nil {
		return r.runStream(ctx, prompt, onEvent, origin...)
	}
	onEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "done"})
	return nil
}

func TestIssue5002SubAgentRunEnablesEarlyCompact(t *testing.T) {
	mgr := NewManager(config.SubAgentConfig{MaxConcurrent: 1, Timeout: 5 * time.Second})
	id := mgr.Spawn("probe", "task", "task", nil, context.Background())

	var gotRatio float64
	var ratioSet bool
	runner := &earlyCompactProbeRunner{
		setRatio: func(r float64) {
			gotRatio = r
			ratioSet = true
		},
	}
	Run(context.Background(), RunnerConfig{
		Task:       "task",
		Manager:    mgr,
		SubAgentID: id,
		AgentFactory: func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) AgentRunner {
			return runner
		},
	})

	if !ratioSet {
		t.Fatal("subagent.Run must enable the early compact trigger on the constructed agent (SetEarlyCompactRatio never called)")
	}
	if gotRatio != subagentEarlyCompactRatio {
		t.Fatalf("early compact ratio: got %v want %v", gotRatio, subagentEarlyCompactRatio)
	}
	if subagentEarlyCompactRatio != 0.70 {
		t.Fatalf("subagentEarlyCompactRatio constant must be 0.70 per #5002, got %v", subagentEarlyCompactRatio)
	}
}

// Agents whose type does not expose the optional interface (or whose context
// manager is nil) must still run: the early trigger is best-effort.
func TestIssue5002SubAgentRunToleratesUnawareAgent(t *testing.T) {
	mgr := NewManager(config.SubAgentConfig{MaxConcurrent: 1, Timeout: 5 * time.Second})
	id := mgr.Spawn("probe", "task", "task", nil, context.Background())

	ran := false
	bare := &earlyCompactProbeRunner{
		runStream: func(ctx context.Context, prompt string, onEvent func(provider.StreamEvent), origin ...string) error {
			ran = true
			return nil
		},
	}
	// Wrap so the outer type implements nothing extra.
	opaque := struct{ AgentRunner }{bare}
	Run(context.Background(), RunnerConfig{
		Task:       "task",
		Manager:    mgr,
		SubAgentID: id,
		AgentFactory: func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) AgentRunner {
			return opaque
		},
	})
	if !ran {
		t.Fatal("unaware agent must still run to completion")
	}
}
