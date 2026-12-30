package tui2

import "fmt"

// Per-language UI catalogs. The zh catalog (i18n_zh.go) is the reference key
// set; every other registered catalog (i18n_zh_tw.go, i18n_ja.go,
// i18n_ko.go, i18n_es.go, i18n_fr.go, i18n_de.go, i18n_ru.go, i18n_pt.go,
// i18n_vi.go) carries exactly the same keys (TestCatalogKeyParity), so trUI
// translates a label for any language with one map lookup and a language
// without a catalog renders the English key verbatim.

// catalogs maps a canonical UI language (the value stored in Shell.language
// and cfg.Language) to its complete catalog. Every catalog carries exactly the
// key set of zhUIStrings (TestCatalogKeyParity).
var catalogs = map[string]map[string]string{
	"zh":    zhUIStrings,
	"zh-TW": zhTWUIStrings,
	"ja":    jaUIStrings,
	"ko":    koUIStrings,
	"es":    esUIStrings,
	"fr":    frUIStrings,
	"de":    deUIStrings,
	"ru":    ruUIStrings,
	"pt":    ptUIStrings,
	"vi":    viUIStrings,
}

// zhFamily reports whether lang reads Chinese prose from the shared zh sources
// that are not cataloged (help document, turn digest, provider error text).
// zh-TW shares them: Simplified prose beats English until a Traditional
// variant of those sources exists.
func zhFamily(lang string) bool { return lang == "zh" || lang == "zh-TW" }

// trUI translates a fixed UI label for the active language. Unknown or
// dynamic strings pass through unchanged, which keeps provider output and
// model-generated text verbatim.
func (s *Shell) trUI(text string) string {
	if s == nil {
		return text
	}
	s.languageMu.RLock()
	lang := s.language
	s.languageMu.RUnlock()
	return trUILang(lang, text)
}

// trf localizes a format string and fills it in.
func (s *Shell) trf(format string, args ...any) string {
	return fmt.Sprintf(s.trUI(format), args...)
}

// TrUI is trUI for the host that drives a Shell from outside the package
// (cmd/ggcode sets the status line of a session switch the way the shell's
// own panels do, L2b N5): the catalog sentence for the active language, the
// key verbatim without a translation.
func (s *Shell) TrUI(text string) string { return s.trUI(text) }

// TrUILang is the language-explicit translation for hosts outside the
// package that have no Shell yet (cmd/ggcode's fleet notices before the home
// shell exists): the catalog sentence for lang, the key verbatim otherwise.
func TrUILang(lang, text string) string { return trUILang(lang, text) }

// trUILang is the language-explicit form of trUI for code that runs before a
// Shell exists (the HOME warning dialog only receives the configured code).
func trUILang(lang, text string) string {
	if translated, ok := catalogs[lang][text]; ok { // nil-map lookup is false for "en"/unknown
		return translated
	}
	return text
}

// languageSelfName is each UI language's own name - the %s of the /lang
// confirmation. A language names itself in the sentence that announces it, so
// the name is never translated (a French shell reads "中文" for zh too).
var languageSelfName = map[string]string{
	"en":    "English",
	"zh":    "中文",
	"zh-TW": "繁體中文",
	"ja":    "日本語",
	"ko":    "한국어",
	"es":    "español",
	"fr":    "français",
	"de":    "Deutsch",
	"ru":    "русский",
	"pt":    "português",
	"vi":    "Tiếng Việt",
}

// languageSwitchedKey is the /lang confirmation: one catalog sentence whose %s
// is the language's own name (languageSelfName).
const languageSwitchedKey = "Language set to %s (some panel text may remain English)."

// languageSwitchedMessage is the transcript line /lang prints after a switch:
// ONE catalog key rendered in the language just switched to, naming it by its
// own name and keeping the caveat that still applies (help prose, model output
// and provider errors stay English outside the zh family). Proofreaders edit
// the sentence in the catalogs; TestLanguageSwitchedMessageFitsOneLineAt80
// keeps every rendering on one 80-column row. A code without a catalog (never
// produced by CanonicalLanguage) gets the English sentence with its own name.
func languageSwitchedMessage(canon string) string {
	name, ok := languageSelfName[canon]
	if !ok {
		name = canon
	}
	return fmt.Sprintf(trUILang(canon, languageSwitchedKey), name)
}
