package tui2

import (
	"strings"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

func TestLifecycleSlashCommandsWireRuntimeCallbacks(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var started, stopped, restarted, debugRestart bool
	var updateResult string
	var updateApplied bool
	sh := New(Options{
		App: app, SessionName: "lifecycle", Backend: &fakeBackend{},
		OnWebUIURL: func() string { return "http://127.0.0.1:9999#token=tok" },
		OnShareStart: func() (string, error) {
			started = true
			return "https://share.example/#token=tok", nil
		},
		OnShareStop: func() error { stopped = true; return nil },
		OnShareStatus: func() string {
			if started && !stopped {
				return "https://share.example/#token=tok"
			}
			return ""
		},
		OnRestart: func(debug bool) { restarted, debugRestart = true, debug },
		OnUpdateCheck: func() (string, error) {
			updateResult = "ggcode is up to date (dev)"
			return updateResult, nil
		},
		OnUpdateApply: func() (string, error) {
			updateApplied = true
			return "Update v1.2.3 prepared; restarting ggcode…", nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/webui")
	waitForUI(t, app, "webui reported", func() bool {
		return strings.Contains(strings.Join(entriesText(sh), "\n"), "WebUI: http://127.0.0.1:9999#token=tok")
	})

	typeAndEnter(sim, "/share")
	waitForUI(t, app, "share started", func() bool {
		return started && strings.Contains(strings.Join(entriesText(sh), "\n"), "Share URL: https://share.example/#token=tok")
	})

	typeAndEnter(sim, "/share status")
	waitForUI(t, app, "share status", func() bool {
		return strings.Contains(strings.Join(entriesText(sh), "\n"), "Share status: https://share.example")
	})

	typeAndEnter(sim, "/unshare")
	waitForUI(t, app, "share stopped", func() bool {
		return stopped && strings.Contains(strings.Join(entriesText(sh), "\n"), "Share tunnel stopped")
	})

	typeAndEnter(sim, "/restart debug")
	waitForUI(t, app, "restart callback", func() bool {
		return restarted && debugRestart && strings.Contains(strings.Join(entriesText(sh), "\n"), "Restarting ggcode... (debug mode enabled)")
	})

	typeAndEnter(sim, "/update")
	waitForUI(t, app, "update apply callback", func() bool {
		return updateApplied && strings.Contains(strings.Join(entriesText(sh), "\n"), "Update v1.2.3 prepared")
	})
	typeAndEnter(sim, "/update check")
	waitForUI(t, app, "update check callback", func() bool {
		return updateResult != "" && strings.Contains(strings.Join(entriesText(sh), "\n"), "ggcode is up to date (dev)")
	})
}

func entriesText(sh *Shell) []string {
	out := make([]string, 0, len(sh.entries))
	for _, e := range sh.entries {
		out = append(out, e.Text)
	}
	return out
}
