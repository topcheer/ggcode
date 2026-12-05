package agent

import "testing"

func TestIssue4241_IndicatorWindowRadix(t *testing.T) {
	cd := newCriteriaDriftState()

	cd.recordAssistantText("The requirement is really only the happy path.", 0)
	cd.recordAssistantText("The requirement is really only the fast path.", 3)
	if len(cd.indicators) < 2 {
		t.Fatalf("expected >=2 indicators recorded, got %d", len(cd.indicators))
	}
	for _, ind := range cd.indicators {
		if ind.iter == 0 {
			t.Fatal("recorded iter must be normalized to 1-based (got 0)")
		}
	}
}
