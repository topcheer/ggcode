package tui2

import (
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestUsagePanelAsyncRefreshAndDetails(t *testing.T) {
	sim := newSim(t, 108, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	calls := 0
	sh := New(Options{
		App: app, SessionName: "usage", Backend: &fakeBackend{},
		UsageProvider: func() []UsageInfo {
			mu.Lock()
			calls++
			mu.Unlock()
			return []UsageInfo{{
				Vendor: "deepseek", Balance: "42.50",
				Windows: []UsageWindowInfo{{Label: "5h", UsedPercent: 35, ResetsAt: "12-15 18:00"}, {Label: "week", UsedPercent: 70}},
				Source:  "api",
			}}
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/usage")
	waitText(t, app, sim, "Vendor usage")
	waitText(t, app, sim, "deepseek")
	waitText(t, app, sim, "balance: 42.50")
	waitText(t, app, sim, "5h")
	waitText(t, app, sim, "35%")
	waitText(t, app, sim, "resets 12-15 18:00")
	waitForUI(t, app, "first usage fetch", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return calls == 1
	})
	// Refresh regenerates quota via footer action.
	clickText(t, sim, app, "Refresh")
	waitForUI(t, app, "refresh usage", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return calls == 2
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "usage closed", func() bool { return sh.usagePanel == nil })
	waitForUI(t, app, "focus after usage", func() bool { return app.Focused() == sh.composer.Node })
}
