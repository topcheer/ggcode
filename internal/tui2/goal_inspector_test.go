package tui2

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestGoalDialogAndInspectorHubOpenPanels(t *testing.T) {
	sim := newSim(t, 112, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "goal-inspector", Backend: &fakeBackend{},
		GoalProvider: func() string {
			return "# Goal graph\n\n1/2 nodes complete\n\n- [>] **Ship TUI** `goal` · in_progress\n  - next: finish panels\n  - [x] **History tool calls** `milestone` · done"
		},
		ConfigProvider: func() []SettingInfo {
			return []SettingInfo{{Group: "core", Key: "model", Value: "demo-model"}}
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/goal")
	waitText(t, app, sim, "Goal graph")
	waitText(t, app, sim, "Ship TUI")
	waitText(t, app, sim, "finish panels")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "goal closed", func() bool { return !sh.goalOpen })
	waitForUI(t, app, "focus after goal", func() bool { return app.Focused() == sh.composer.Node })

	typeAndEnter(sim, "/inspector")
	waitText(t, app, sim, "Panels (23)") // /inbox joined the hub (U2), /connect followed (U5 F3), /pc followed (A9)
	waitText(t, app, sim, "MCP servers")
	sim.InjectKeyBytes([]byte("configuration"))
	waitForUI(t, app, "inspector filter", func() bool {
		return sh.inspectorPanel != nil && len(sh.inspectorPanel.sel.Items) == 1
	})
	waitText(t, app, sim, "Configuration")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "config opened from inspector", func() bool {
		return sh.inspectorPanel == nil && sh.configPanel != nil
	})
	waitText(t, app, sim, "core.model")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "config closed", func() bool { return sh.configPanel == nil })
	waitForUI(t, app, "focus after inspector panel", func() bool { return app.Focused() == sh.composer.Node })
}
