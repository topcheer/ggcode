package tui2

import (
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

func TestSettingsFormPersistsSafeFieldsAndAppliesTheme(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	current := SettingsInput{Theme: "dark", Language: "en", DefaultMode: "bypass", MaxIterations: 0, SubagentsTimeout: "0s"}
	saved := []SettingsInput{}
	sh := New(Options{
		App: app, SessionName: "settings", Backend: &fakeBackend{},
		ConfigProvider: func() []SettingInfo {
			return []SettingInfo{{Group: "ui", Key: "theme", Value: current.Theme}, {Group: "core", Key: "max_iterations", Value: "0"}}
		},
		SettingsProvider: func() SettingsInput { return current },
		OnSettingsSave: func(in SettingsInput) error {
			saved = append(saved, in)
			current = in
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/config")
	waitText(t, app, sim, "Configuration")
	clickText(t, sim, app, "Edit settings")
	waitForUI(t, app, "settings form open", func() bool { return sh.settingsForm != nil })
	uiEval(t, app, func() bool {
		sh.settingsForm.theme.SetValue("light")
		sh.settingsForm.maxIter.SetValue("7")
		sh.settingsForm.timeout.SetValue("30s")
		return true
	})
	clickText(t, sim, app, "Save")
	waitForUI(t, app, "settings saved", func() bool {
		return len(saved) == 1 && saved[0].Theme == "light" && saved[0].MaxIterations == 7 &&
			saved[0].SubagentsTimeout == "30s" && sh.themeName == "light" && sh.settingsForm == nil
	})
	waitForUI(t, app, "panel reopened", func() bool { return sh.configPanel != nil })
	clickText(t, sim, app, "Edit settings")
	waitForUI(t, app, "form prefilled", func() bool {
		return sh.settingsForm != nil && sh.settingsForm.theme.Value() == "light" && sh.settingsForm.maxIter.Value() == "7"
	})
}
