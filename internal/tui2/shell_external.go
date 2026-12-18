package tui2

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
