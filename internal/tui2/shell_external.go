package tui2

import "time"

// CancelRunExternal cancels the running turn on behalf of a caller outside
// the UI thread (tunnel relay reader, IM adapter, ...). CancelRun mutates
// cancelRequested, the entry state and the status widget, so it has to run on
// the UI thread; calling it straight from the relay goroutine raced with
// layout.measure under -race. Mirrors SubmitExternal.
func (s *Shell) CancelRunExternal() {
	if s == nil {
		return
	}
	s.ui(func() { s.CancelRun() })
}

// RequestQuit is the goroutine-safe Quit for callers outside the UI thread:
// the SIGHUP handler in cmd/ggcode uses it so a terminal close takes the same
// graceful path as Ctrl+Q and /quit (tui2-retirement S2#109). Like
// CancelRunExternal the cancel and the app quit run on the UI thread; once
// the loop has already stopped the request is dropped, which is fine because
// the exit cleanup is already running by then.
func (s *Shell) RequestQuit() {
	if s == nil {
		return
	}
	s.ui(s.Quit)
}

// Post runs fn on the UI thread for a caller outside it (the tui2
// notification timer rings the bell from the loop, like every other shell
// callback). It is the goroutine-safe form of the shell's internal dispatch:
// dropped once the loop has stopped (so nothing rings after a quit), run
// inline before the loop starts.
func (s *Shell) Post(fn func()) {
	if s == nil {
		return
	}
	s.ui(fn)
}

// WaitTurnDone waits for an in-flight backend turn to return, up to timeout.
// The graceful-quit path cancels the turn first; the runtime's exit cleanup
// calls this before the final session sync so the agent has stopped writing
// to the session and has closed its run journal (legacy TUI parity: a quit
// mid-turn must not look like a crash on the next start). It reports false
// when the turn is still running after the timeout, so the caller can skip
// the sync rather than race the agent goroutine.
func (s *Shell) WaitTurnDone(timeout time.Duration) bool {
	if s == nil {
		return true
	}
	s.turnDoneMu.Lock()
	done := s.turnDone
	s.turnDoneMu.Unlock()
	if done == nil {
		return true
	}
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}
