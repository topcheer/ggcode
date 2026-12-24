package provider

import "sync/atomic"

// effortCell holds the reasoning effort a user picked with /effort (or an IM /
// desktop caller of SetReasoningEffort) while a run is building its request on
// another goroutine. The writer runs under agent.mu, but Chat/ChatStream read
// the effort with no lock, so the cell has to be safe on its own (D9-2: a plain
// string field was a DATA RACE under /effort). The zero value is "no effort":
// Load returns "", exactly what an unset field did, and each provider still
// sends no parameter in that case.
//
// The pointer is never dereferenced for writing: Store publishes an immutable
// snapshot, Load copies it, and no lock is ever held across an HTTP call.
type effortCell struct {
	p atomic.Pointer[string]
}

// Load returns the current effort, "" when none was set.
func (c *effortCell) Load() string {
	if v := c.p.Load(); v != nil {
		return *v
	}
	return ""
}

// Store publishes effort.
func (c *effortCell) Store(effort string) {
	c.p.Store(&effort)
}
