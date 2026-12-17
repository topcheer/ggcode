package tui2

import (
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/config"
)

func waitWizardDone(t *testing.T, w *onboardWizard) *OnboardSelection {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		sel, done := w.outcome()
		if done {
			return sel
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("onboarding wizard did not finish")
	return nil
}

func moveDown(sim tcell.SimulationScreen, n int) {
	for i := 0; i < n; i++ {
		sim.InjectKey(tcell.KeyDown, 0, 0)
	}
}

func TestOnboardWizardPresetFlow(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Language = "en"
	cfg.DefaultMode = "supervised"
	sim := newSim(t, 100, 36)
	app, w := newOnboardWizard(cfg, sim)
	startRun(t, app)
	waitText(t, app, sim, "Choose language")
	sim.InjectKey(tcell.KeyEnter, 0, 0) // English
	waitText(t, app, sim, "Choose provider")

	// Pick the first preset with a model list so the flow reaches the model step deterministically.
	choice := 0
	presets := config.VendorPresets()
	for i, p := range presets {
		if len(p.Endpoints) > 0 && p.Endpoints[0].DefaultModel != "" {
			choice = i
			break
		}
	}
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
	sim.InjectKey(tcell.KeyEnter, 0, 0) // Save and continue
	sel := waitWizardDone(t, w)
	if sel == nil {
		t.Fatal("expected selection, got cancel")
	}
	if sel.Language != "en" || sel.Mode != "supervised" {
		t.Fatalf("selection language/mode = %q/%q", sel.Language, sel.Mode)
	}
	if sel.VendorID == "" || sel.EndpointID == "" || sel.Model == "" || sel.APIKey != "k1" {
		t.Fatalf("unexpected selection: %#v", sel)
	}
}

func TestOnboardWizardCustomProviderFlow(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Language = "en"
	sim := newSim(t, 100, 36)
	app, w := newOnboardWizard(cfg, sim)
	startRun(t, app)
	waitText(t, app, sim, "Choose language")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Choose provider")
	moveDown(sim, len(config.VendorPresets())) // Custom provider…
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Custom provider name")
	sim.InjectKeyBytes([]byte("Acme"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Custom provider protocol")
	sim.InjectKey(tcell.KeyEnter, 0, 0) // openai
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
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	sel := waitWizardDone(t, w)
	if sel == nil || sel.CustomProvider == nil {
		t.Fatalf("expected custom provider selection, got %#v", sel)
	}
	cp := sel.CustomProvider
	if cp.Name != "Acme" || cp.Protocol != "openai" || cp.BaseURL != "https://api.acme.test/v1" || cp.APIKey != "sk-acme" || cp.Model != "acme-1" {
		t.Fatalf("unexpected custom provider: %#v", cp)
	}
}

func TestOnboardWizardChineseLanguageAndCancel(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Language = "en"
	sim := newSim(t, 100, 36)
	app, w := newOnboardWizard(cfg, sim)
	startRun(t, app)
	waitText(t, app, sim, "Choose language")
	sim.InjectKey(tcell.KeyDown, 0, 0) // 简体中文
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "vendor step rendered in Chinese", func() bool {
		return w.step == owVendor && w.title() == "选择服务商"
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "back to language step", func() bool {
		return w.step == owLanguage && w.title() == "选择语言"
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	if sel := waitWizardDone(t, w); sel != nil {
		t.Fatalf("expected cancel, got %#v", sel)
	}
}
