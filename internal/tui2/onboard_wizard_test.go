package tui2

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/go-opentui/opentui"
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

// waitWizardStep waits until the wizard is on step and its title - rendered
// in the wizard's current language - is on screen.
func waitWizardStep(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, w *onboardWizard, step owStep) {
	t.Helper()
	waitForUI(t, app, "wizard step "+strconv.Itoa(int(step)), func() bool { return w.step == step })
	waitText(t, app, sim, uiEval(t, app, w.title))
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
	// and run the preset flow to the save step. The wizard copy follows the
	// pick from the next step on (L2b f3): every later step reads the fr
	// catalog, so the waits use its values.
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
	waitWizardStep(t, app, sim, w2, owVendor)
	if got, want := uiEval(t, app, w2.title), trUILang("fr", "Choose provider"); got != want {
		t.Fatalf("vendor step title after picking Français = %q, want the fr catalog value %q", got, want)
	}
	choice := 0
	for i, p := range config.VendorPresets() {
		if len(p.Endpoints) > 0 && p.Endpoints[0].DefaultModel != "" {
			choice = i
			break
		}
	}
	moveDown(sim, choice)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitWizardStep(t, app, sim, w2, owEndpoint)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitWizardStep(t, app, sim, w2, owAPIKey)
	sim.InjectKey(tcell.KeyRune, 'k', 0)
	sim.InjectKey(tcell.KeyRune, '1', 0)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitWizardStep(t, app, sim, w2, owModel)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitWizardStep(t, app, sim, w2, owMode)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitWizardStep(t, app, sim, w2, owSummary)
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
	waitText(t, app2, sim2, "English")
	if got, want := uiEval(t, app2, w3.title), trUILang("ja", "Choose language"); got != want {
		t.Fatalf("ja wizard title = %q, want the ja catalog value %q", got, want)
	}
	if w3.lang != "ja" || w3.languageIndex() != 3 {
		t.Fatalf("wizard lang = %q index = %d, want ja preselected at index 3", w3.lang, w3.languageIndex())
	}
	if sel := w3.selection(); sel == nil || sel.Language != "ja" {
		t.Fatalf("wizard selection language = %+v, want ja", sel)
	}
}

// TestOnboardWizardRendersCatalogLanguage (L2b f3, option A): the wizard's own
// copy follows the selected language. tr consults the catalogs first, so a
// wizard started in es or ja reads its catalog on the language step (title,
// prompt and hint), zh-TW reads Traditional copy instead of the inline
// Simplified pairs, the stored Simplified code zh-CN reads the zh catalog, and
// the language picked on the first step drives the next step's copy. Reverting
// tr to the en/zh pair turns this RED.
func TestOnboardWizardRendersCatalogLanguage(t *testing.T) {
	const (
		titleKey  = "Choose language"
		promptKey = "Pick the interface language. You can change it later with /lang."
		hintKey   = "↑↓ move · enter select · esc back"
	)
	for _, lang := range []string{"es", "ja", "zh-TW"} {
		want := trUILang(lang, titleKey)
		if want == titleKey {
			t.Fatalf("%s catalog has no %q", lang, titleKey)
		}
		cfg := config.DefaultConfig()
		cfg.Language = lang
		sim := newSim(t, 100, 36)
		app, w := newOnboardWizard(cfg, sim)
		stop := startRun(t, app)
		// The simulated screen pads every wide glyph with a blank cell, so the
		// CJK titles are compared through the wizard and the screen with its
		// spaces stripped.
		waitForUI(t, app, "language step in "+lang, func() bool { return w.step == owLanguage && w.title() == want })
		if got := uiEval(t, app, w.subtitle); got != trUILang(lang, promptKey) {
			t.Errorf("%s: prompt = %q, want %q", lang, got, trUILang(lang, promptKey))
		}
		if got := uiEval(t, app, w.hint); got != trUILang(lang, hintKey) {
			t.Errorf("%s: hint = %q, want %q", lang, got, trUILang(lang, hintKey))
		}
		screen := uiText(t, app, sim)
		compact := strings.ReplaceAll(screen, " ", "")
		if !strings.Contains(compact, strings.ReplaceAll(want, " ", "")) {
			t.Errorf("%s: the catalog title %q is not on screen:\n%s", lang, want, screen)
		}
		// The language step lists the native language names (English, 简体中文,
		// ...), so only the wizard's own copy must not leak: neither the English
		// title nor the inline Simplified pair is rendered.
		if strings.Contains(screen, "Choose language") || strings.Contains(compact, "选择语言") {
			t.Errorf("%s wizard shows English or Simplified copy:\n%s", lang, screen)
		}
		stop()
	}
	// zh-TW reads Traditional copy; the Simplified pair is the fallback only.
	tw := &onboardWizard{lang: "zh-TW"}
	if got, want := tw.tr(titleKey, "选择语言"), zhTWUIStrings[titleKey]; got != want || got == "选择语言" {
		t.Errorf("zh-TW tr(%q) = %q, want the Traditional catalog value %q", titleKey, got, want)
	}
	// The stored Simplified code reads the zh catalog like the shell does.
	if got, want := (&onboardWizard{lang: "zh-CN"}).tr("Choose provider", "fallback"), zhUIStrings["Choose provider"]; got != want {
		t.Errorf("zh-CN tr = %q, want the zh catalog value %q", got, want)
	}
	// English stays English and an uncatalogued key falls back to the pair.
	if got := (&onboardWizard{lang: "en"}).tr(titleKey, "选择语言"); got != titleKey {
		t.Errorf("en tr = %q, want the key", got)
	}
	if got := (&onboardWizard{lang: "es"}).tr("not a catalog key", "回退"); got != "not a catalog key" {
		t.Errorf("es tr on an uncatalogued key = %q, want the key", got)
	}
	if got := (&onboardWizard{lang: "zh-CN"}).tr("not a catalog key", "回退"); got != "回退" {
		t.Errorf("zh-CN tr on an uncatalogued key = %q, want the zh fallback", got)
	}
	// The language picked on the first step applies to the next step: an English
	// wizard whose user picks Español renders the vendor step in Spanish.
	cfg := config.DefaultConfig()
	cfg.Language = "en"
	sim := newSim(t, 100, 36)
	app, w := newOnboardWizard(cfg, sim)
	startRun(t, app)
	waitText(t, app, sim, "Choose language")
	es := 0
	for i, l := range onboardLanguages {
		if l.code == "es" {
			es = i
		}
	}
	moveDown(sim, es)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitWizardStep(t, app, sim, w, owVendor)
	for name, got := range map[string]string{
		"title":  uiEval(t, app, w.title),
		"prompt": uiEval(t, app, w.subtitle),
		"hint":   uiEval(t, app, w.hint),
	} {
		key := map[string]string{"title": "Choose provider", "prompt": "Pick a built-in provider or configure a custom endpoint.", "hint": hintKey}[name]
		if want := trUILang("es", key); got != want {
			t.Errorf("vendor step %s after picking Español = %q, want the es catalog value %q", name, got, want)
		}
	}
	// The permission-mode descriptions are catalog keys too (they were a
	// hardcoded en/zh switch before L2b f3).
	for _, m := range onboardModes {
		for _, lang := range append([]string{"zh"}, catalogLanguages()...) {
			if _, ok := langCatalog(lang)[m.desc]; !ok {
				t.Errorf("%s catalog has no %q", lang, m.desc)
			}
		}
	}
}
