package tui

import (
	"strings"
	"testing"
)

// The HOME warning renders inside a lipgloss box with a fixed width. Emoji
// variation selectors (U+FE0F) are measured as two cells by lipgloss while
// many terminals draw the sequence in one cell, shifting that line's right
// border left. Keep the title free of variation selectors.
func TestHomeWarnTitleAvoidsVariationSelector(t *testing.T) {
	for _, lang := range []Language{LangEnglish, LangZhCN} {
		title := tr(lang, "home.warn.title")
		if strings.ContainsRune(title, '\uFE0F') {
			t.Fatalf("lang %v HOME warning title contains variation selector: %q", lang, title)
		}
		if !strings.Contains(title, "HOME") {
			t.Fatalf("lang %v HOME warning title missing HOME marker: %q", lang, title)
		}
	}
}
