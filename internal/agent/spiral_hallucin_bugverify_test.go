package agent

import (
	"testing"
)

func TestSpiralBugVerify_SameTurnCommitCounts(t *testing.T) {
	a := &Agent{spiralState: newSpiralHallucinationState()}
	sameTurn := "I assume the configuration defaults in this repository were " +
		"carefully reviewed and vetted by the maintainers over many release " +
		"cycles, so the postgres settings inherit safe values."
	a.recordSpiralTurn(sameTurn)

	if got := s_counts(a)["postgres"]; got != 0 {
		t.Fatalf("post-fix (#493 A): same-turn commitment (gap=0) must NOT count, got %d", got)
	}
}

func s_counts(a *Agent) map[string]int {
	if a.spiralState == nil {
		t := make(map[string]int)
		return t
	}
	return a.spiralState.committedCounts
}
