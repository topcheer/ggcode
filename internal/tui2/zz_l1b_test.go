package tui2

import (
	"context"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

// D7 (#6235 L1 (2)): the update review's body ("Current version" / "Latest
// version") and the panel titles are translated - only the status line used
// to go through trUI, so zh users read a mixed screen.
func TestUpdatePanelLabelsLocalizedZh(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "update-review-zh", Backend: &fakeBackend{}, Language: "zh",
		OnUpdateReview: func() (UpdateReview, error) {
			return UpdateReview{CurrentVersion: "v1.0.0", LatestVersion: "v1.1.0", HasUpdate: true, Notes: "bug fixes"}, nil
		},
		OnUpdateApply: func() (string, error) { return "updated", nil },
	})
	stop := startRun(t, app)
	defer stop()

	uiEval(t, app, func() bool {
		sh.OpenUpdateReview(UpdateReview{CurrentVersion: "v1.0.0", LatestVersion: "v1.1.0", HasUpdate: true, Notes: "bug fixes"})
		return true
	})
	waitForUI(t, app, "update panel", func() bool { return sh.updatePanel != nil })

	var title, listTitle, detail string
	uiEval(t, app, func() bool {
		title = sh.updatePanel.cfg.Title
		listTitle = sh.updatePanel.cfg.ListTitle
		detail = sh.updatePanel.cfg.DetailMarkdown(nil, 0)
		return true
	})
	if title != "更新审查" || listTitle != "更新" {
		t.Fatalf("titles = %q / %q, want the zh labels", title, listTitle)
	}
	want := "## 有可用更新。\n\n当前版本：**v1.0.0**\n\n最新版本：**v1.1.0**\n\nbug fixes"
	if detail != want {
		t.Fatalf("detail = %q, want the zh body %q", detail, want)
	}
	for _, english := range []string{"Current version", "Latest version", "Update Review"} {
		if strings.Contains(detail, english) || title == english || listTitle == english {
			t.Fatalf("update review still carries the English label %q: title=%q list=%q detail=%q", english, title, listTitle, detail)
		}
	}
}

// D7 (#6235 L1b): the onboarding wizard offers the four catalog languages,
// every offered code is one the shell can render (a registered catalog or
// English), and the wizard's own normaliser keeps them intact.
func TestOnboardWizardOffersCatalogLanguages(t *testing.T) {
	var codes []string
	for _, l := range onboardLanguages {
		codes = append(codes, l.code)
	}
	if got := strings.Join(codes, ","); got != "en,zh-CN,zh-TW,ja,ko" {
		t.Fatalf("onboardLanguages codes = %q, want en, zh-CN, zh-TW, ja, ko (en first: the existing wizard tests arrow down once to 简体中文)", got)
	}
	w := &onboardWizard{}
	var itemIDs []string
	for _, item := range w.languageItems() {
		itemIDs = append(itemIDs, item.ID)
	}
	if strings.Join(itemIDs, ",") != strings.Join(codes, ",") {
		t.Fatalf("language picker items = %v, want %v", itemIDs, codes)
	}
	for _, code := range codes {
		canon, ok := CanonicalLanguage(code)
		if !ok {
			t.Fatalf("CanonicalLanguage(%q) rejected the offered code", code)
		}
		if canon != "en" {
			if _, ok := catalogs[canon]; !ok {
				t.Errorf("offered language %q resolves to %q, which has no catalog", code, canon)
			}
		}
	}
	// Same tolerance as the shell (CanonicalLanguage): zh-hk / tw are
	// Traditional Chinese, ko-kr is Korean, the L2 codes and unknowns are
	// English (the wizard has no prose for them).
	for in, want := range map[string]string{
		"zh-TW": "zh-TW", "zh_tw": "zh-TW", "zh-hk": "zh-TW", "JA": "ja", "japanese": "ja", "ko": "ko", "ko-KR": "ko",
		"zh-CN": "zh-CN", "zh": "zh-CN", "zh_Hans": "zh-CN", "en": "en", "en_US": "en", "": "en", "fr": "en",
	} {
		if got := normalizeWizardLang(in); got != want {
			t.Errorf("normalizeWizardLang(%q) = %q, want %q", in, got, want)
		}
	}
	// The picker maps to the configured language: a wizard started in ja
	// preselects ja and reports it back as cfg.Language.
	cfg := config.DefaultConfig()
	cfg.Language = "ja"
	sim := newSim(t, 100, 36)
	app, wiz := newOnboardWizard(cfg, sim)
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Choose language")
	if wiz.lang != "ja" || wiz.languageIndex() != 3 {
		t.Fatalf("wizard lang = %q index = %d, want ja preselected at index 3", wiz.lang, wiz.languageIndex())
	}
	if sel := wiz.selection(); sel == nil || sel.Language != "ja" {
		t.Fatalf("wizard selection language = %+v, want ja", sel)
	}
}

