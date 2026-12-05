package agent

import (
	"testing"
)

func TestPrematureAbstrState_Reset(t *testing.T) {
	s := newPrematureAbstrState()
	s.warnings = 2
	s.reset()
	if s.warnings != 0 {
		t.Errorf("expected 0 warnings after reset, got %d", s.warnings)
	}
}
