package main

import (
	"sync/atomic"

	"github.com/topcheer/ggcode/internal/a2a"
)

// a2aRegistrySlot is a running daemon's late-bound A2A registry. IM adapters
// are already live when the A2A server comes up, and an inbound message
// rebuilds the system prompt from its own goroutine, so the pointer is
// published through an atomic instead of a plain variable whose read in the
// prompt builders raced with the assignment.
type a2aRegistrySlot struct {
	ptr atomic.Pointer[a2a.Registry]
}

func (s *a2aRegistrySlot) store(reg *a2a.Registry) { s.ptr.Store(reg) }

func (s *a2aRegistrySlot) load() *a2a.Registry { return s.ptr.Load() }

// remoteAgentsInfo renders the discovered peers for the system prompt, or ""
// before the registry exists or has found anyone.
func (s *a2aRegistrySlot) remoteAgentsInfo() string {
	reg := s.load()
	if reg == nil {
		return ""
	}
	instances := reg.CachedInstances()
	if len(instances) == 0 {
		return ""
	}
	return a2a.FormatRemoteAgents(instances, nil)
}
