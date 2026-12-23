package tui2

import (
	"strings"
	"time"
)

// TranscriptTailItem is one portable transcript row handed to a surface that
// joins the session late (the mobile share): a role and its text.
type TranscriptTailItem struct {
	Role string
	Text string
}

// TranscriptTailFreshFor is how long TranscriptTail serves a cached tail as
// current without asking the UI goroutine again (exported for tests that
// need a cold cache).
const TranscriptTailFreshFor = 500 * time.Millisecond

// TranscriptTailHopTimeout bounds the wait for the UI goroutine to hand the
// transcript over. Short on purpose: a reader that cannot get the loop's
// attention quickly - it is busy, or (the #6233 review case) it is blocked in
// a share push waiting for the very broker goroutine that is reading here -
// is served the cached tail instead of stalling the terminal for seconds.
const TranscriptTailHopTimeout = 300 * time.Millisecond

// transcriptTailCache is the newest bounded transcript tail, computed on the
// UI goroutine - by SeedTranscriptTail (a caller on that goroutine that knows
// a read is imminent) or by the last hand-over that completed - with the
// bounds it was computed for and when.
type transcriptTailCache struct {
	maxEntries int
	maxBytes   int
	items      []TranscriptTailItem
	at         time.Time
}

// TranscriptTail returns the newest transcript rows for a late-joining
// surface (D4, S4#43): at most maxEntries rows whose text sums to at most
// maxBytes, oldest first; the newest row is always kept and a non-positive
// bound disables that dimension. Kinds map as the Markdown export does
// (user / assistant / reasoning / system / error); tool, sub-agent, image,
// shell and LAN chat rows are omitted, as are queued or cancelled prompts
// and transient notices, and system rows are redacted like every projected
// system line so share credentials never leave the terminal. The rows are
// read and copied on the UI goroutine: a fresh cache is returned at once,
// otherwise the caller waits for the hand-over for at most
// transcriptTailHopTimeout and falls back to the cached tail (possibly a
// little stale, never a stall). A caller that IS on the UI goroutine must
// call SeedTranscriptTail first - it cannot wait for its own loop.
func (s *Shell) TranscriptTail(maxEntries, maxBytes int) []TranscriptTailItem {
	if s == nil {
		return nil
	}
	if c := s.tailCache.Load(); c != nil && c.matches(maxEntries, maxBytes) && time.Since(c.at) < TranscriptTailFreshFor {
		return c.items
	}
	ch := make(chan []TranscriptTailItem, 1)
	s.ui(func() { ch <- s.transcriptTail(maxEntries, maxBytes) })
	var closed <-chan struct{}
	if s.closed != nil {
		closed = s.closed
	}
	timer := time.NewTimer(TranscriptTailHopTimeout)
	defer timer.Stop()
	select {
	case items := <-ch:
		s.tailCache.Store(&transcriptTailCache{maxEntries: maxEntries, maxBytes: maxBytes, items: items, at: time.Now()})
		return items
	case <-closed:
		return nil
	case <-timer.C:
		if c := s.tailCache.Load(); c != nil && c.matches(maxEntries, maxBytes) {
			return c.items
		}
		return nil
	}
}

// SeedTranscriptTail computes the bounded transcript tail now and caches it
// as current. For code that runs ON the UI goroutine and knows a share
// snapshot is about to be requested from it (the session-switch rebind): the
// hand-over would wait for the very loop it is blocking. UI goroutine only.
func (s *Shell) SeedTranscriptTail(maxEntries, maxBytes int) {
	if s == nil {
		return
	}
	s.tailCache.Store(&transcriptTailCache{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		items:      s.transcriptTail(maxEntries, maxBytes),
		at:         time.Now(),
	})
}

// invalidateTranscriptTail drops the cached tail after the transcript was
// replaced wholesale (cleared, reloaded), so a reader that falls back to the
// cache never gets the previous transcript. UI goroutine only.
func (s *Shell) invalidateTranscriptTail() {
	if s == nil {
		return
	}
	s.tailCache.Store(nil)
}

func (c *transcriptTailCache) matches(maxEntries, maxBytes int) bool {
	return c.maxEntries == maxEntries && c.maxBytes == maxBytes
}

// transcriptTail collects the bounded tail from the newest entry backwards.
// UI goroutine only.
func (s *Shell) transcriptTail(maxEntries, maxBytes int) []TranscriptTailItem {
	if maxEntries <= 0 {
		maxEntries = len(s.entries)
	}
	kept := make([]TranscriptTailItem, 0, min(maxEntries, len(s.entries)))
	total := 0
	for i := len(s.entries) - 1; i >= 0 && len(kept) < maxEntries; i-- {
		item, ok := transcriptTailItem(s.entries[i])
		if !ok {
			continue
		}
		size := len(item.Text)
		if len(kept) > 0 && maxBytes > 0 && total+size > maxBytes {
			break
		}
		kept = append(kept, item)
		total += size
		if maxBytes > 0 && size > maxBytes {
			// The newest row alone exceeds the budget: deliver just it
			// rather than an empty transcript.
			break
		}
	}
	out := make([]TranscriptTailItem, len(kept))
	for i, item := range kept {
		out[len(kept)-1-i] = item
	}
	return out
}

// transcriptTailItem maps one transcript entry to its portable form; ok is
// false for rows a late joiner does not receive.
func transcriptTailItem(e *Entry) (TranscriptTailItem, bool) {
	if e == nil || e.notice || e.Queued || e.Cancelled {
		return TranscriptTailItem{}, false
	}
	var role string
	switch e.Kind {
	case EntryUser:
		role = "user"
	case EntryAssistant:
		role = "assistant"
	case EntryReasoning:
		role = "reasoning"
	case EntrySystem:
		role = "system"
	case EntryError:
		role = "error"
	default:
		return TranscriptTailItem{}, false
	}
	text := strings.TrimSpace(e.Text)
	if text == "" {
		return TranscriptTailItem{}, false
	}
	if role == "system" {
		text = RedactProjection(text)
	}
	return TranscriptTailItem{Role: role, Text: text}, true
}
