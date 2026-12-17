package tui2

import "strings"

// applyTheme reports the active theme or persists a new theme preference
// through OnThemeSelect (applied on next start).
func (s *Shell) applyTheme(arg string) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		cur := s.themeName
		if cur == "" {
			cur = "dark"
		}
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Theme: " + cur + ". Available: dark, light, high-contrast. Use /theme <name> to select."}, true)
		s.SetStatus("Theme: " + cur)
		return
	}
	canon, ok := CanonicalThemeName(arg)
	if !ok {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Unknown theme: " + arg + " (available: dark, light, high-contrast)"}, true)
		s.SetStatus("Unknown theme")
		return
	}
	if s.opts.OnThemeSelect == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Theme setting is unavailable in this session."}, true)
		s.SetStatus("Theme unavailable")
		return
	}
	if err := s.opts.OnThemeSelect(canon); err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Failed to save theme: " + err.Error()}, true)
		s.SetStatus("Theme save failed")
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: "Theme saved: " + canon + ". Restart ggcode to apply."}, true)
	s.SetStatus("Theme saved: " + canon)
}
