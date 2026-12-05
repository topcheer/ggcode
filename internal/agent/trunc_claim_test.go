package agent

import (
	"testing"
)

func TestTruncClaimReset(t *testing.T) {
	s := newTruncClaimState()
	s.recordTruncation("grep", 0)
	s.warnings = 2
	s.reset()

	if len(s.events) != 0 {
		t.Errorf("events should be cleared after reset")
	}
	if s.warnings != 0 {
		t.Errorf("warnings should be cleared after reset")
	}
	if s.lastWarnIter != -1 {
		t.Errorf("lastWarnIter should be reset to -1")
	}
}

func TestTruncClaimRingBuffer(t *testing.T) {
	s := newTruncClaimState()

	for i := 0; i < truncClaimMaxEvents+3; i++ {
		s.recordTruncation("grep", i)
	}

	if len(s.events) > truncClaimMaxEvents {
		t.Errorf("events should be capped at %d, got %d", truncClaimMaxEvents, len(s.events))
	}
}
