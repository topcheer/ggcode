package tui2

import (
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

func TestOpenSessionsOnStartOpensNativePicker(t *testing.T) {
	sim := newSim(t, 110, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "Active", Backend: &fakeBackend{},
		OpenSessionsOnStart: true,
		Sessions: []SessionSummary{
			{ID: "s1", Title: "Active", Detail: "demo"},
			{ID: "s2", Title: "Other", Detail: "demo"},
		},
		ActiveSessionID: "s1",
	})
	startRun(t, app)
	waitText(t, app, sim, "Sessions (2)")
	if sh.sessionsPanel == nil {
		t.Fatal("native session picker did not open on startup")
	}
	sim.InjectKey(0x1b, 0, 0)
	waitForUI(t, app, "native session picker closes", func() bool { return sh.sessionsPanel == nil })
}
