package agent

import (
	"testing"
)

func TestScopeCreepState_Reset(t *testing.T) {
	s := newScopeCreepState()
	s.warnings = 5
	s.reset()
	if s.warnings != 0 {
		t.Error("expected warnings to be 0 after reset")
	}
}
