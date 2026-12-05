package agent

import (
	"testing"
	"time"
)

func TestIssue4631_ShouldStopUsesRunTimeout(t *testing.T) {
	s := newSessionTimeoutState(0)
	s.start(true)
	if s.runTimeout != defaultAutopilotSessionTimeout {
		t.Fatalf("runTimeout=%s, want the autopilot default", s.runTimeout)
	}
	if s.shouldStop() {
		t.Fatal("fresh run must not stop immediately")
	}

	s.startTime = time.Now().Add(-(defaultAutopilotSessionTimeout + time.Minute))
	if !s.shouldStop() {
		t.Fatal("past the autopilot wall-clock limit, shouldStop must be true (#4631)")
	}
}
