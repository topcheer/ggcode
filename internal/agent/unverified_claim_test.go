package agent

import (
	"testing"
)

func TestUnverifiedClaim_Reset(t *testing.T) {
	state := &unverifiedClaimState{fired: true}
	state.reset()
	if state.fired {
		t.Error("expected fired=false after reset")
	}
}
