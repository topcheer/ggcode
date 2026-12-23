package main

import (
	"os"
	"strings"
	"testing"
)

// S6#39 (D5): the loader records a notice when a config file still carries a
// removed key (`idle:`); the interactive entry point must fold it into the
// startup notices it hands to the TUI (runOpenTUI) and to --plain
// (RunLinearREPL), otherwise the warning is only ever a stderr line.
func TestRootSurfacesDeprecatedKeyNoticesAtStartup(t *testing.T) {
	b, err := os.ReadFile("root.go")
	if err != nil {
		t.Fatalf("read root.go: %v", err)
	}
	src := string(b)
	start := strings.Index(src, "startupNotices := core.StartupNotices")
	fold := strings.Index(src, "startupNotices = append(startupNotices, config.DeprecatedKeyNotices()...)")
	if start < 0 || fold < start || fold-start > 600 {
		t.Fatalf("root.go must fold config.DeprecatedKeyNotices() into startupNotices right after the core notices (start=%d fold=%d)", start, fold)
	}
	for _, consumer := range []string{"return runOpenTUI(ag, policy, cfg, store, workingDir, resumeID, replPendingSessionLock, startupNotices, registry, tui2RuntimeDeps{", "code := RunLinearREPL(ag, registry, cfg, cfgFile, startupNotices)"} {
		at := strings.Index(src, consumer)
		if at < fold {
			t.Fatalf("root.go must hand startupNotices to %q after the fold (at %d, fold %d)", consumer[:40], at, fold)
		}
	}
}
