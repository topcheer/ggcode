package agent

import "testing"

func TestIssue4003ResearchModeUsesCurrentRunText(t *testing.T) {
	fix := &Agent{overseer: newOverseerState()}
	fix.resetOverseer("fix the login handler bug")
	if fix.overseer.researchMode {
		t.Fatal("plain fix task must not enable research mode")
	}

	fix.overseer = newOverseerState()
	fix.resetOverseer("research competitor architectures and produce a comparative analysis")
	if !fix.overseer.researchMode {
		t.Fatal("current-run research task must enable research mode (session-first-message fallback bug #4003)")
	}

	fix.overseer = newOverseerState()
	fix.resetOverseer("refactor the config loader")
	if fix.overseer.researchMode {
		t.Fatal("current-run plain task must disable research mode (stale run-1 verdict #4003)")
	}
}
