package agent

import (
	"errors"
	"time"
)

var ErrSessionTimeout = errors.New("session wall-clock timeout exceeded")

var ErrGuidanceAtBudget = errors.New("mid-run guidance arrived at iteration budget: not consumed this run, will be consumed next run")

var ErrSessionBudgetExhausted = errors.New("session budget exhausted (token/cost/delegated/time limit reached)")

const (
	defaultAutopilotSessionTimeout = 72 * time.Hour // wall-clock budget default (was 600m/10h, raised 2026-11-08 per ops request)
)

type sessionTimeoutState struct {
	timeout time.Duration

	runTimeout time.Duration

	startTime time.Time

	warned80 bool
	warned95 bool
}

func newSessionTimeoutState(timeout time.Duration) *sessionTimeoutState {
	return &sessionTimeoutState{timeout: timeout}
}

func (s *sessionTimeoutState) start(isAutopilot bool) {
	if s == nil {
		return
	}
	runTimeout := effectiveTimeout(s.timeout, isAutopilot)
	s.runTimeout = runTimeout
	if runTimeout <= 0 {
		return
	}
	s.startTime = time.Now()
	s.warned80 = false
	s.warned95 = false
}

func (s *sessionTimeoutState) shouldStop() bool {

	if s == nil || s.runTimeout <= 0 || s.startTime.IsZero() {
		return false
	}
	return time.Since(s.startTime) >= s.runTimeout
}

func effectiveTimeout(configured time.Duration, isAutopilot bool) time.Duration {
	if configured > 0 {
		return configured
	}
	if isAutopilot {
		return defaultAutopilotSessionTimeout
	}
	return 0
}

func EffectiveSessionTimeout(configured time.Duration, isAutopilot bool) time.Duration {
	return effectiveTimeout(configured, isAutopilot)
}
