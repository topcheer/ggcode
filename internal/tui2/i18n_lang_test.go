package tui2

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// newLangShell builds an English shell whose /lang hook records the persisted
// code, the way cmd/ggcode wires OnLanguageChange to cfg.Save.
func newLangShell(t *testing.T, name string) (*Shell, *opentui.App, tcell.SimulationScreen, *[]string) {
	t.Helper()
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var persisted []string
	sh := New(Options{
		App: app, SessionName: name, Backend: &fakeBackend{},
		OnLanguageChange: func(lang string) error { persisted = append(persisted, lang); return nil },
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	return sh, app, sim, &persisted
}

// lastEntry returns the newest transcript entry once one more than before
// has been appended.
func lastEntry(t *testing.T, app *opentui.App, sh *Shell, before int) string {
	t.Helper()
	waitForUI(t, app, "transcript entry appended", func() bool { return len(sh.entries) > before })
	return sh.entries[len(sh.entries)-1].Text
}

// TestLangSlashAcceptsCatalogLanguages: /lang <code> switches live through
// the real command path for every catalog language and alias (the registry
// maps the code back to its catalog on the next start), prints the catalog's
// confirmation sentence in the language just switched to (one key, %s = the
// language's own name - the lead-in below is hand-pinned per language so a
// catalog edit that drops the translation or changes the sentence is seen),
// and the chrome follows - the composer placeholder becomes the new
// language's catalog value, not the English key (a language dropped from the
// registry or registered with an empty catalog leaves the English
// placeholder here).
func TestLangSlashAcceptsCatalogLanguages(t *testing.T) {
	sh, app, sim, persisted := newLangShell(t, "lang-catalogs")
	for _, tc := range []struct{ typed, canon, leadIn string }{
		{"zh-TW", "zh-TW", "介面語言已切換為繁體中文"},
		{"zh-hk", "zh-TW", "介面語言已切換為繁體中文"},
		{"ja", "ja", "表示言語を日本語に切り替えました"},
		{"korean", "ko", "인터페이스 언어를 한국어(으)로 전환했습니다"},
		{"zh-CN", "zh", "界面语言已切换为中文"},
		{"es", "es", "Idioma de la interfaz: español"},
		{"pt-BR", "pt", "Idioma da interface: português"},
		{"french", "fr", "Langue de l'interface : français"},
		{"de-DE", "de", "Oberflächensprache: Deutsch"},
		{"russian", "ru", "Язык интерфейса: русский"},
		{"vi", "vi", "Ngôn ngữ giao diện: Tiếng Việt"},
		{"en", "en", "Language set to English"},
	} {
		before := len(sh.entries)
		typeAndEnter(sim, "/lang "+tc.typed)
		got := lastEntry(t, app, sh, before)
		if !strings.Contains(got, tc.leadIn) {
			t.Errorf("/lang %s: transcript line %q lacks %q", tc.typed, got, tc.leadIn)
		}
		// The real path renders exactly the catalog sentence with the language's
		// own name, and a catalog language never shows the English sentence.
		want := fmt.Sprintf(trUILang(tc.canon, languageSwitchedKey), languageSelfName[tc.canon])
		if got != want {
			t.Errorf("/lang %s: transcript line %q, want the catalog sentence %q", tc.typed, got, want)
		}
		if tc.canon != "en" && !strings.Contains(got, languageSelfName[tc.canon]) {
			t.Errorf("/lang %s: transcript line %q does not name the language (%s)", tc.typed, got, languageSelfName[tc.canon])
		}
		if sh.language != tc.canon {
			t.Errorf("/lang %s: language = %q, want %q", tc.typed, sh.language, tc.canon)
		}
		if got := (*persisted)[len(*persisted)-1]; got != tc.canon {
			t.Errorf("/lang %s persisted %q, want %q", tc.typed, got, tc.canon)
		}
		// The status prefix is translated too (zh reads "语言："), so only the
		// canonical code is pinned.
		if !strings.HasSuffix(sh.statusRaw, tc.canon) {
			t.Errorf("/lang %s: status = %q", tc.typed, sh.statusRaw)
		}
		wantPlaceholder := composerIdlePlaceholder
		if tc.canon != "en" {
			wantPlaceholder = langCatalog(tc.canon)[composerIdlePlaceholder]
			if wantPlaceholder == "" || wantPlaceholder == composerIdlePlaceholder {
				t.Errorf("/lang %s: %s catalog has no composer placeholder translation", tc.typed, tc.canon)
			}
		}
		waitForUI(t, app, tc.canon+" composer placeholder", func() bool {
			return sh.composer != nil && sh.composer.Placeholder == wantPlaceholder
		})
	}
}

// TestLanguageSwitchedMessageFitsOneLineAt80: the /lang confirmation is one
// catalog sentence per language; at 80 columns the transcript system row is
// ~76 columns wide (content margin 2), so every rendering must fit 72 display
// columns (wide CJK / Hangul runes count two). es / fr / de / pt / vi / ru
// used to wrap over two or three rows when the sentence was a hardcoded
// per-language switch; the pin is the catalog value with the language's own
// name substituted, exactly as languageSwitchedMessage renders it.
func TestLanguageSwitchedMessageFitsOneLineAt80(t *testing.T) {
	const budget = 72
	for _, lang := range append([]string{"en", "zh"}, catalogLanguages()...) {
		msg := languageSwitchedMessage(lang)
		if !strings.Contains(msg, languageSelfName[lang]) {
			t.Errorf("%s: /lang confirmation %q does not name the language", lang, msg)
		}
		if w := displayWidth(msg); w > budget {
			t.Errorf("%s: /lang confirmation is %d display columns (budget %d): %q", lang, w, budget, msg)
		} else {
			t.Logf("%s: %d columns", lang, w)
		}
		if lang != "en" {
			if msg == languageSwitchedMessage("en") {
				t.Errorf("%s: /lang confirmation is the English sentence: %q", lang, msg)
			}
			if trUILang(lang, languageSwitchedKey) == languageSwitchedKey {
				t.Errorf("%s: %q is untranslated", lang, languageSwitchedKey)
			}
		}
	}
}

// TestComposerPlaceholderFitsNarrowTerminals pins the composer hint to the
// 80-column budget (L2b a4): composerWrap padding (1 + 1) and the prompt
// ("❯" + right margin 1) leave the textarea 76 columns, and go-opentui clips
// the placeholder with textutil.Truncate. The fr value was 77 columns and lost
// its last character ("palett…"); every catalog value now fits.
func TestComposerPlaceholderFitsNarrowTerminals(t *testing.T) {
	const budget = 76 // 80 - composerWrap padding 2 - prompt 2
	if w := displayWidth(composerIdlePlaceholder); w > budget {
		t.Errorf("English composer placeholder is %d display columns (budget %d)", w, budget)
	}
	for lang, cat := range catalogs {
		v := cat[composerIdlePlaceholder]
		if v == "" {
			t.Fatalf("%s catalog has no composer placeholder translation", lang)
		}
		if w := displayWidth(v); w > budget {
			t.Errorf("%s composer placeholder is %d display columns (budget %d): %q", lang, w, budget, v)
		} else {
			t.Logf("%s: %d columns", lang, w)
		}
	}
}

// TestLangSlashUnknownCode: a code without a catalog gets the usage line
// (listing all ten languages) and leaves the language untouched. Nothing is
// pending any more, so no code is "recognised but explained".
func TestLangSlashUnknownCode(t *testing.T) {
	sh, app, sim, persisted := newLangShell(t, "lang-unknown")
	before := sh.language // "" is English for a shell that never switched
	for _, code := range []string{"klingon", "it"} {
		n := len(sh.entries)
		typeAndEnter(sim, "/lang "+code)
		if got := lastEntry(t, app, sh, n); got != "Usage: /lang en|zh|zh-TW|ja|ko|es|fr|de|ru|pt|vi" {
			t.Errorf("/lang %s: answer %q", code, got)
		}
		if sh.language != before || len(*persisted) != 0 {
			t.Fatalf("/lang %s switched language to %q (persisted %v)", code, sh.language, *persisted)
		}
	}
}

// TestLangSlashUsageLineTranslatedInZh: the usage line is a catalog key, so
// a zh shell reads it in Chinese; a catalog language such as fr is applied,
// not explained.
func TestLangSlashUsageLineTranslatedInZh(t *testing.T) {
	sh, app, sim, _ := newLangShell(t, "lang-usage-zh")
	uiEval(t, app, func() bool { sh.SetLanguage("zh"); return true })
	n := len(sh.entries)
	typeAndEnter(sim, "/lang klingon")
	if got := lastEntry(t, app, sh, n); got != zhUIStrings["Usage: /lang en|zh|zh-TW|ja|ko|es|fr|de|ru|pt|vi"] {
		t.Errorf("zh usage line = %q", got)
	}
	n = len(sh.entries)
	typeAndEnter(sim, "/lang fr")
	if got := lastEntry(t, app, sh, n); !strings.Contains(got, "français") {
		t.Errorf("zh shell /lang fr: answer %q", got)
	}
	if sh.language != "fr" {
		t.Errorf("zh shell /lang fr left language %q, want fr", sh.language)
	}
}

// TestLangListKeysTranslatedInEveryCatalog: the two keys that carry the
// language list (the /lang usage line and the settings-form error) are
// translated in every catalog - the L2 rename re-translated the L1-proofread
// zh-TW / ja / ko values as well - and the retired "coming in the next
// release" key is gone.
func TestLangListKeysTranslatedInEveryCatalog(t *testing.T) {
	for _, key := range []string{
		"Usage: /lang en|zh|zh-TW|ja|ko|es|fr|de|ru|pt|vi",
		"Language must be one of en, zh, zh-TW, ja, ko, es, fr, de, ru, pt, vi (the catalogs this interface renders).",
	} {
		if zhUIStrings[key] == key {
			t.Errorf("zh has no translation for %q", key)
		}
		for _, lang := range catalogLanguages() {
			if got := trUILang(lang, key); got == key || got == "" {
				t.Errorf("%s: %q is untranslated (%q)", lang, key, got)
			}
		}
	}
	if _, ok := zhUIStrings["%s is coming in the next release; interface languages available now: en, zh, zh-TW, ja, ko"]; ok {
		t.Error("the pending /lang line must be gone from the zh catalog")
	}
}
