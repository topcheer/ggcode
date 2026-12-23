package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/config"
)

// The TUI runtime honours `watch:` like the daemon does: a settled change in
// a watched file fires the trigger's prompt exactly once into the session cron
// scheduler's emit (the path a cron prompt takes), and the poller is stopped
// on exit.
//
// This seam injects a real closure into NewSessionCronScheduler so the emit
// is observable in isolation. Production (runOpenTUI) constructs the
// scheduler with a nil enqueue - cron.NewScheduler turns that into a no-op -
// and installs the shell's enqueue afterwards via installOpenTUICronEnqueue;
// that production wiring is pinned by
// TestOpenTUIWatchTriggerReachesTheShellThroughTheProductionScheduler in
// tui2_watch_emit_test.go.
func TestStartOpenTUIWatchTriggersFiresIntoTheScheduler(t *testing.T) {
	// The session scheduler loads its job store from $HOME; keep it in the test.
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	file := filepath.Join(dir, "watched.txt")
	if err := os.WriteFile(file, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	fired := make(chan string, 8)
	scheduler := agentruntime.NewSessionCronScheduler("", dir, func(prompt string, _ bool) { fired <- prompt })
	t.Cleanup(scheduler.Shutdown)
	cfg := &config.Config{Watch: []config.WatchTriggerConfig{{
		Globs:  []string{"watched.txt"},
		Prompt: "watched: {files}",
		// The 10 s default cooldown would still be active in the after-stop
		// window below, so a no-op stop could never fire there (#6215 review).
		CooldownSec: 1,
	}}}
	stop := startOpenTUIWatchTriggers(cfg, dir, scheduler)
	if stop == nil {
		t.Fatal("a configured trigger must start the poller")
	}

	// One poll interval (2 s) passes without a change: nothing fires.
	select {
	case p := <-fired:
		t.Fatalf("fired without a change: %q", p)
	case <-time.After(2500 * time.Millisecond):
	}

	if err := os.WriteFile(file, []byte("v2-longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-fired:
		if !strings.Contains(p, "watched:") || !strings.Contains(p, "watched.txt") {
			t.Errorf("prompt missing the trigger text or the changed file: %q", p)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("no fire after a settled change")
	}
	// Exactly once per change.
	select {
	case p := <-fired:
		t.Fatalf("duplicate fire for one change: %q", p)
	case <-time.After(2500 * time.Millisecond):
	}

	// Stopped on exit: a later change never fires. The window spans two poll
	// intervals (2 s each) plus margin, and the 1 s cooldown has long elapsed,
	// so a poller that survived stop() fires twice over in it (first poll
	// marks the change pending, second fires) - this assertion can fail.
	stop()
	if err := os.WriteFile(file, []byte("v3-longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-fired:
		t.Fatalf("fired after stop: %q", p)
	case <-time.After(5500 * time.Millisecond):
	}
}

// No triggers, no config or no scheduler: nothing starts (nil stop).
func TestStartOpenTUIWatchTriggersNoopWithoutTriggers(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	scheduler := agentruntime.NewSessionCronScheduler("", t.TempDir(), func(string, bool) {})
	t.Cleanup(scheduler.Shutdown)
	for i, cfg := range []*config.Config{nil, {}, {Watch: nil}} {
		if stop := startOpenTUIWatchTriggers(cfg, t.TempDir(), scheduler); stop != nil {
			t.Fatalf("case %d: no trigger must not start a poller", i)
		}
	}
	cfg := &config.Config{Watch: []config.WatchTriggerConfig{{Globs: []string{"x"}, Prompt: "p"}}}
	if stop := startOpenTUIWatchTriggers(cfg, t.TempDir(), nil); stop != nil {
		t.Fatal("no scheduler must not start a poller")
	}
}
