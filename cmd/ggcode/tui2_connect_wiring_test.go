package main

import (
	"os"
	"strings"
	"testing"
)

// Source pins (the tui2_runtime_status_test.go style) for two wiring lines
// whose deletion leaves vet and every TestConnect green (#6232 review).
func runOpenTUISource(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile("tui2_open.go")
	if err != nil {
		t.Fatalf("read tui2_open.go: %v", err)
	}
	run := strings.Index(string(src), "func runOpenTUI(")
	if run < 0 {
		t.Fatal("runOpenTUI not found in tui2_open.go")
	}
	body := string(src[run:])
	if end := strings.Index(body, "\nfunc "); end > 0 {
		body = body[:end]
	}
	return body
}

// OnConnectDiscovered is the UI-goroutine persist half of the /connect
// discovery pair: the panel resolves the listing on the discovery goroutine
// and persists the returned models through this callback. Without the wiring
// the panel still toasts the listing but never saves it (#6222 review).
func TestOpenTUIWiresOnConnectDiscoveredToThePanel(t *testing.T) {
	body := runOpenTUISource(t)
	for _, line := range []string{
		"OnConnectDiscover:   connect.discover,",
		"OnConnectDiscovered: connect.discovered,",
	} {
		if !strings.Contains(body, line) {
			t.Fatalf("runOpenTUI's shell options must wire %s; without it discovery toasts and never persists", strings.TrimSpace(line))
		}
	}
}

// The watch-trigger poller is stopped with the runtime: the stop func of
// startOpenTUIWatchTriggers must be deferred in runOpenTUI right where the
// poller starts, otherwise `watch:` triggers keep firing into a scheduler
// that the deferred Shutdown has already drained (#6229 follow-up).
func TestOpenTUIStopsWatchTriggersWithTheRuntime(t *testing.T) {
	body := runOpenTUISource(t)
	i := strings.Index(body, "startOpenTUIWatchTriggers(cfg, workingDir, cronScheduler)")
	if i < 0 {
		t.Fatal("runOpenTUI must start the watch triggers via startOpenTUIWatchTriggers(cfg, workingDir, cronScheduler)")
	}
	rest := body[i:]
	if end := strings.Index(rest, "\n\t}\n"); end > 0 {
		rest = rest[:end+len("\n\t}\n")]
	}
	if !strings.Contains(rest, "defer stop()") {
		t.Fatalf("the watch-trigger stop func must be deferred where the poller starts:\n%s", rest)
	}
}
