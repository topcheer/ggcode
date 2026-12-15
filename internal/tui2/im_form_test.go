package tui2

import (
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

func TestIMFormCreateEditDeleteAndExistingActions(t *testing.T) {
	sim := newSim(t, 104, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	configs := []IMAdapterConfigInfo{}
	saved := []IMAdapterConfigInfo{}
	deleted := []string{}
	sh := New(Options{
		App: app, SessionName: "im-form", Backend: &fakeBackend{},
		IMProvider: func() []IMAdapterInfo {
			out := make([]IMAdapterInfo, 0, len(configs))
			for _, c := range configs {
				out = append(out, IMAdapterInfo{Name: c.Name, Platform: c.Platform, Enabled: c.Enabled, Status: "configured"})
			}
			return out
		},
		IMConfigProvider: func() []IMAdapterConfigInfo { return append([]IMAdapterConfigInfo(nil), configs...) },
		OnIMSave: func(original string, in IMAdapterConfigInfo) error {
			saved = append(saved, in)
			if original != "" {
				for i := range configs {
					if configs[i].Name == original {
						configs[i] = in
						return nil
					}
				}
			}
			configs = append(configs, in)
			return nil
		},
		OnIMAction: func(action, name string) error {
			if action == "toggle" {
				for i := range configs {
					if configs[i].Name == name {
						configs[i].Enabled = !configs[i].Enabled
					}
				}
			}
			return nil
		},
		OnIMDelete: func(name string) error {
			deleted = append(deleted, name)
			for i := range configs {
				if configs[i].Name == name {
					configs = append(configs[:i], configs[i+1:]...)
					break
				}
			}
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/im")
	waitText(t, app, sim, "IM adapters")
	clickText(t, sim, app, "New adapter")
	waitText(t, app, sim, "New IM adapter")
	uiEval(t, app, func() bool {
		sh.imForm.name.SetValue("slack-team")
		sh.imForm.platform.SetValue("slack")
		sh.imForm.workspace.SetValue("/tmp/ws")
		sh.imForm.envNames.SetValue("SLACK_BOT_TOKEN, SLACK_APP_TOKEN")
		return true
	})
	clickText(t, sim, app, "Enabled: false")
	waitForUI(t, app, "enabled toggled", func() bool { return sh.imForm.enabled })
	clickText(t, sim, app, "Save")
	waitForUI(t, app, "im created", func() bool {
		return len(saved) == 1 && saved[0].Name == "slack-team" && saved[0].Enabled &&
			len(saved[0].EnvNames) == 2 && sh.imForm == nil
	})
	waitText(t, app, sim, "slack-team")

	clickText(t, sim, app, "Edit")
	waitText(t, app, sim, "Edit IM adapter")
	uiEval(t, app, func() bool { sh.imForm.platform.SetValue("slack"); return true })
	clickText(t, sim, app, "Save")
	waitForUI(t, app, "im updated", func() bool { return len(saved) == 2 && saved[1].Platform == "slack" })

	// Existing toggle action still works after form-driven creation.
	waitForUI(t, app, "panel reopened", func() bool { return sh.imPanel != nil })
	uiEval(t, app, func() bool { sh.imPanelAction("toggle", "slack-team"); return true })
	waitForUI(t, app, "existing disable action", func() bool { return len(configs) == 1 && !configs[0].Enabled })

	clickText(t, sim, app, "Delete")
	waitForUI(t, app, "im deleted", func() bool { return len(deleted) == 1 && len(configs) == 0 })
}
