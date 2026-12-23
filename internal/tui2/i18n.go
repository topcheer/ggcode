package tui2

// Per-language UI catalogs. The zh catalog (i18n_zh.go) is the reference key
// set; every other registered catalog (i18n_zh_tw.go, i18n_ja.go,
// i18n_ko.go) carries exactly the same keys (TestCatalogKeyParity), so trUI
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
}

// pendingLanguages are real interface languages whose catalogs are not shipped
// yet (L2). /lang recognises them and says so instead of rendering English.
var pendingLanguages = map[string]bool{"es": true, "fr": true, "de": true, "ru": true, "pt": true, "vi": true}

// langCatalog returns the catalog of a canonical language. The zero value is
// nil, and a nil-map lookup is false, so English, pending and unknown codes
// all render verbatim without a special case.
func langCatalog(lang string) map[string]string { return catalogs[lang] }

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

// trUILang is the language-explicit form of trUI for code that runs before a
// Shell exists (the HOME warning dialog only receives the configured code).
func trUILang(lang, text string) string {
	if translated, ok := catalogs[lang][text]; ok { // nil-map lookup is false for "en"/unknown
		return translated
	}
	return text
}

// languageSwitchedMessage is the transcript line /lang prints after a switch.
// Each line names the language it switched to and the caveat that still
// applies to it (help prose, model output and provider errors stay English
// outside the zh family).
func languageSwitchedMessage(canon string) string {
	switch canon {
	case "zh":
		return "界面语言已切换为中文（部分面板文本仍为英文）。"
	case "zh-TW":
		return "介面語言已切換為繁體中文（部分面板文字仍為英文）。"
	case "ja":
		return "表示言語を日本語に切り替えました（一部のパネルのテキストは英語のままです）。"
	case "ko":
		return "인터페이스 언어를 한국어로 전환했습니다 (일부 패널 텍스트는 영어로 표시됩니다)."
	}
	return "Language set to English (some panel text may remain English)."
}
