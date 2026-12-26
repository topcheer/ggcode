package main

import (
	"strings"
	"testing"
)

// Source pin (the runOpenTUISource style) for the seat's memory wiring. The
// GC defaults must run before the TUI's first large allocation (the resume
// load, render buffers) and the idle probe must be registered once the
// backend exists; deleting either line leaves vet and every Test green while
// the seat keeps the GOGC=100 growth spikes the 2026-12-26 survey measured
// (36 seats: 22 GB of footprint for ~100 MB of live heap each).
func TestOpenTUIAppliesGCDefaultsBeforeLoadingAndRegistersIdleProbe(t *testing.T) {
	body := runOpenTUISource(t)

	gc := strings.Index(body, "memreclaim.ApplyGCDefaults()")
	if gc < 0 {
		t.Fatal("runOpenTUI must call memreclaim.ApplyGCDefaults() - the soft heap limit and GOGC 50 are what keep a churn spike from doubling the seat's heap")
	}
	load := strings.Index(body, "store.Load(resumeID)")
	if load < 0 {
		t.Fatal("runOpenTUI must resume the session via store.Load(resumeID)")
	}
	if gc > load {
		t.Fatal("memreclaim.ApplyGCDefaults() must run before the resume load: the session restore is the first multi-hundred-MB allocation of the seat")
	}

	const probe = "memreclaim.SetIdlePredicate(func() bool { return backend.IdleFor(memreclaim.IdleGrace) })"
	p := strings.Index(body, probe)
	if p < 0 {
		t.Fatalf("runOpenTUI must register the idle probe exactly as %q", probe)
	}
	backend := strings.Index(body, "backend := tui2.NewAgentBackend(ag, policy)")
	if backend < 0 {
		t.Fatal("runOpenTUI must build the agent backend via tui2.NewAgentBackend(ag, policy)")
	}
	if p < backend {
		t.Fatal("the idle probe must be registered after the backend exists (it closes over it)")
	}
}
