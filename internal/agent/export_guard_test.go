package agent

import (
	"testing"
)

func TestExportGuard_ResetClearsChecked(t *testing.T) {
	s := newExportGuardState()
	s.checked["foo.go"] = true
	s.reset()
	if len(s.checked) != 0 {
		t.Errorf("reset should clear checked map, got %d entries", len(s.checked))
	}
}