// D7 (#6235 second opinion (6), conditional on the sim): the approval
// dialog's risk line wraps to two rows in ko (77 cells) at the dialog's width
// and used to be forced into one row (Height = Px(1)), so the tail after
// "안전하게" never rendered. Both the head and the tail of the line must be on
// screen at 80x24 in ko and en, with the action rows still reachable.
func TestApprovalDialogRiskLineIsNotClipped(t *testing.T) {
	const risk = "Review the arguments before allowing. Esc denies and keeps the run safe."
	squash := func(s string) string { return strings.Join(strings.Fields(s), "") }
	for _, lang := range []string{"ko", "en"} {
		cat := langCatalog(lang)
		want := risk
		if lang != "en" {
			want = cat[risk]
		}
		sim := newSim(t, 80, 24)
		app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
		backend := &fakeBackend{info: SessionInfo{Model: "demo-model", Mode: "auto"}}
		backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
			_ = req.OnApproval(ctx, "write_file", `{"path":"a.txt","content":"x"}`)
			req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
			return nil
		}
		sh := New(Options{App: app, SessionName: "approval-clip-" + lang, Backend: backend, Language: lang})
		stop := startRun(t, app)
		defer stop()
		typeAndEnter(sim, "write files")
		waitForUI(t, app, lang+" approval opens", func() bool { return sh.approval != nil })
		waitStripped(t, app, sim, cat["esc deny · enter allow"])
		flat := squash(screenText(sim))
		runes := []rune(squash(want))
		// The sim reads double-width cells back with half-cell fragments between
		// Hangul words, so the check is on the head and the tail of the line:
		// the tail is what the second wrapped row carries - and what Px(1) used
		// to clip.
		head, tail := string(runes[:10]), string(runes[len(runes)-6:])
		if !strings.Contains(flat, head) || !strings.Contains(flat, tail) {
			t.Errorf("%s: the risk line is clipped at 80x24; head visible=%v tail %q visible=%v:\n%s",
				lang, strings.Contains(flat, head), tail, strings.Contains(flat, tail), screenText(sim))
		}
		if !strings.Contains(flat, squash(cat["esc deny · enter allow"])) {
			t.Errorf("%s: the action rows must stay on screen below the wrapped risk line:\n%s", lang, screenText(sim))
		}
	}
}

// TestNormalizeWizardLangAliasTable makes the wizard's spelling tolerance
// explicit (#6248 review item 4): normalizeWizardLang delegates to
// CanonicalLanguage (the shell's /lang rules), so the regional / underscored /
// upper-case spellings resolve to the offered codes, "zh" lands on the
// offered "zh-CN", and anything the shell cannot render is English - the
// wizard has no prose for it. Until now this was exercised only through the
// ko row of TestOnboardWizardOffersCatalogLanguages.
func TestNormalizeWizardLangAliasTable(t *testing.T) {
	cases := map[string]string{
		"":         "en",
		"   ":      "en",
		"en":       "en",
		"en_US":    "en",
		"EN-gb":    "en",
		"english":  "en",
		"zh":       "zh-CN",
		"zh-CN":    "zh-CN",
		"zh_CN":    "zh-CN",
		"zh_Hans":  "zh-CN",
		"ZH-cn":    "zh-CN",
		"chinese":  "zh-CN",
		"中文":       "zh-CN",
		"zh-TW":    "zh-TW",
		"zh_tw":    "zh-TW",
		"zh-HK":    "zh-TW",
		"zh-Hant":  "zh-TW",
		"ja":       "ja",
		"JA":       "ja",
		"japanese": "ja",
		"ko":       "ko",
		"ko-kr":    "ko",
		"KO_KR":    "ko",
		"fr":       "en", // no catalog, no wizard prose
		"de-DE":    "en",
		"klingon":  "en",
		"  ja  ":   "ja",
	}
	for in, want := range cases {
		if got := normalizeWizardLang(in); got != want {
			t.Errorf("normalizeWizardLang(%q) = %q, want %q", in, got, want)
		}
	}
	// Every offered code normalizes to itself: the picker stores what it shows.
	for _, l := range onboardLanguages {
		if got := normalizeWizardLang(l.code); got != l.code {
			t.Errorf("offered code %q normalizes to %q, want itself", l.code, got)
		}
	}
}
