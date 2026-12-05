package agent

import (
	"strings"
	"testing"
)

func TestExtractConstraints_NegationConstraints(t *testing.T) {
	text := "Don't modify the auth module. Also do not add any new dependencies."
	results := extractConstraints(text)
	if len(results) < 2 {
		t.Fatalf("expected at least 2 constraints, got %d: %v", len(results), results)
	}

	found := false
	for _, r := range results {
		if strings.Contains(strings.ToLower(r), "auth") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected a constraint mentioning 'auth', got: %v", results)
	}
}

func TestExtractConstraints_ExclusivityConstraints(t *testing.T) {
	text := "Only use the repository pattern for data access. Must use PostgreSQL."
	results := extractConstraints(text)
	if len(results) < 1 {
		t.Fatalf("expected at least 1 constraint, got %d: %v", len(results), results)
	}
}

func TestExtractConstraints_ScopeRestrictions(t *testing.T) {
	text := "Don't touch the config files. Leave the migrations alone."
	results := extractConstraints(text)
	if len(results) < 1 {
		t.Fatalf("expected at least 1 scope restriction, got %d: %v", len(results), results)
	}
}

func TestExtractConstraints_EmptyText(t *testing.T) {
	results := extractConstraints("")
	if results != nil {
		t.Errorf("expected nil for empty text, got %v", results)
	}
}

func TestExtractConstraints_NoFalsePositives(t *testing.T) {
	text := "Please implement the user registration feature with email validation."
	results := extractConstraints(text)

	if len(results) > 1 {
		t.Errorf("expected at most 1 match for non-constraint text, got %d: %v", len(results), results)
	}
}

func TestExtractConstraints_Deduplication(t *testing.T) {
	text := "Don't modify auth.js. Don't modify auth.js again."
	results := extractConstraints(text)

	if len(results) > 1 {
		t.Errorf("expected deduplication, got %d: %v", len(results), results)
	}
}

func TestConstraintAmnesiaState_RecordConstraints(t *testing.T) {
	s := newConstraintAmnesiaState()
	s.recordConstraints("Don't touch the auth module and only use PostgreSQL.", 1)
	if len(s.constraints) < 1 {
		t.Fatalf("expected at least 1 tracked constraint, got %d", len(s.constraints))
	}
	if s.constraints[0].messageIdx != 1 {
		t.Errorf("expected messageIdx=1, got %d", s.constraints[0].messageIdx)
	}
}

func TestConstraintAmnesiaState_MaxTracked(t *testing.T) {
	s := newConstraintAmnesiaState()

	for i := 0; i < 20; i++ {
		s.recordConstraints("Don't modify file"+string(rune('A'+i)), 1)
	}
	if len(s.constraints) > constraintMaxTracked {
		t.Errorf("expected max %d tracked, got %d", constraintMaxTracked, len(s.constraints))
	}
}

func TestConstraintAmnesiaState_Reset(t *testing.T) {
	s := newConstraintAmnesiaState()
	s.recordConstraints("Don't modify auth", 1)
	s.warnings = 2
	s.reset()
	if len(s.constraints) != 0 {
		t.Errorf("expected constraints cleared after reset, got %d", len(s.constraints))
	}
	if s.warnings != 0 {
		t.Errorf("expected warnings cleared after reset, got %d", s.warnings)
	}
}

func TestConstraintAmnesiaState_RecordConstraints_NilSafe(t *testing.T) {
	var s *constraintAmnesiaState

	s.recordConstraints("Don't modify auth", 1)
}
