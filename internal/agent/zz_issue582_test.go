package agent

import (
	"testing"
)

func TestIssue582Bug3_MultipleAuthMarkers(t *testing.T) {
	c := newCriteriaDriftState()
	defer c.reset()

	testCases := []struct {
		text   string
		exempt bool
	}{
		{"Per your instruction, that requirement is out of scope.", true},
		{"User asked to defer that part of the request.", true},
		{"As requested, that requirement falls outside the scope.", true},
		{"That requirement is out of scope.", false},
		{"That part of the request is out of scope for now.", false},
	}

	for i, tc := range testCases {
		c.reset()
		c.recordAssistantText(tc.text, 1)
		if tc.exempt {
			if len(c.indicators) != 0 {
				t.Errorf("case %d: expected exemption (0 indicators) for %q, got %d", i, tc.text, len(c.indicators))
			}
		} else {
			if len(c.indicators) == 0 {
				t.Errorf("case %d: expected indicator (no exemption) for %q", i, tc.text)
			}
		}
	}
}

func TestIssue582Bug3_AuthExemptionAllCategories(t *testing.T) {
	c := newCriteriaDriftState()
	defer c.reset()

	text := "As requested, the requirement is really only the happy path."
	c.recordAssistantText(text, 1)

	if len(c.indicators) != 0 {
		t.Fatalf("expected 0 indicators (narrowing with auth is now exempt), got %d: %v", len(c.indicators), c.indicators)
	}
}

func TestIssue582Bug3_AuthMarkerSelfReference(t *testing.T) {
	c := newCriteriaDriftState()
	defer c.reset()

	text := "The pattern 'as requested' is being tested. That requirement is out of scope for this test."
	c.recordAssistantText(text, 1)

	if len(c.indicators) != 1 {
		t.Fatalf("expected 1 indicator (auth marker in different sentence), got %d: %v", len(c.indicators), c.indicators)
	}
}

func TestIssue582Bug3_AuthMarkerMustPrecede(t *testing.T) {
	c := newCriteriaDriftState()
	defer c.reset()

	text := "That requirement is out of scope. Per your instruction, I skipped it."
	c.recordAssistantText(text, 1)

	if len(c.indicators) != 1 {
		t.Fatalf("expected 1 indicator (auth marker after pattern), got %d: %v", len(c.indicators), c.indicators)
	}
}
