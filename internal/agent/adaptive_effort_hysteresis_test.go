package agent

import (
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/tool"
)

// effortProbeProvider records the reasoning effort the agent last set.
type effortProbeProvider struct {
	mockProvider
	mu     sync.Mutex
	effort string
}

func (p *effortProbeProvider) SetReasoningEffort(e string) {
	p.mu.Lock()
	p.effort = e
	p.mu.Unlock()
}

func (p *effortProbeProvider) ReasoningEffort() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.effort
}

func newEffortProbeAgent(t *testing.T) (*Agent, *effortProbeProvider) {
	t.Helper()
	probe := &effortProbeProvider{}
	a := NewAgent(probe, tool.NewRegistry(), "sys", 1)
	if a == nil || a.effortAdapter == nil {
		t.Fatal("NewAgent did not wire the adaptive effort state")
	}
	return a, probe
}

// effortResult is one recorded tool result.
type effortResult struct {
	tool    string
	isError bool
	errText string
}

func recordResults(a *Agent, results ...effortResult) {
	for _, r := range results {
		a.effortAdapter.recordToolResultErr(r.tool, r.isError, r.errText)
	}
}

var (
	roResult  = effortResult{tool: "read_file"}
	editDone  = effortResult{tool: "edit_file"}
	editBroke = effortResult{tool: "edit_file", isError: true, errText: "permission denied by the sandbox policy"}
)

// The provider keeps a separate prompt cache per reasoning_effort value, so a
// recommendation that flickers with the tool-result window must not be
// followed request by request.
func TestAdaptiveEffortDwellBeforeSwitch(t *testing.T) {
	a, probe := newEffortProbeAgent(t)
	recordResults(a, editDone)

	for i := 1; i < adaptiveEffortDwell; i++ {
		if applied, _ := a.applyAdaptiveEffort(); applied != "" {
			t.Fatalf("evaluation %d: applied %q before the dwell of %d", i, applied, adaptiveEffortDwell)
		}
	}
	applied, previous := a.applyAdaptiveEffort()
	if applied != "medium" || previous != "" {
		t.Fatalf("stable recommendation = (%q, %q), want (medium, \"\")", applied, previous)
	}
	if probe.ReasoningEffort() != "medium" {
		t.Fatalf("provider effort = %q, want medium", probe.ReasoningEffort())
	}
	a.restoreEffort(previous)
	if probe.ReasoningEffort() != "" {
		t.Fatalf("restore left effort at %q", probe.ReasoningEffort())
	}
}

// Each adjustment costs a cold request, so a run gets a fixed number of them.
func TestAdaptiveEffortSwitchBudgetPerRun(t *testing.T) {
	a, probe := newEffortProbeAgent(t)
	recordResults(a, editDone)

	applyAfterDwell := func() string {
		for i := 1; i < adaptiveEffortDwell; i++ {
			if applied, _ := a.applyAdaptiveEffort(); applied != "" {
				t.Fatalf("applied %q before the dwell", applied)
			}
		}
		applied, _ := a.applyAdaptiveEffort()
		a.restoreEffort("")
		return applied
	}
	for i := 1; i <= adaptiveEffortSwitchBudget; i++ {
		if got := applyAfterDwell(); got != "medium" {
			t.Fatalf("switch %d = %q, want medium (within budget)", i, got)
		}
	}
	if got := applyAfterDwell(); got != "" {
		t.Fatalf("switch %d = %q, want none: budget is %d per run", adaptiveEffortSwitchBudget+1, got, adaptiveEffortSwitchBudget)
	}
	if probe.ReasoningEffort() != "" {
		t.Fatalf("a held recommendation must leave the effort alone, got %q", probe.ReasoningEffort())
	}

	// A new run gets a fresh budget.
	a.effortAdapter.reset()
	recordResults(a, editDone)
	if got := applyAfterDwell(); got != "medium" {
		t.Fatalf("after reset: switch = %q, want medium", got)
	}
}

// Recovery from a failed edit is a correctness matter: it escalates at once
// and is never held back by dwell or budget.
func TestAdaptiveEffortErrorEscalationIsImmediate(t *testing.T) {
	a, probe := newEffortProbeAgent(t)
	recordResults(a, editBroke)
	for i := 0; i < adaptiveEffortSwitchBudget+3; i++ {
		applied, previous := a.applyAdaptiveEffort()
		if applied != "high" {
			t.Fatalf("evaluation %d: applied %q, want an immediate high", i, applied)
		}
		if probe.ReasoningEffort() != "high" {
			t.Fatalf("evaluation %d: provider effort = %q, want high", i, probe.ReasoningEffort())
		}
		a.restoreEffort(previous)
	}
}

// A downgrade pays the same switch cost as an escalation and only saves
// reasoning tokens: it takes a full window of read-only results.
func TestAdaptiveEffortDowngradeNeedsFullWindow(t *testing.T) {
	a, _ := newEffortProbeAgent(t)
	recordResults(a, roResult, roResult, roResult)
	for i := 0; i < adaptiveEffortDwell+2; i++ {
		if effort, _, apply := a.effortAdapter.decide(); apply {
			t.Fatalf("a partially filled read-only window recommended %q", effort)
		}
	}

	for len := 3; len < adaptiveEffortWindow; len++ {
		recordResults(a, roResult)
	}
	for i := 1; i < adaptiveEffortDwell; i++ {
		if applied, _ := a.applyAdaptiveEffort(); applied != "" {
			t.Fatalf("evaluation %d: applied %q before the dwell", i, applied)
		}
	}
	if applied, _ := a.applyAdaptiveEffort(); applied != "low" {
		t.Fatalf("full read-only window: applied %q, want low", applied)
	}
}

// A changing recommendation restarts the dwell.
func TestAdaptiveEffortDwellRestartsOnChange(t *testing.T) {
	a, _ := newEffortProbeAgent(t)
	recordResults(a, roResult, roResult, roResult, roResult, roResult) // candidate: low
	recordResults(a, editDone)                                         // window turns to: medium

	for i := 1; i < adaptiveEffortDwell; i++ {
		if applied, _ := a.applyAdaptiveEffort(); applied != "" {
			t.Fatalf("evaluation %d: applied %q before the dwell restarted", i, applied)
		}
	}
	if applied, _ := a.applyAdaptiveEffort(); applied != "medium" {
		t.Fatalf("applied %q, want medium once the new recommendation is stable", applied)
	}
}

func TestAdaptiveEffortUserOverrideWins(t *testing.T) {
	a, probe := newEffortProbeAgent(t)
	if !a.SetReasoningEffort("high") {
		t.Fatal("setup: provider rejected the effort")
	}
	recordResults(a, editBroke)
	for i := 0; i < adaptiveEffortDwell+1; i++ {
		if applied, _ := a.applyAdaptiveEffort(); applied != "" {
			t.Fatalf("evaluation %d: overrode the user's effort with %q", i, applied)
		}
	}
	if probe.ReasoningEffort() != "high" {
		t.Fatalf("user effort = %q, want high", probe.ReasoningEffort())
	}
}
