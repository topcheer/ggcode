package agent

import (
	"runtime"
	"testing"
	"time"
	"weak"
)

// newBudgetAgent builds an Agent, arms every session-budget registry on it
// and returns only a weak handle, so the caller holds no strong reference.
func newBudgetAgent() weak.Pointer[Agent] {
	a := &Agent{}
	a.SetSessionTokenBudget(1_000)
	a.RecordSessionTokenUsage(10, 10)
	a.SetSessionCostLimit(1, 10, 10, 0, 0)
	a.RecordSessionCostUsage(10, 10, 0, 0)
	a.SetSessionTimeBudget(time.Minute)
	a.RecordSessionTimeUsage()
	return weak.Make(a)
}

// The session budget/limit registries used to be package-level sync.Maps
// keyed by *Agent and were only pruned in Close(), which no production path
// calls: every Agent built by a2a (one per request) and ACP (one per
// session) - together with its context manager and transcript - was pinned
// for the life of the process. The state now lives on the Agent, so dropping
// the Agent must be enough for it to be collected.
func TestSessionBudgetStateDoesNotPinAgents(t *testing.T) {
	agents := make([]weak.Pointer[Agent], 0, 100)
	for i := 0; i < 100; i++ {
		agents = append(agents, newBudgetAgent())
	}
	for i := 0; i < 3; i++ {
		runtime.GC()
		time.Sleep(time.Millisecond)
	}
	retained := 0
	for _, w := range agents {
		if w.Value() != nil {
			retained++
		}
	}
	if retained != 0 {
		t.Fatalf("%d/100 Agents with armed session budgets survived 3 GC cycles: the budget registry still pins Agents", retained)
	}
}

// Close() must reset the per-Agent budget state exactly as the old registry
// Delete calls did: a reused Agent starts from an empty budget.
func TestCloseClearsSessionBudgetState(t *testing.T) {
	a := &Agent{}
	a.SetSessionTokenBudget(1_000)
	a.RecordSessionTokenUsage(10, 10)
	a.SetSessionCostLimit(1, 10, 10, 0, 0)
	a.RecordSessionCostUsage(10, 10, 0, 0)
	a.SetSessionTimeBudget(time.Minute)
	a.RecordSessionTimeUsage()

	a.Close()

	if a.SessionTokenBudget() != 0 || a.SessionTokenUsed() != 0 || a.SessionCostLimit() != 0 || a.SessionTimeBudget() != 0 {
		t.Fatalf("Close() left budget state behind: tokenBudget=%d tokenUsed=%d costLimit=%v timeBudget=%v",
			a.SessionTokenBudget(), a.SessionTokenUsed(), a.SessionCostLimit(), a.SessionTimeBudget())
	}
}

// Budget state must be per Agent: arming one Agent must not bleed into another.
func TestSessionBudgetStateIsPerAgent(t *testing.T) {
	a := &Agent{}
	b := &Agent{}
	a.SetSessionTokenBudget(1_000)
	a.RecordSessionTokenUsage(500, 500)
	if b.SessionTokenBudget() != 0 || b.SessionTokenUsed() != 0 {
		t.Fatalf("budget bled across Agents: budget=%d used=%d, want 0/0", b.SessionTokenBudget(), b.SessionTokenUsed())
	}
}
