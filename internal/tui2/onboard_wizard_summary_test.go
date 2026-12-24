package tui2

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// walkToSummaryStep runs the preset flow to the review screen with the wizard
// copy in lang, typing a key so every review row carries a value. It returns
// the mode step's frame, where the picker shows the mode labels.
func walkToSummaryStep(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, w *onboardWizard, lang string) wizardFrame {
	t.Helper()
	walkToAPIKeyStep(t, app, sim, w, lang)
	sim.InjectKey(tcell.KeyRune, 'k', 0)
	sim.InjectKey(tcell.KeyRune, '1', 0)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitStep(t, app, w, owModel)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitStep(t, app, w, owMode)
	mode := captureWizardFrame(t, app, sim, w)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitStep(t, app, w, owSummary)
	return mode
}

// containsRunesInOrder reports whether every rune of want occurs in s in that
// order. The sim reports the trailing cell of a wide glyph with whatever the
// previous frame left there, so a CJK phrase on screen is matched as a
// subsequence of its row rather than as a substring.
func containsRunesInOrder(s, want string) bool {
	runes := []rune(s)
	next := 0
	for _, r := range []rune(want) {
		found := false
		for ; next < len(runes); next++ {
			if runes[next] == r {
				found = true
				next++
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// rowsOf joins the screen rows a node covers in f.
func (f wizardFrame) rowsOf(r core.Rect) string {
	if r.Empty() || r.Y < 0 || r.Bottom() > len(f.rows) {
		return ""
	}
	return strings.Join(f.rows[r.Y:r.Bottom()], "\n")
}

// compactScreen is f's text with every blank removed (the sim pads wide
// glyphs with one) and the wanted phrase matched as a subsequence of it.
func (f wizardFrame) shows(r core.Rect, want string) bool {
	return containsRunesInOrder(strings.ReplaceAll(f.rowsOf(r), " ", ""), strings.ReplaceAll(want, " ", ""))
}

// summaryRow reports whether the multi-line summary carries row as a whole
// line.
func summaryRow(summary, row string) bool {
	for _, line := range strings.Split(summary, "\n") {
		if line == row {
			return true
		}
	}
	return false
}

// TestOnboardWizardSummaryShowsLabelsNotIds (L2b F1 N5): the review names the
// chosen permission mode by the catalog label the picker shows ("Supervised"
// / "监督模式" / "監督モード" ...) and the language by the native name the
// picker lists (English, 简体中文, 日本語 ...), never by the stored ids
// ("supervised", "zh-CN"). The picker's own label is the same catalog label;
// before this change both the picker row and the review printed the raw id.
// Mutation: the review back to w.mode / w.lang -> every language RED.
func TestOnboardWizardSummaryShowsLabelsNotIds(t *testing.T) {
	for _, lang := range []string{"zh-CN", "en", "ja"} {
		t.Run(lang, func(t *testing.T) {
			catalogLang := wizardCatalogLang(lang)
			wantLang := onboardLanguageName(lang)
			wantMode := trUILang(catalogLang, "Supervised")
			if wantMode == "Supervised" && catalogLang != "en" {
				t.Fatalf("%s catalog has no translation for %q", catalogLang, "Supervised")
			}
			modeKey, langKey := trUILang(catalogLang, "Mode"), trUILang(catalogLang, "Language")

			cfg := config.DefaultConfig()
			cfg.Language = "en"
			cfg.DefaultMode = "supervised"
			sim := newSim(t, 100, 36)
			app, w := newOnboardWizard(cfg, sim)
			startRun(t, app)
			modeStep := walkToSummaryStep(t, app, sim, w, lang)

			// The picker labels the mode by its catalog name; the raw id is
			// nowhere in the mode step.
			if !modeStep.shows(modeStep.card, wantMode) {
				t.Errorf("%s: the mode picker does not show the label %q:\n%s", lang, wantMode, modeStep.rowsOf(modeStep.card))
			}
			if strings.Contains(modeStep.rowsOf(modeStep.card), "supervised") {
				t.Errorf("%s: the mode picker shows the raw id:\n%s", lang, modeStep.rowsOf(modeStep.card))
			}

			// The review text: "<Mode label>: <mode label>" and "<Language
			// label>: <native name>" as whole rows, and no row naming an id.
			summary := uiEval(t, app, func() string { return w.summaryText() })
			for _, row := range []string{modeKey + ": " + wantMode, langKey + ": " + wantLang} {
				if !summaryRow(summary, row) {
					t.Errorf("%s: the review lacks the row %q:\n%s", lang, row, summary)
				}
			}
			for _, raw := range []string{modeKey + ": supervised", modeKey + ": bypass", langKey + ": " + lang} {
				if summaryRow(summary, raw) {
					t.Errorf("%s: the review prints the raw id row %q:\n%s", lang, raw, summary)
				}
			}
			if strings.Contains(summary, "supervised") || strings.Contains(summary, "bypass") || strings.Contains(summary, "zh-CN") {
				t.Errorf("%s: the review leaks a raw id:\n%s", lang, summary)
			}

			// And on screen, which is what the user reads: the summary node's
			// rows carry the label and the native name, not the ids.
			frame := captureWizardFrame(t, app, sim, w)
			if frame.summary.Empty() {
				t.Fatalf("%s: the review has no summary node in the frame", lang)
			}
			for _, want := range []string{wantMode, wantLang} {
				if !frame.shows(frame.summary, want) {
					t.Errorf("%s: the review on screen lacks %q:\n%s", lang, want, frame.rowsOf(frame.summary))
				}
			}
			for _, raw := range []string{"supervised", "bypass", "zh-CN"} {
				if strings.Contains(frame.rowsOf(frame.summary), raw) {
					t.Errorf("%s: the review on screen leaks the raw id %q:\n%s", lang, raw, frame.rowsOf(frame.summary))
				}
			}
		})
	}
}

// TestOnboardWizardLabelHelpers pins the two lookups the review relies on:
// modeLabel is the catalog's name for the mode in every language and the
// stored value for a mode the wizard does not list; onboardLanguageName is
// the picker's native name for every offered row (never the code) and the
// code for an unoffered one, so a review row can never be empty.
func TestOnboardWizardLabelHelpers(t *testing.T) {
	for _, lang := range append([]string{"zh-CN"}, catalogLanguages()...) {
		w := &onboardWizard{lang: lang, mode: "bypass"}
		want := trUILang(wizardCatalogLang(lang), "Bypass")
		if got := w.modeLabel(); got != want {
			t.Errorf("%s: modeLabel(bypass) = %q, want the catalog label %q", lang, got, want)
		}
	}
	if got := (&onboardWizard{lang: "en", mode: "plan"}).modeLabel(); got != "plan" {
		t.Errorf("modeLabel(unlisted mode) = %q, want the stored value", got)
	}
	for code, want := range map[string]string{"en": "English", "zh-CN": "简体中文", "zh-TW": "繁體中文", "ja": "日本語", "ko": "한국어", "es": "Español", "fr": "Français", "de": "Deutsch", "ru": "Русский", "pt": "Português", "vi": "Tiếng Việt"} {
		if got := onboardLanguageName(code); got != want || got == code {
			t.Errorf("onboardLanguageName(%q) = %q, want the native name %q", code, got, want)
		}
	}
	if got := onboardLanguageName("klingon"); got != "klingon" {
		t.Errorf("onboardLanguageName(unlisted code) = %q, want the code", got)
	}
}
