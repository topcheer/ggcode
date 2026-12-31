// Package uilang holds the interface-language vocabulary shared by every
// frontend (legacy TUI, tui2, plain mode) so none of them has to import
// internal/tui for it (tui2-retirement Phase 0, B2).
package uilang

import "strings"

// Language is a canonical interface language code.
type Language string

const (
	LangEnglish Language = "en"
	LangZhCN    Language = "zh-CN"
	LangJa      Language = "ja"
	LangKo      Language = "ko"
	LangEs      Language = "es"
	LangFr      Language = "fr"
	LangDe      Language = "de"
	LangRu      Language = "ru"
	LangPt      Language = "pt"
	LangVi      Language = "vi"
	LangZhTW    Language = "zh-TW"
)

// NormalizeLanguage maps a configured or typed language code (with regional
// suffixes, underscores or English names) to the canonical code; anything
// unknown is English.
func NormalizeLanguage(s string) Language {
	norm := strings.ToLower(strings.TrimSpace(s))
	if i := strings.IndexByte(norm, '.'); i >= 0 {
		norm = norm[:i]
	}
	norm = strings.ReplaceAll(norm, "_", "-")
	switch norm {
	// Underscores were replaced above, so the underscored spellings are
	// unreachable here (L8 removed the dead "zh_hans" case).
	case "zh", "zh-cn", "zh-hans", "cn", "zh-sg":
		return LangZhCN
	case "ja", "ja-jp", "japanese", "jp":
		return LangJa
	case "ko", "ko-kr", "korean", "kr":
		return LangKo
	case "es", "es-es", "spanish":
		return LangEs
	case "fr", "fr-fr", "french":
		return LangFr
	case "de", "de-de", "german":
		return LangDe
	case "ru", "ru-ru", "russian":
		return LangRu
	case "pt", "pt-br", "pt-pt", "portuguese":
		return LangPt
	case "vi", "vi-vn", "vietnamese":
		return LangVi
	case "zh-tw", "zh-hant", "zh-hk", "zh-mo", "tw":
		return LangZhTW
	default:
		return LangEnglish
	}
}
