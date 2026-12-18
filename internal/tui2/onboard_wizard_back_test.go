package tui2

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/go-opentui/opentui"
)

// pressBack sends Esc and waits for the wizard to step back one screen, the
// way a user abandons the current path.
func pressBack(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, w *onboardWizard) {
	t.Helper()
	before := uiEval(t, app, func() int { return len(w.history) })
	sim.InjectKey(tcell.KeyEscape, 0, 0)
	waitForUI(t, app, "wizard to step back", func() bool { return len(w.history) < before })
}

// firstPresetWithDefaultModel returns the vendor-list index of the first
// built-in preset whose flow reaches the model step deterministically.
func firstPresetWithDefaultModel() int {
	for i, p := range config.VendorPresets() {
		if len(p.Endpoints) > 0 && p.Endpoints[0].DefaultModel != "" {
			return i
		}
	}
	return 0
}

// A user who walked the custom-provider path up to the review screen, went
// back with Esc and picked a built-in vendor instead must get that vendor
// (and the key they typed) saved. The wizard used to keep the abandoned
// custom provider around, so selection() took the custom branch: VendorID ""
// and APIKey "" were written and the review still showed "Acme".
func TestOnboardWizardBackFromCustomToPresetSavesPreset(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Language = "en"
	cfg.DefaultMode = "supervised"
	sim := newSim(t, 100, 36)
	app, w := newOnboardWizard(cfg, sim)
	startRun(t, app)
	waitText(t, app, sim, "Choose language")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Choose provider")

	// Custom provider all the way to the review screen.
	moveDown(sim, len(config.VendorPresets()))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Custom provider name")
	sim.InjectKeyBytes([]byte("Acme"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Custom provider protocol")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Custom provider base URL")
	sim.InjectKeyBytes([]byte("https://api.acme.test/v1"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Custom provider API key")
	sim.InjectKeyBytes([]byte("sk-acme"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Custom provider model")
	sim.InjectKeyBytes([]byte("acme-1"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Permission mode")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Review and save")
	if got := uiEval(t, app, func() string { return w.summaryText() }); !strings.Contains(got, "Acme") {
		t.Fatalf("custom review should show the custom provider, got %q", got)
	}

	// Change of mind: Esc back to the provider list.
	for i := 0; i < 7; i++ {
		pressBack(t, app, sim, w)
	}
	waitText(t, app, sim, "Choose provider")

	// Pick a built-in vendor and type a key like any first-run user.
	choice := firstPresetWithDefaultModel()
	moveDown(sim, choice)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Choose endpoint")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Paste the API key")
	sim.InjectKey(tcell.KeyRune, 'k', 0)
	sim.InjectKey(tcell.KeyRune, '1', 0)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Choose model")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Permission mode")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Review and save")
	summary := uiEval(t, app, func() string { return w.summaryText() })
	if strings.Contains(summary, "Acme") || strings.Contains(summary, "api.acme.test") {
		t.Fatalf("review still shows the abandoned custom provider: %q", summary)
	}
	want := config.VendorPresets()[choice]
	if !strings.Contains(summary, want.ID) && !strings.Contains(summary, want.DisplayName) {
		t.Fatalf("review should name the chosen vendor %q, got %q", want.ID, summary)
	}
	sim.InjectKey(tcell.KeyEnter, 0, 0) // Save and continue

	sel := waitWizardDone(t, w)
	if sel == nil {
		t.Fatal("expected selection, got cancel")
	}
	if sel.CustomProvider != nil {
		t.Fatalf("abandoned custom provider leaked into the selection: %#v", sel.CustomProvider)
	}
	if sel.VendorID != want.ID || sel.EndpointID == "" || sel.APIKey != "k1" {
		t.Fatalf("selection = %#v, want vendor %q with the typed key", sel, want.ID)
	}
}

// The reverse switch (built-in vendor first, then Custom) must not leak the
// typed built-in API key into the custom provider's review either.
func TestOnboardWizardBackFromPresetToCustomDropsPresetKey(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Language = "en"
	sim := newSim(t, 100, 36)
	app, w := newOnboardWizard(cfg, sim)
	startRun(t, app)
	waitText(t, app, sim, "Choose language")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Choose provider")

	moveDown(sim, firstPresetWithDefaultModel())
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Choose endpoint")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Paste the API key")
	sim.InjectKey(tcell.KeyRune, 'k', 0)
	sim.InjectKey(tcell.KeyRune, '1', 0)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Choose model")
	pressBack(t, app, sim, w) // model -> api key
	pressBack(t, app, sim, w) // api key -> endpoint
	pressBack(t, app, sim, w) // endpoint -> vendor
	waitText(t, app, sim, "Choose provider")

	moveDown(sim, len(config.VendorPresets()))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Custom provider name")
	sim.InjectKeyBytes([]byte("Acme"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Custom provider protocol")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Custom provider base URL")
	sim.InjectKeyBytes([]byte("https://api.acme.test/v1"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Custom provider API key")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Custom provider model")
	sim.InjectKeyBytes([]byte("acme-1"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Permission mode")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Review and save")
	summary := uiEval(t, app, func() string { return w.summaryText() })
	if !strings.Contains(summary, "Acme") || strings.Contains(summary, "(new key)") {
		t.Fatalf("custom review should show Acme with the key unchanged, got %q", summary)
	}
	if got := uiEval(t, app, func() string { return w.vendor.ID }); got != "" {
		t.Fatalf("stale built-in vendor %q survived the switch to custom", got)
	}
	sim.InjectKey(tcell.KeyEnter, 0, 0)

	sel := waitWizardDone(t, w)
	if sel == nil || sel.CustomProvider == nil {
		t.Fatalf("expected custom provider selection, got %#v", sel)
	}
	if sel.VendorID != "" || sel.APIKey != "" {
		t.Fatalf("stale built-in selection leaked: %#v", sel)
	}
	if sel.CustomProvider.APIKey != "" {
		t.Fatalf("built-in key must not become the custom provider key: %#v", sel.CustomProvider)
	}
}
