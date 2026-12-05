package agent

import (
	"testing"
)

func TestReasoningRedundancy_Reset(t *testing.T) {
	s := newReasoningRedundancyState()
	s.recordReasoning("test text here with enough words to pass threshold for sure yes definitely okay now", false)
	s.reset()
	if len(s.turns) != 0 {
		t.Errorf("turns should be empty after reset, got %d", len(s.turns))
	}
	if s.warnCount != 0 {
		t.Errorf("warnCount should be 0 after reset, got %d", s.warnCount)
	}
}

func TestTokenizeForRR(t *testing.T) {
	tokens := tokenizeForRR("Hello, World! This is a TEST 123.")
	if len(tokens) != 7 {
		t.Fatalf("expected 7 tokens, got %d: %v", len(tokens), tokens)
	}
	if tokens[0] != "hello" {
		t.Errorf("expected 'hello', got '%s'", tokens[0])
	}
	if tokens[6] != "123" {
		t.Errorf("expected '123', got '%s'", tokens[6])
	}
}
