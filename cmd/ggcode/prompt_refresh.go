package main

// refreshOpenTUIPrompt rebuilds the home agent's system prompt from the live
// config after /lang, /style or the settings form saved a change: the reply
// language and the output style guidance are baked into the prompt, and the
// legacy TUI rebuilt it after those commands while tui2 only saved (tui2
// wiring audit P1-1). nil-safe: the refresher is optional in tests.
func refreshOpenTUIPrompt(deps tui2RuntimeDeps) {
	if deps.refreshSystemPrompt != nil {
		deps.refreshSystemPrompt()
	}
}

// refreshPrompt is the seat's counterpart (buildPeerSeat installs the
// seat's own refresher on the seat).
func (s *peerSeat) refreshPrompt() {
	if s != nil && s.refreshSystemPrompt != nil {
		s.refreshSystemPrompt()
	}
}
