package tui2

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestStatsDialogAndConfigPanel(t *testing.T) {
	sim := newSim(t, 110, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "stats-config", Backend: &fakeBackend{},
		StatsProvider: func() string {
			return "# Session metrics\n\n| Metric | Value |\n|---|---|\n| Turns | 3 |\n| Tool calls | 2 (0 failed, 0%) |\n\n## Recent turns\n\n- **#2** · ttft 120ms · 1.40s · think 300ms · 1 tools"
		},
		ConfigProvider: func() []SettingInfo {
			return []SettingInfo{
				{Group: "core", Key: "model", Value: "demo-model"},
				{Group: "provider", Key: "base_url", Value: "http://localhost:1234/v1"},
				{Group: "stream", Key: "fps", Value: "15"},
			}
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/stats")
	waitText(t, app, sim, "Session stats")
	waitText(t, app, sim, "Turns")
	waitText(t, app, sim, "Recent turns")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "stats closed", func() bool { return !sh.statsOpen })
	waitForUI(t, app, "focus after stats", func() bool { return app.Focused() == sh.composer.Node })

	typeAndEnter(sim, "/config")
	waitText(t, app, sim, "Configuration")
	waitText(t, app, sim, "core.model")
	waitText(t, app, sim, "demo-model")
	waitText(t, app, sim, "value: demo-model")
	sim.InjectKeyBytes([]byte("fps"))
	waitForUI(t, app, "config filter", func() bool {
		return sh.configPanel != nil && len(sh.configPanel.sel.Items) == 1
	})
	waitText(t, app, sim, "stream.fps")
	waitText(t, app, sim, "value: 15")
	// Copy value footer action is available and clickable.
	clickText(t, sim, app, "Copy value")
	waitForUI(t, app, "config still open after copy", func() bool { return sh.configPanel != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "config closed", func() bool { return sh.configPanel == nil })
	waitForUI(t, app, "focus after config", func() bool { return app.Focused() == sh.composer.Node })
}
