package peers

import "sync"

// DefaultTalkGuard is the number of consecutive agent-to-agent messages without
// a human message and without any activity after which agent posts are refused.
const DefaultTalkGuard = 6

// Guard is the conversation guard: it stops agents from talking to each other
// forever when nobody is working and the human is not there.
//
// The streak counts agent posts since the last human message. Activity (a tool
// call or a board change during those turns) marks the streak as productive.
// The guard trips only when the streak reached the limit AND the streak had no
// activity; once tripped, only the human (a post or /continue) resets it.
type Guard struct {
	mu       sync.Mutex
	limit    int
	streak   int
	activity bool
	tripped  bool
}

// NewGuard returns a guard with the given limit (<= 0 disables it).
func NewGuard(limit int) *Guard {
	return &Guard{limit: limit}
}

// Limit returns the configured limit.
func (g *Guard) Limit() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.limit
}

// AgentPost records an agent post and reports whether it was allowed. When the
// guard is tripped the post is refused and not counted.
func (g *Guard) AgentPost() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.limit <= 0 {
		return true
	}
	if g.tripped {
		return false
	}
	g.streak++
	if g.streak >= g.limit && !g.activity {
		g.tripped = true
	}
	return true
}

// Activity marks the current streak as productive (a tool call or a board
// change happened in one of these turns). It never un-trips a tripped guard.
func (g *Guard) Activity() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.activity = true
}

// HumanPost records a human message: the streak restarts and the guard resets.
func (g *Guard) HumanPost() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.streak = 0
	g.activity = false
	g.tripped = false
}

// Tripped reports whether agent posts are currently refused.
func (g *Guard) Tripped() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.tripped
}

// Streak returns the number of agent posts since the last human message.
func (g *Guard) Streak() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.streak
}

// Continue lifts a tripped guard (/continue): the streak restarts and agent
// posts are accepted again.
func (g *Guard) Continue() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.streak = 0
	g.activity = false
	g.tripped = false
}
