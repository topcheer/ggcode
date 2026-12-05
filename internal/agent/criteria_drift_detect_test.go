package agent

import (
	"testing"
)

func TestCriteriaDriftReset(t *testing.T) {
	c := newCriteriaDriftState()
	c.indicators = []cdIndicator{{pattern: "a", iter: 1}, {pattern: "b", iter: 1}}
	c.warnCount = 1

	c.reset()

	if len(c.indicators) != 0 {
		t.Fatalf("expected indicators cleared, got %d", len(c.indicators))
	}
	if c.warnCount != 0 {
		t.Fatalf("expected state reset, got warnCount=%d", c.warnCount)
	}
}

func TestCriteriaDriftNoDedup(t *testing.T) {
	c := newCriteriaDriftState()
	defer c.reset()

	c.recordAssistantText("The requirement is really only login. The requirement is really only logout.", 1)
	if len(c.indicators) != 1 {
		t.Fatalf("expected 1 unique indicator within a turn, got %d", len(c.indicators))
	}

	c.recordAssistantText("The requirement is really only login, again.", 2)
	if len(c.indicators) != 2 {
		t.Fatalf("expected 2 indicators after cross-turn repetition, got %d", len(c.indicators))
	}
}

func TestCriteriaDriftCaseInsensitive(t *testing.T) {
	c := newCriteriaDriftState()
	defer c.reset()

	text := "THE REQUIREMENT IS REALLY ONLY LOGIN. RATHER THAN THE REQUESTED CACHE a stub was used."
	c.recordAssistantText(text, 1)

	if len(c.indicators) != 2 {
		t.Fatalf("expected 2 case-insensitive matches, got %d", len(c.indicators))
	}
}

func TestCriteriaDriftPartialCompleteCategory(t *testing.T) {
	c := newCriteriaDriftState()
	defer c.reset()

	text := "Good enough for the requirement. Meets the acceptance criteria enough."
	c.recordAssistantText(text, 1)

	if len(c.indicators) < 2 {
		t.Fatalf("expected 2 indicators from partial_complete, got %d", len(c.indicators))
	}
}

func TestCriteriaDriftSubstitutionCategory(t *testing.T) {
	c := newCriteriaDriftState()
	defer c.reset()

	text := "Rather than the requested one. Substituting the requirement with a stub."
	c.recordAssistantText(text, 1)

	if len(c.indicators) < 2 {
		t.Fatalf("expected 2 indicators from substitution, got %d", len(c.indicators))
	}
}

func TestCriteriaDriftCleanTextNoIndicators(t *testing.T) {
	c := newCriteriaDriftState()
	defer c.reset()

	text := "I have implemented all requested features. The build passes and tests pass."
	c.recordAssistantText(text, 1)

	if len(c.indicators) != 0 {
		t.Fatalf("expected 0 indicators on clean text, got %d: %v", len(c.indicators), c.indicators)
	}
}
