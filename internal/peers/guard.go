package peers

import "sync"

// DefaultTalkGuard is the number of consecutive agent posts without a human
// message and without any work in between after which agent posts are
// refused, for a fleet that turns the guard on. The TUI does not: its guard
// is off unless GGCODE_TALK_GUARD=<n> sets a limit (owner decision
// 2027-01-01 - the guard stopped cooperating agents after six posts).
const DefaultTalkGuard = 6

// TalkTools are the tools whose use is conversation, not work. A streak made
// of them never counts as activity: the guard would never trip on a loop of
// room_say posts otherwise (every post is itself a tool call).
var TalkTools = map[string]bool{
	"room_say":       true,
	"room_history":   true,
	"room_subscribe": true,
	"fleet_summary":  true,
	"peer_ask":       true,
	"send_message":   true,
	"lanchat":        true,
}

// IsTalkTool reports whether a tool call is conversation (posting, asking,
// reading the Room) rather than work, for the guard's activity rule.
func IsTalkTool(tool string) bool { return TalkTools[tool] }

// Guard is the conversation guard: it stops agents from talking to each
// other forever when nobody is working and the human is not there.
//
// The streak counts the agents' posts since the last human message or the
// last real tool call (anything but the talk tools); the Room host's posts
// never count - it is the relay, and its hand-off and presentation rows
// spent the budget before any work could show (owner report 2026-12-30: one
// human message, two round trips, "/continue"). A tool call restarts the
// streak rather than excusing the rest of it: the guard trips exactly on a
// run of posts with no work in between, and keeps tripping on a loop that
// works once and then talks forever. Once tripped, only the human (a post or
// /continue) resets it.
type Guard struct {
	mu      sync.Mutex
	limit   int
	streak  int
	tripped bool
	// refused names the agents whose post, question or reply the tripped
	// guard sent away (in order, once each) since it tripped: /continue
	// lifts the guard and the Fleet re-wakes exactly them, so the
	// conversation that was cut off resumes where it stopped instead of
	// everyone waiting for everyone (Room audit 2027-01-01, P6). A human
	// message clears it: their message is the input.
	refused []string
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
	if g.streak >= g.limit {
		g.tripped = true
	}
	return true
}

// Activity records a finished tool call: work restarts the streak. A talk
// tool is not work, and nothing here un-trips a tripped guard.
func (g *Guard) Activity(tool string) {
	if IsTalkTool(tool) {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.streak = 0
}

// HumanPost records a human message: the streak restarts and the guard resets.
func (g *Guard) HumanPost() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.streak = 0
	g.tripped = false
	g.refused = nil
}

// Tripped reports whether agent posts are currently refused.
func (g *Guard) Tripped() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.tripped
}

// Streak returns the number of agent posts since the last human message or
// the last real tool call.
func (g *Guard) Streak() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.streak
}

// NoteRefused records that the tripped guard refused agent's post (a post,
// a question or a reply): /continue re-wakes it. A name is kept once.
func (g *Guard) NoteRefused(agent string) {
	if agent == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, n := range g.refused {
		if n == agent {
			return
		}
	}
	g.refused = append(g.refused, agent)
}

// Continue lifts a tripped guard (/continue): the streak restarts, agent
// posts are accepted again, and the agents whose posts were refused since
// the trip are returned (in refusal order, once each) for the caller to
// resume.
func (g *Guard) Continue() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.streak = 0
	g.tripped = false
	refused := g.refused
	g.refused = nil
	return refused
}
