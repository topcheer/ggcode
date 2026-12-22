package agent

import (
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

func Test1836TodoWriteNotReadOnly(t *testing.T) {
	if cascadeReadOnlyTools["todo_write"] {
		t.Fatal("todo_write must not be in the read-only list (planning turns must not be routed to the aux model)")
	}
}

// The adaptive effort switcher is gone: a manual effort (set with /effort or
// reasoning_effort) is the only thing that decides the effort, and a run
// reset must leave it exactly where the user put it.
func TestEffortIsManualOnly_RunResetKeepsUserValue(t *testing.T) {
	p := &recordingEffortProvider{}
	a := &Agent{provider: p}
	if !a.SetReasoningEffort("low") {
		t.Fatal("manual effort switch must be accepted")
	}

	a.integrationResetForRun()
	a.resetSelfMod()
	if got := a.ReasoningEffort(); got != "low" {
		t.Fatalf("effort must stay at the user's value after a reset, got %q (sets: %v)", got, p.sets)
	}
	if len(p.sets) != 1 || p.sets[0] != "low" {
		t.Fatalf("only the user's switch may reach the provider, got %v", p.sets)
	}
}

type recordingEffortProvider struct {
	provider.Provider
	effort string
	sets   []string
}

func (r *recordingEffortProvider) SetReasoningEffort(e string) {
	r.sets = append(r.sets, e)
	r.effort = e
}

func (r *recordingEffortProvider) ReasoningEffort() string { return r.effort }
