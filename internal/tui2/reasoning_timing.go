package tui2

import "time"

// Thinking-block timing: a reasoning row stamps its start when it is created
// and freezes when the block ends, so the collapsed header reads
// "Thinking 10.3s" like the reference UI's "+ Thought: 10.3s". Restored
// history has no timing and keeps the "Thinking - N chars" size footer.

// newReasoningEntry builds a live thinking row with its start time stamped.
func newReasoningEntry(text string) *Entry {
	return &Entry{Kind: EntryReasoning, Text: text, ReasoningStarted: time.Now()}
}

// stampReasoningStart records the start of a thinking block once. Promoted
// assistant text (a leaked </think> marker) only turns out to be reasoning
// when the marker arrives, so that moment is the earliest known start.
func stampReasoningStart(e *Entry) {
	if e == nil || e.Kind != EntryReasoning || !e.ReasoningStarted.IsZero() {
		return
	}
	e.ReasoningStarted = time.Now()
}

// freezeReasoning freezes the duration of an open thinking block. Blocks
// without timing (restored history) stay untouched. The frozen value never
// rounds to zero, because a zero duration means "still open" once started.
func freezeReasoning(e *Entry, now time.Time) {
	if e == nil || e.Kind != EntryReasoning || e.ReasoningStarted.IsZero() || e.ReasoningDuration != 0 {
		return
	}
	if d := now.Sub(e.ReasoningStarted); d > 0 {
		e.ReasoningDuration = d
	} else {
		e.ReasoningDuration = time.Nanosecond
	}
}

// endReasoning closes the open thinking block (if any) before the next
// transcript activity - assistant text, a tool call, an agent row or the end
// of the turn - and detaches it so later reasoning starts a fresh block.
func (s *Shell) endReasoning(now time.Time) {
	if s.currentReasoning == nil {
		return
	}
	freezeReasoning(s.currentReasoning, now)
	s.refreshEntry(s.currentReasoning)
	s.currentReasoning = nil
}

// reasoningElapsed returns the frozen duration of a thinking block, or the
// live elapsed time of a block that is still receiving text in the active
// turn. Zero means "unknown" (restored history) and is never rendered.
func (s *Shell) reasoningElapsed(e *Entry, now time.Time) time.Duration {
	if e == nil {
		return 0
	}
	if e.ReasoningDuration != 0 {
		return e.ReasoningDuration
	}
	if e.ReasoningStarted.IsZero() || !s.running || e != s.currentReasoning {
		return 0
	}
	return toolDurationSince(e.ReasoningStarted, now)
}

// refreshOpenReasoningRows rebuilds only thinking rows whose live elapsed
// time is on screen. It runs from the same ticker as the running-tool suffix
// (see startSpinner), so a long reasoning stretch updates every second
// without touching the rest of the transcript.
func (s *Shell) refreshOpenReasoningRows() {
	if s.list == nil {
		return
	}
	if !s.running || s.currentReasoning == nil {
		return
	}
	for i, e := range s.entries {
		if e != s.currentReasoning {
			continue
		}
		s.list.Refresh(i)
	}
}
