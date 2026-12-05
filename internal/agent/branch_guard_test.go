package agent

import (
	"testing"
)

func TestBranchGuardState_Reset(t *testing.T) {
	s := newBranchGuardState()
	s.fired = true
	s.cachedBranch = "main"

	s.reset()

	if s.fired {
		t.Error("expected fired=false after reset")
	}
	if s.cachedBranch != "" {
		t.Error("expected cachedBranch empty after reset")
	}
}

func containsSubstr(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
