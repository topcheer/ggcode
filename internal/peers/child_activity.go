package peers

import (
	"strconv"
	"strings"
	"time"
)

// A seat is working while its children run (owner request 2027-01-02: "Is a
// seat's working status in the Room judged only by whether the MAIN agent is
// active? I want the seat to show as active in the Room when its sub-agents,
// teammates (swarm) or one-level named agents are active").
//
// The split that keeps the Room routing intact: the DISPLAYED status counts
// the children (StatusWorking while any of them runs), the ROUTING never does
// - Agent.Busy stays the main turn, so a mention to a seat whose children run
// still starts a normal turn. Steering a busy seat would queue the mention for
// an LLM round that only a sub-agent waits for, and the message would strand.
// Close's "a working agent is asked first" reads Busy too, so a seat whose
// children run is closed the way an idle one is.

// ChildActivity is what an agent's own children do while its main turn is
// idle, as its host reports it on every sub-agent / teammate change
// (Fleet.SetChildActivity): the live runs of the agent's sub-agent manager
// (spawn_agent, best_of_n, skill and named-agent runs - all go through the one
// manager) and the teammates of its swarm teams that are working. Counting is
// per kind; Name is the child's name when exactly one of a kind runs, for the
// label a surface shows ("subagent code-reviewer", "teammate reviewer").
type ChildActivity struct {
	Subagents    int    // live agent-* runs
	Teammates    int    // working tm-* teammates
	SubagentName string // the one live sub-agent's name ("" when none or several)
	TeammateName string // the one working teammate's name ("" when none or several)
}

// Active reports whether any child runs.
func (c ChildActivity) Active() bool { return c.Subagents > 0 || c.Teammates > 0 }

// Label names what runs, the way the agents list and fleet_summary show it:
// "subagent ×2", "subagent code-reviewer", "teammate reviewer", and both
// kinds joined with " · " when a seat runs sub-agents and teammates at once.
// "" when nothing runs.
func (c ChildActivity) Label() string {
	var parts []string
	if c.Subagents > 0 {
		parts = append(parts, childKindLabel("subagent", c.Subagents, c.SubagentName))
	}
	if c.Teammates > 0 {
		parts = append(parts, childKindLabel("teammate", c.Teammates, c.TeammateName))
	}
	return strings.Join(parts, " · ")
}

func childKindLabel(kind string, n int, name string) string {
	if n == 1 && name != "" {
		return kind + " " + name
	}
	return kind + " ×" + strconv.Itoa(n)
}

// setStatusAfterTurnLocked is the displayed status once the agent's main turn
// ended (SetStatus's idle branch and TurnDone's canceled one): working while
// its children run - the clock keeps the start the turn or the first child
// gave it - idle otherwise. The wake bookkeeping is the caller's.
func (a *Agent) setStatusAfterTurnLocked() {
	if a.Child.Active() {
		a.Status = StatusWorking
		return
	}
	a.Status, a.WorkingSince = StatusIdle, time.Time{}
}

// SetChildActivity records what an agent's children do right now and folds it
// into the displayed status: a seat whose main turn is idle goes working when
// a child starts (its clock starts then), and goes idle when the last one
// ends - silently: no main turn happened, so no "finished its turn without
// posting" row. A failed agent stays failed (the failure is the news until
// its next turn) and an unavailable one has nothing that can run. The host
// calls this from the managers' own callbacks (sub-agent start / complete,
// teammate working / idle), so the Room hears of a change as it happens; an
// unchanged report is a no-op (the stream callbacks repeat at every chunk).
func (f *Fleet) SetChildActivity(name string, act ChildActivity) {
	f.mu.Lock()
	a, ok := f.byName[name]
	if !ok || a.Status == StatusUnavailable || a.Child == act {
		f.mu.Unlock()
		return
	}
	a.Child = act
	if a.Status == StatusFailed {
		f.mu.Unlock()
		return
	}
	changed := false
	switch {
	case act.Active() && a.Status == StatusIdle:
		a.Status, a.Reason, a.unreadRun = StatusWorking, "", ""
		if a.WorkingSince.IsZero() {
			a.WorkingSince = time.Now()
		}
		changed = true
	case !act.Active() && a.Status == StatusWorking && !a.Busy():
		// The children were the only activity (the main turn is idle): the
		// seat goes idle now. The wake bookkeeping already closed with the
		// main turn (SetStatus), so nothing is announced here.
		a.Status, a.WorkingSince = StatusIdle, time.Time{}
		changed = true
	}
	f.mu.Unlock()
	if changed {
		f.changed()
	}
}
