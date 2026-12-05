package agent

import (
	"testing"
)

func TestNewContradictionState(t *testing.T) {
	s := newContradictionState()
	if s == nil {
		t.Fatal("expected non-nil state")
	}
	if len(s.claims) != 0 || len(s.contradictions) != 0 {
		t.Fatal("expected empty initial state")
	}
}

func TestContradictionReset(t *testing.T) {
	s := newContradictionState()
	s.claims = append(s.claims, contradictionClaim{entity: "auth.go"})
	s.contradictions = append(s.contradictions, contradictionInstance{})
	s.warnings = 1
	s.reset()
	if len(s.claims) != 0 || len(s.contradictions) != 0 || s.warnings != 0 {
		t.Fatal("reset should clear all fields")
	}
}
