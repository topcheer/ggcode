package agent

import (
	"testing"
)

func TestCompoundedUncertaintyState_Reset(t *testing.T) {
	s := newCompoundedUncertaintyState()
	s.totalWeight = 5.0
	s.fired = true

	s.reset()

	if s.totalWeight != 0 {
		t.Errorf("expected totalWeight=0 after reset, got %f", s.totalWeight)
	}
	if s.fired {
		t.Error("expected fired=false after reset")
	}
}

func TestRecordUncertainty(t *testing.T) {
	a := &Agent{
		compoundedUncert: newCompoundedUncertaintyState(),
	}

	a.recordUncertainty("hedging", weightHedging)
	a.recordUncertainty("unverified_success", weightUnverifiedSucc)
	a.recordUncertainty("false_premise", weightFalsePremise)

	expected := weightHedging + weightUnverifiedSucc + weightFalsePremise
	if a.compoundedUncert.totalWeight != expected {
		t.Errorf("expected totalWeight=%f, got %f", expected, a.compoundedUncert.totalWeight)
	}
}

func TestRecordUncertainty_NilSafe(t *testing.T) {
	a := &Agent{}

	a.recordUncertainty("hedging", weightHedging)

	// The nil guard must neither panic nor lazily allocate state: an Agent
	// without the compounded-uncertainty tracker stays without one.
	if a.compoundedUncert != nil {
		t.Fatalf("recordUncertainty allocated a tracker on a bare Agent: %+v", a.compoundedUncert)
	}
}
