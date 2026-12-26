package tui2

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

// CancelRun used to run the sub-agent canceler synchronously (the manager's
// CancelAll waits up to 5 s per agent for its runner to exit) before setting
// the status: on the run loop nothing paints during the wait. The canceler
// now runs off the UI thread and the status is set first.
func TestCancelRunDoesNotBlockOnSubagentCanceler(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		<-ctx.Done()
		return ctx.Err()
	}
	sh := New(Options{App: app, SessionName: "cancel-async", Backend: backend})
	startRun(t, app)
	typeAndEnter(sim, "hello")
	waitForUI(t, app, "turn running", func() bool { return sh.Running() })
	cancelled := make(chan struct{})
	sh.SetSubagentCanceler(func() {
		time.Sleep(300 * time.Millisecond)
		close(cancelled)
	})
	var elapsed time.Duration
	var status string
	uiEval(t, app, func() bool {
		start := time.Now()
		sh.CancelRun()
		elapsed = time.Since(start)
		status = sh.statusRaw
		return true
	})
	if elapsed >= 100*time.Millisecond {
		t.Fatalf("CancelRun blocked %v on the sub-agent canceler", elapsed)
	}
	if !strings.Contains(status, "Cancelling") {
		t.Fatalf("status = %q, want the cancelling notice set before the canceler runs", status)
	}
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("the sub-agent canceler never ran")
	}
}

// The sidebar usage probe runs on a goroutine; the config and session it
// describes are UI-thread state, so the selection is resolved on the UI
// thread (UsageResolver) and the probe only touches the resolved copy.
func TestSidebarUsageResolvesOnUIThread(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "usage done"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	var fallback, resolved int
	sh := New(Options{
		App: app, SessionName: "usage-resolver", Backend: backend,
		UsageProvider: func() []UsageInfo { fallback++; return []UsageInfo{{Vendor: "fallback"}} },
		UsageResolver: func() func() []UsageInfo {
			resolved++
			return func() []UsageInfo { return []UsageInfo{{Vendor: "resolved", Balance: "1.00"}} }
		},
	})
	startRun(t, app)
	uiEval(t, app, func() bool { sh.RefreshUsage(); return true })
	waitForUI(t, app, "resolved usage shown", func() bool {
		return len(sh.sidebarUsage) > 0 && sh.sidebarUsage[0].Vendor == "resolved"
	})
	if fallback != 0 || resolved == 0 {
		t.Fatalf("fallback probes = %d, resolved = %d; the selection must be resolved on the UI thread", fallback, resolved)
	}
}
