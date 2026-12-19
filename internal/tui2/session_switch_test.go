package tui2

import (
	"errors"
	"strings"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

// When the host cannot activate the selected session the sidebar/header must
// return to the session the backend still serves, and remote callers (WebUI)
// get the cause instead of a generic "not available".
func TestSessionSwitchFailureRollsBackSelection(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	fake := &fakeBackend{}
	var failWith error
	sh := New(Options{App: app, SessionName: "switch", Backend: fake})
	sh.opts.OnSessionSelect = func(id string) error {
		if failWith != nil {
			return failWith
		}
		return nil
	}
	sh.SetSessions([]SessionSummary{{ID: "a", Title: "Alpha"}, {ID: "b", Title: "Beta"}}, "a")
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	if err := sh.RequestSessionSwitch("b"); err != nil {
		t.Fatalf("switch to b failed: %v", err)
	}
	if got := uiEval(t, app, func() string { return sh.activeSess }); got != "b" {
		t.Fatalf("active session = %q after a successful switch, want b", got)
	}

	failWith = errors.New("store offline")
	err := sh.RequestSessionSwitch("a")
	if err == nil || !strings.Contains(err.Error(), "store offline") {
		t.Fatalf("switch error = %v, want the host's cause", err)
	}
	if got := uiEval(t, app, func() string { return sh.activeSess }); got != "b" {
		t.Fatalf("active session = %q after a failed switch, want the UI rolled back to b", got)
	}
	waitText(t, app, sim, "Session switch failed")

	// Once the host recovers the same switch succeeds again.
	failWith = nil
	if err := sh.RequestSessionSwitch("a"); err != nil {
		t.Fatalf("retry after recovery failed: %v", err)
	}
	if got := uiEval(t, app, func() string { return sh.activeSess }); got != "a" {
		t.Fatalf("active session = %q after recovery, want a", got)
	}
}
