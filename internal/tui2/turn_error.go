package tui2

import (
	"github.com/topcheer/ggcode/internal/provider"
)

// userFacingError renders a turn failure the way the legacy TUI did: through
// the provider's friendly, language-aware mapping (401/403/404/429/5xx,
// timeouts, context limits) whose raw fallback masks secrets, instead of the
// raw error text that put unmasked API keys into the transcript
// (tui2-retirement audit S1#69). Unknown errors keep their (redacted) text.
func (s *Shell) userFacingError(err error) string {
	if err == nil {
		return ""
	}
	if s == nil {
		return provider.UserFacingErrorLang(err, "en")
	}
	s.languageMu.RLock()
	lang := s.language
	s.languageMu.RUnlock()
	if zhFamily(lang) {
		return provider.UserFacingErrorLang(err, "zh-CN")
	}
	return provider.UserFacingErrorLang(err, "en")
}
