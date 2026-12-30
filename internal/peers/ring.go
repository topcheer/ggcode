package peers

import (
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
)

// RingEntry is one stream event of an agent with its ring sequence number and
// the time it was recorded.
type RingEntry struct {
	Seq uint64
	At  time.Time
	Ev  provider.StreamEvent
}

// Ring keeps the last max stream events of one agent.
//
// It is the per-agent memory behind the agents list (current tool, recent
// turns), peer_context, and the client transcripts (agent_text events). It
// stores events only; no LLM state lives here.
type Ring struct {
	mu     sync.Mutex
	events []RingEntry
	max    int
	// next is the sequence number the next event gets; Since() cursors are
	// sequence numbers so a consumer can resume after a reconnect.
	next uint64
}

// DefaultRingSize is the number of events kept per agent.
const DefaultRingSize = 400

// NewRing returns a ring keeping the last max events (max <= 0 means
// DefaultRingSize).
func NewRing(max int) *Ring {
	if max <= 0 {
		max = DefaultRingSize
	}
	return &Ring{max: max}
}

// Add appends an event, dropping the oldest when the ring is full. It returns
// the entry as stored.
func (r *Ring) Add(ev provider.StreamEvent) RingEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	e := RingEntry{Seq: r.next, At: time.Now(), Ev: ev}
	r.next++
	if len(r.events) >= r.max {
		copy(r.events, r.events[1:])
		r.events[len(r.events)-1] = e
		return e
	}
	r.events = append(r.events, e)
	return e
}

// Since returns the entries with Seq >= cursor (oldest first) and the cursor
// for the next call (one past the last returned). A cursor of 0 returns
// everything the ring still holds.
func (r *Ring) Since(cursor uint64) ([]RingEntry, uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]RingEntry, 0, len(r.events))
	for _, e := range r.events {
		if e.Seq >= cursor {
			out = append(out, e)
		}
	}
	return out, r.next
}

// Len returns the number of events currently held.
func (r *Ring) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.events)
}
