package tui2

import "github.com/mattn/go-runewidth"

// displayWidth is the number of terminal cells a string occupies: wide runes
// (CJK, fullwidth punctuation, emoji) count two, combining marks and other
// zero-width runes zero. It is for the places tui2 sizes text by hand - the
// confirmation dialog's body height, for instance, where counting runes
// promised a Chinese line half the width it renders at and clipped it
// (#6217 follow-up). Same arithmetic as cmd/ggcode's runeWidth.
func displayWidth(s string) int {
	w := 0
	for _, r := range s {
		cw := runewidth.RuneWidth(r)
		if cw > 0 {
			w += cw
		}
	}
	return w
}
