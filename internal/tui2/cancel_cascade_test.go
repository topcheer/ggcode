package tui2

import (
	"testing"
	"time"
)

// The sub-agent canceler runs off the UI thread (cancelSubagentsAsync), so
// pins observe it through a channel instead of a synchronous return.
func waitCanceler(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the sub-agent canceler never ran")
	}
}

// Workstream 4a / US3-1: cancelling the running turn must also stop the
// turn's sub-agents through the wired canceler.
func TestCancelRunInvokesSubagentCanceler(t *testing.T) {
	sh, _ := newIdleWakeShell(t)
	calls := 0
	done := make(chan struct{})
	sh.SetSubagentCanceler(func() { calls++; close(done) })

	cancelled := uiEval(t, sh.app, func() bool {
		sh.running = true
		sh.cancel = func() {}
		sh.CancelRun()
		return sh.cancelRequested
	})
	if !cancelled {
		t.Fatal("CancelRun did not mark the turn as cancel-requested")
	}
	waitCanceler(t, done)
	if calls != 1 {
		t.Fatalf("subagent canceler calls = %d, want 1", calls)
	}
}

// US3-3: a normal (idle) cancel key press must not cancel sub-agents that
// were spawned by an earlier turn.
func TestCancelRunWhenIdleDoesNotCancelSubagents(t *testing.T) {
	sh, _ := newIdleWakeShell(t)
	called := false
	sh.SetSubagentCanceler(func() { called = true })

	uiEval(t, sh.app, func() bool {
		sh.CancelRun()
		return true
	})
	if called {
		t.Fatal("idle CancelRun must not invoke the subagent canceler")
	}
}

// US3-4: the canceler runs only after idle reports are silenced, so the
// terminal reports of the children it cancels cannot wake the interrupted
// parent with a digest turn.
func TestCancelRunSilencesIdleBeforeCancellingSubagents(t *testing.T) {
	sh, _ := newIdleWakeShell(t)
	src := newFakeIdleSource()
	sh.startSubagentIdleWake(src)

	observedSilenced := false
	done := make(chan struct{})
	sh.SetSubagentCanceler(func() {
		_, _, silenced := src.stats()
		observedSilenced = silenced
		close(done)
	})

	uiEval(t, sh.app, func() bool {
		sh.running = true
		sh.cancel = func() {}
		sh.CancelRun()
		return true
	})
	waitCanceler(t, done)
	if !observedSilenced {
		t.Fatal("subagent canceler must run after idle reports are silenced")
	}
}

// A nil canceler (no sub-agent manager wired, e.g. a degraded runtime) must
// be safe: CancelRun still cancels the turn itself.
func TestCancelRunWithoutSubagentCanceler(t *testing.T) {
	sh, _ := newIdleWakeShell(t)
	sh.SetSubagentCanceler(nil)

	ok := uiEval(t, sh.app, func() bool {
		sh.running = true
		sh.cancel = func() {}
		sh.CancelRun()
		return sh.cancelRequested
	})
	if !ok {
		t.Fatal("CancelRun must work with no subagent canceler wired")
	}
}
