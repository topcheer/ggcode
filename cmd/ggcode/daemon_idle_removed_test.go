package main

import (
	"os"
	"strings"
	"testing"
)

// S6#39 (D5): idle maintenance (cfg.idle, "Sleep-Time Compute") is gone, and
// the daemon - its only runtime consumer - must not wire it back in. The
// positive anchors keep the read non-vacuous: the neighbouring intention
// wiring that replaced it in daemon.go is still there.
func TestDaemonNoLongerWiresIdleMaintenance(t *testing.T) {
	b, err := os.ReadFile("daemon.go")
	if err != nil {
		t.Fatalf("read daemon.go: %v", err)
	}
	src := string(b)
	for _, want := range []string{
		"agentruntime.RegisterIntentionTools(registry, intentionStore, intentionEngine)",
		"cronScheduler.Emit",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("daemon.go must still contain %q (non-vacuity)", want)
		}
	}
	for _, gone := range []string{"ApplyIdleMaintenance", "AttachIdleConsolidation", "cfg.Idle", "idleMaint"} {
		if strings.Contains(src, gone) {
			t.Fatalf("daemon.go still wires idle maintenance: %q", gone)
		}
	}
}
