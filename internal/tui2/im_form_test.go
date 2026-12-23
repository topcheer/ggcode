package tui2

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

func imFormFieldValue(st *imFormState, key string) string {
	for _, f := range st.fields {
		if f.spec.Key == key {
			return f.input.Value()
		}
	}
	return ""
}

func setIMFormField(st *imFormState, key, value string) bool {
	for _, f := range st.fields {
		if f.spec.Key == key {
			f.input.SetValue(value)
			return true
		}
	}
	return false
}

func TestIMPlatformDeleteActionConfirms(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	configs := []IMAdapterConfigInfo{{Name: "slack-team", Platform: "slack", Enabled: true}}
	deleted := []string{}
	sh := New(Options{
		App: app, SessionName: "im-platform-delete", Backend: &fakeBackend{},
		IMConfigProvider: func() []IMAdapterConfigInfo { return append([]IMAdapterConfigInfo(nil), configs...) },
		IMProvider: func() []IMAdapterInfo {
			return []IMAdapterInfo{{Name: "slack-team", Platform: "slack", Enabled: true, Status: "configured"}}
		},
		OnIMDelete: func(name string) error {
			deleted = append(deleted, name)
			return nil
		},
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")
	uiEval(t, app, func() bool {
		sh.OpenIMPlatformPanel("slack")
		return true
	})
	waitText(t, app, sim, "slack-team")
	waitForUI(t, app, "platform delete action ready", func() bool {
		return sh.imPanel != nil && len(sh.imPanel.buttons) > 2 && sh.imPanel.sel != nil && sh.imPanel.sel.SelectedIndex() >= 0
	})

	uiEval(t, app, func() bool {
		btn := sh.imPanel.buttons[2]
		btn.Node.EventFunc(btn.Node, &core.Event{Type: core.EventMouse, Mouse: core.MouseEvent{Action: core.MouseClick}})
		return true
	})
	waitForUI(t, app, "delete confirmation opened", func() bool { return sh.imDeleteDlg != nil })
	if len(deleted) != 0 {
		t.Fatalf("platform Delete action deleted before confirmation: %v", deleted)
	}
	clickText(t, sim, app, "Cancel")
	waitForUI(t, app, "delete confirmation cancelled", func() bool {
		return sh.imDeleteDlg == nil && len(deleted) == 0
	})
}

func TestIMPlatformWizardCreateEditDeleteAndExistingActions(t *testing.T) {
	sim := newSim(t, 104, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	configs := []IMAdapterConfigInfo{}
	saved := []IMAdapterConfigInfo{}
	deleted := []string{}
	bindActions := []string{}
	qrShown := ""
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
		OnIMSave: func(original string, in IMAdapterConfigInfo) (IMSaveResult, error) {
			saved = append(saved, in)
			if original != "" {
				for i := range configs {
					if configs[i].Name == original {
						configs[i] = in
						return IMSaveResult{}, nil
					}
				}
			}
			configs = append(configs, in)
			return IMSaveResult{}, nil
		},
		OnIMQR: func(name string) (IMQRSource, error) {
			qrShown = name
			return IMQRSource{Kind: IMQRContact, Platform: "Slack", QR: "IM-QR-LINE", URI: "https://discord.com/users/123", Hint: "Scan to open the chat"}, nil
		},
		OnIMAction: func(action, name string) (int, error) {
			switch action {
			case "toggle":
				for i := range configs {
					if configs[i].Name == name {
						configs[i].Enabled = !configs[i].Enabled
					}
				}
			}
			return 1, nil
		},
		OnIMBind: func(name string) error {
			bindActions = append(bindActions, "bind:"+name)
			return nil
		},
		OnIMRebind: func(name string) error {
			bindActions = append(bindActions, "rebind:"+name)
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
	typeAndEnter(sim, "/slack")
	waitText(t, app, sim, "IM adapters")
	sim.InjectKey(tcell.KeyRune, 'n', 0)
	waitText(t, app, sim, "Setup Slack")
	waitForUI(t, app, "platform form open", func() bool { return sh.imForm != nil && sh.imForm.platform.ID == "slack" })
	uiEval(t, app, func() bool {
		sh.imForm.name.SetValue("slack-team")
		sh.imForm.workspace.SetValue("/tmp/ws")
		setIMFormField(sh.imForm, "bot_token", "xoxb-test")
		setIMFormField(sh.imForm, "app_token", "xapp-test")
		return true
	})
	clickText(t, sim, app, "Save & connect")
	waitForUI(t, app, "im created", func() bool {
		return len(saved) == 1 && saved[0].Name == "slack-team" && saved[0].Enabled &&
			saved[0].Extra["bot_token"] == "xoxb-test" && saved[0].Extra["app_token"] == "xapp-test" && sh.imForm == nil
	})
	waitText(t, app, sim, "slack-team")

	clickText(t, sim, app, "Edit")
	waitForUI(t, app, "edit form open", func() bool { return sh.imForm != nil && sh.imForm.platform.ID == "slack" })
	uiEval(t, app, func() bool {
		sh.imForm.workspace.SetValue("/tmp/ws2")
		// Secret left blank must preserve the existing token.
		setIMFormField(sh.imForm, "bot_token", "")
		return true
	})
	clickText(t, sim, app, "Save & connect")
	waitForUI(t, app, "im updated", func() bool {
		return len(saved) == 2 && saved[1].Workspace == "/tmp/ws2" && saved[1].Extra["bot_token"] == "xoxb-test"
	})

	waitForUI(t, app, "panel reopened", func() bool { return sh.imPanel != nil })
	uiEval(t, app, func() bool { sh.imPanelAction("toggle", "slack-team"); return true })
	waitForUI(t, app, "existing disable action", func() bool { return len(configs) == 1 && !configs[0].Enabled })

	clickText(t, sim, app, "Show QR")
	waitForUI(t, app, "IM QR shown", func() bool {
		return qrShown == "slack-team" && sh.qrDlg != nil
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "IM QR closed", func() bool { return sh.qrDlg == nil })

	clickText(t, sim, app, "Bind workspace")
	waitForUI(t, app, "bind action", func() bool { return len(bindActions) == 1 && bindActions[0] == "bind:slack-team" })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "pairing dialog closed", func() bool { return sh.imPairing == nil })

	clickText(t, sim, app, "Delete adapter")
	waitText(t, app, sim, "Remove slack-team?")
	clickText(t, sim, app, "Delete permanently")
	waitForUI(t, app, "im deleted", func() bool { return len(deleted) == 1 && len(configs) == 0 })
}
