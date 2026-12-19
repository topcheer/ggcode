package tui2

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/go-opentui/opentui"
)

// captureSafegoPanics routes safego's process-wide panic log into a channel for
// the duration of the test and restores the debug.Log sink afterwards. The sink
// is global, so tests using it must not run in parallel.
func captureSafegoPanics(t *testing.T) <-chan string {
	t.Helper()
	ch := make(chan string, 16)
	safego.SetLogger(func(category, format string, args ...any) {
		if category != "safego" {
			return
		}
		select {
		case ch <- fmt.Sprintf(format, args...):
		default:
		}
	})
	t.Cleanup(func() { safego.SetLogger(debug.Log) })
	return ch
}

// waitSafegoPanic fails unless safego records a panic carrying value from the
// named goroutine in time. Reaching this call at all already proves the panic
// did not take the test process down (a bare `go` would have crashed it).
func waitSafegoPanic(t *testing.T, ch <-chan string, goroutine, value string) {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		select {
		case msg := <-ch:
			if strings.Contains(msg, goroutine) && strings.Contains(msg, value) {
				return
			}
		case <-timer.C:
			t.Fatalf("safego did not record panic %q from goroutine %q", value, goroutine)
		}
	}
}

// focusComposer dismisses whatever panel holds focus so typed keys reach the
// composer.
func focusComposer(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, sh *Shell) {
	t.Helper()
	if uiEval(t, app, func() bool { return app.Focused() == sh.composer.Node }) {
		return
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "composer focused", func() bool { return app.Focused() == sh.composer.Node })
}

// runShellCommandExpectSuccess drives a real `$ echo` command through the
// composer and waits for the safego-wrapped poller to finish it with output.
func runShellCommandExpectSuccess(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, sh *Shell, marker string) {
	t.Helper()
	focusComposer(t, app, sim, sh)
	sim.InjectKey(tcell.KeyRune, '$', 0)
	waitForUI(t, app, "shell mode", func() bool { return sh.composerMode == composerShell })
	typeAndEnter(sim, "echo "+marker)
	waitForUI(t, app, "shell command finished", func() bool {
		if sh.shellRun != nil || len(sh.entries) == 0 {
			return false
		}
		last := sh.entries[len(sh.entries)-1]
		return last.Kind == EntryShell && last.ShellStatus == "success" && strings.Contains(last.ShellOutput, marker)
	})
}

func TestUsageFetchPanicIsContainedBySafego(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	panics := captureSafegoPanics(t)
	sh := New(Options{
		App: app, SessionName: "usage-panic", Backend: &fakeBackend{},
		UsageProvider: func() []UsageInfo { panic("boom-usage-fetch") },
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/usage")
	waitForUI(t, app, "usage panel", func() bool { return sh.usagePanel != nil })
	waitSafegoPanic(t, panics, "tui2-usage-fetch", "boom-usage-fetch")

	// The TUI process and its UI loop survive the background panic.
	runShellCommandExpectSuccess(t, app, sim, sh, "alive-after-usage-panic")
}

func TestSessionSearchPanicIsContainedBySafego(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	panics := captureSafegoPanics(t)
	sh := New(Options{
		App: app, SessionName: "search-panic", Backend: &fakeBackend{},
		SessionSearch: func(string, int) []SessionSearchHit { panic("boom-session-search") },
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/search needle")
	waitForUI(t, app, "search panel", func() bool { return sh.searchPanel != nil })
	waitSafegoPanic(t, panics, "tui2-session-search", "boom-session-search")

	runShellCommandExpectSuccess(t, app, sim, sh, "alive-after-search-panic")
}

type panickingCompactor struct{ *fakeBackend }

func (p *panickingCompactor) CompactContext(context.Context) (int, int, error) {
	panic("boom-context-compact")
}

func TestContextCompactPanicIsContainedBySafego(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	panics := captureSafegoPanics(t)
	prompts := make(chan string, 4)
	fake := &fakeBackend{}
	fake.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		prompts <- prompt
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{
		App: app, SessionName: "compact-panic",
		Backend: &panickingCompactor{fakeBackend: fake},
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/compact")
	waitSafegoPanic(t, panics, "tui2-context-compact", "boom-context-compact")

	// The panic must not leave the shell in "compacting": a normal prompt has
	// to reach the backend again. (The shell-mode probe below bypasses the
	// compacting check, so it cannot catch a stuck flag on its own.)
	if uiEval(t, app, func() bool { return sh.compacting }) {
		t.Fatal("compacting flag must be reset after the compactor panicked")
	}
	typeAndEnter(sim, "prompt-after-compact-panic")
	select {
	case p := <-prompts:
		if !strings.Contains(p, "prompt-after-compact-panic") {
			t.Fatalf("backend got %q, want the prompt submitted after the panic", p)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("prompt after the compaction panic never reached the backend")
	}
	runShellCommandExpectSuccess(t, app, sim, sh, "alive-after-compact-panic")
}

// A panicking usage provider must release usageInflight so the panel can
// refetch instead of sticking on "Checking usage…" forever.
func TestUsageFetchPanicResetsInflight(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	panics := captureSafegoPanics(t)
	var mu sync.Mutex
	calls := 0
	sh := New(Options{
		App: app, SessionName: "usage-panic", Backend: &fakeBackend{},
		UsageProvider: func() []UsageInfo {
			mu.Lock()
			calls++
			n := calls
			mu.Unlock()
			if n == 1 {
				panic("boom-usage-fetch")
			}
			return []UsageInfo{{Vendor: "deepseek", Balance: "1.00", Source: "api"}}
		},
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/usage")
	waitSafegoPanic(t, panics, "tui2-usage-fetch", "boom-usage-fetch")
	if uiEval(t, app, func() bool { return sh.usageInflight }) {
		t.Fatal("usageInflight must be reset after the provider panicked")
	}
	clickText(t, sim, app, "Refresh")
	waitForUI(t, app, "refetch after the panic", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return calls >= 2
	})
}

// TestShellRunPollerCompletesUnderSafego pins the shell run poller's behaviour
// end to end. The poller has no injectable seam (it drives a real
// CommandJobManager), so a panic cannot be fed through the production launch;
// a real command must still reach "success" with its output through the
// safego.Go-wrapped path.
func TestShellRunPollerCompletesUnderSafego(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "shell-poll", Backend: &fakeBackend{}})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	runShellCommandExpectSuccess(t, app, sim, sh, "poller-alive")
}

// A panicking search provider must release the in-flight marker; otherwise the
// same query stays on "Searching sessions…" until the panel is reopened.
func TestSessionSearchPanicResetsInflight(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	panics := captureSafegoPanics(t)
	sh := New(Options{
		App: app, SessionName: "search-panic", Backend: &fakeBackend{},
		SessionSearch: func(string, int) []SessionSearchHit { panic("boom-session-search") },
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/search needle")
	waitSafegoPanic(t, panics, "tui2-session-search", "boom-session-search")
	waitForUI(t, app, "search inflight reset", func() bool {
		return sh.searchInflight == nil || !sh.searchInflight["needle"]
	})
}
