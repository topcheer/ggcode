package agent

import (
	"testing"
	"time"
)

func TestSessionTimeoutAutopilotDefault(t *testing.T) {
	s := newSessionTimeoutState(0)

	s.start(true)
	if s.runTimeout != defaultAutopilotSessionTimeout {
		t.Fatalf("expected default autopilot timeout %v, got %v", defaultAutopilotSessionTimeout, s.runTimeout)
	}
	if s.timeout != 0 {
		t.Fatalf("configured timeout must stay untouched, got %v", s.timeout)
	}
}

func TestSessionTimeoutNoAutopilotDefault(t *testing.T) {
	s := newSessionTimeoutState(0)

	s.start(false)
	if s.timeout != 0 {
		t.Fatalf("expected timeout=0 for non-autopilot, got %v", s.timeout)
	}
}

func TestEffectiveSessionTimeout(t *testing.T) {

	got := EffectiveSessionTimeout(5*time.Minute, true)
	if got != 5*time.Minute {
		t.Fatalf("expected 5m, got %v", got)
	}

	got = EffectiveSessionTimeout(0, true)
	if got != defaultAutopilotSessionTimeout {
		t.Fatalf("expected default autopilot timeout, got %v", got)
	}

	got = EffectiveSessionTimeout(0, false)
	if got != 0 {
		t.Fatalf("expected 0, got %v", got)
	}
}
