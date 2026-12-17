package tui2

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestOnboardingShowsMissingKeyAndSkip(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "model-a", Vendor: "openai", Endpoint: "main"}}
	sh := New(Options{
		App: app, SessionName: "onboard-key", Backend: backend,
		OnboardingRequired: true, ThemeName: "dark",
		ModelOptions: []ModelOption{{
			Vendor: "openai", Endpoint: "main", Model: "model-a", VendorName: "OpenAI", EndpointName: "main",
			KeyStatus: "key missing", KeyMissing: true,
		}},
	})
	startRun(t, app)
	waitForUI(t, app, "onboarding open", func() bool { return sh.onboardPanel != nil })
	waitText(t, app, sim, "key missing")
	clickText(t, sim, app, "Skip and explore")
	waitForUI(t, app, "onboarding skipped", func() bool { return sh.onboardPanel == nil })
}

func TestModelPickerWarnsOnMissingKey(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "model-a", Vendor: "openai", Endpoint: "main"}}
	called := false
	sh := New(Options{
		App: app, SessionName: "model-key", Backend: backend,
		ModelOptions: []ModelOption{{
			Vendor: "openai", Endpoint: "main", Model: "model-a", VendorName: "OpenAI", EndpointName: "main",
			KeyStatus: "key missing", KeyMissing: true,
		}},
		OnModelSwitch: func(string, string, string) error { called = true; return nil },
	})
	startRun(t, app)
	waitText(t, app, sim, "model-a")

	sim.InjectKey(tcell.KeyRune, 'm', tcell.ModAlt)
	waitText(t, app, sim, "Switch model")
	waitText(t, app, sim, "key missing")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "API key missing for OpenAI")
	waitForUI(t, app, "picker stays open", func() bool { return sh.modelOpen && !called })
}
