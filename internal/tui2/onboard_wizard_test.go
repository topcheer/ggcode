package tui2

import (
	"strings"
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

// TestOnboardWizardOffersCatalogLanguages: the language step lists every
// catalog language under its native name (the two original rows first, so
// the existing flows keep their key positions), configured aliases land on
// their row, and picking "Français" through the real form path persists
// "fr" - a code the shell can render.
func TestOnboardWizardOffersCatalogLanguages(t *testing.T) {
	w := &onboardWizard{}
	var ids, names []string
	for _, it := range w.languageItems() {
		ids = append(ids, it.ID)
		names = append(names, it.Label)
	}
	if got, want := strings.Join(ids, ","), "en,zh-CN,zh-TW,ja,ko,es,fr,de,ru,pt,vi"; got != want {
		t.Fatalf("wizard language codes = %s, want %s", got, want)
	}
	if got, want := strings.Join(names, ","), "English,简体中文,繁體中文,日本語,한국어,Español,Français,Deutsch,Русский,Português,Tiếng Việt"; got != want {
		t.Fatalf("wizard language names = %s, want %s", got, want)
	}
	// Every offered code is one the shell can render (D7's check, kept): a
	// registered catalog or English.
	for _, it := range w.languageItems() {
		canon, ok := CanonicalLanguage(it.ID)
		if !ok {
			t.Fatalf("CanonicalLanguage(%q) rejected the offered code", it.ID)
		}
		if canon != "en" {
			if _, ok := catalogs[canon]; !ok {
				t.Errorf("offered language %q resolves to %q, which has no catalog", it.ID, canon)
			}
		}
	}
	for in, want := range map[string]string{"pt-BR": "pt", "pt": "pt", "zh": "zh-CN", "zh-Hant": "zh-TW", "es-ES": "es", "french": "fr", "en-us": "en", "klingon": "en", "": "en"} {
		if got := normalizeWizardLang(in); got != want {
			t.Errorf("normalizeWizardLang(%q) = %q, want %q", in, got, want)
		}
	}
	// Real form path: open the wizard, move the picker to "Français", confirm,
	// and run the preset flow to the save step (the wizard copy is English for
	// fr, as for every non-zh language).
	cfg := config.DefaultConfig()
	cfg.Language = "en"
	sim := newSim(t, 100, 36)
	app, w2 := newOnboardWizard(cfg, sim)
	startRun(t, app)
	waitText(t, app, sim, "Choose language")
	waitText(t, app, sim, "Français")
	fr := 0
	for i, l := range onboardLanguages {
		if l.code == "fr" {
			fr = i
		}
	}
	moveDown(sim, fr)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Choose provider")
	choice := 0
	for i, p := range config.VendorPresets() {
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
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	sel := waitWizardDone(t, w2)
	if sel == nil {
		t.Fatal("expected selection, got cancel")
	}
	if sel.Language != "fr" {
		t.Fatalf("selection language = %q, want fr", sel.Language)
	}
	if canon, ok := CanonicalLanguage(sel.Language); !ok || canon != "fr" {
		t.Fatalf("the persisted wizard code %q is not renderable (CanonicalLanguage = %q, %v)", sel.Language, canon, ok)
	}
	// A wizard started in a configured catalog language preselects its row
	// (D7's check, kept): ja is the fourth row.
	cfg2 := config.DefaultConfig()
	cfg2.Language = "ja"
	sim2 := newSim(t, 100, 36)
	app2, w3 := newOnboardWizard(cfg2, sim2)
	stop2 := startRun(t, app2)
	defer stop2()
	waitText(t, app2, sim2, "Choose language")
	if w3.lang != "ja" || w3.languageIndex() != 3 {
		t.Fatalf("wizard lang = %q index = %d, want ja preselected at index 3", w3.lang, w3.languageIndex())
	}
	if sel := w3.selection(); sel == nil || sel.Language != "ja" {
		t.Fatalf("wizard selection language = %+v, want ja", sel)
	}
}
