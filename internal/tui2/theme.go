package tui2

import (
	"strings"

	"github.com/topcheer/go-opentui/core"
)

// Theme holds the 256-color palette used by the opentui shell. Keeping colors
// centralized makes contrast tuning and future light themes straightforward.
type Theme struct {
	Bg         core.Color
	Panel      core.Color
	Surface    core.Color
	Hover      core.Color
	Border     core.Color
	Text       core.Color
	Muted      core.Color
	Accent     core.Color
	AccentSoft core.Color
	Success    core.Color
	Warning    core.Color
	Danger     core.Color
	Thinking   core.Color
	Cyan       core.Color
	CodeBg     core.Color
}

// DefaultTheme is a calm dark palette tuned for long terminal sessions.
func DefaultTheme() Theme {
	return Theme{
		Bg:         core.Palette(235),
		Panel:      core.Palette(236),
		Surface:    core.Palette(237),
		Hover:      core.Palette(238),
		Border:     core.Palette(240),
		Text:       core.Palette(252),
		Muted:      core.Palette(245),
		Accent:     core.Palette(75),
		AccentSoft: core.Palette(24),
		Success:    core.Palette(78),
		Warning:    core.Palette(220),
		Danger:     core.Palette(203),
		Thinking:   core.Palette(141),
		Cyan:       core.Palette(80),
		CodeBg:     core.Palette(236),
	}
}

// LightTheme is a light-background palette for daytime or light terminals.
func LightTheme() Theme {
	return Theme{
		Bg:         core.Palette(255),
		Panel:      core.Palette(254),
		Surface:    core.Palette(253),
		Hover:      core.Palette(252),
		Border:     core.Palette(250),
		Text:       core.Palette(234),
		Muted:      core.Palette(242),
		Accent:     core.Palette(25),
		AccentSoft: core.Palette(153),
		Success:    core.Palette(28),
		Warning:    core.Palette(166),
		Danger:     core.Palette(160),
		Thinking:   core.Palette(91),
		Cyan:       core.Palette(30),
		CodeBg:     core.Palette(254),
	}
}

// HighContrastTheme maximizes contrast for low-vision or bright environments.
func HighContrastTheme() Theme {
	return Theme{
		Bg:         core.Palette(16),
		Panel:      core.Palette(233),
		Surface:    core.Palette(235),
		Hover:      core.Palette(238),
		Border:     core.Palette(250),
		Text:       core.Palette(15),
		Muted:      core.Palette(250),
		Accent:     core.Palette(51),
		AccentSoft: core.Palette(24),
		Success:    core.Palette(46),
		Warning:    core.Palette(226),
		Danger:     core.Palette(196),
		Thinking:   core.Palette(201),
		Cyan:       core.Palette(51),
		CodeBg:     core.Palette(234),
	}
}

// CanonicalThemeName normalizes a theme name and reports whether it is known.
func CanonicalThemeName(name string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "default", "dark":
		return "dark", true
	case "light":
		return "light", true
	case "contrast", "high-contrast", "high_contrast", "highcontrast":
		return "high-contrast", true
	default:
		return strings.ToLower(strings.TrimSpace(name)), false
	}
}

// ThemeByName resolves a theme name, falling back to the default dark theme.
func ThemeByName(name string) (Theme, string) {
	canon, ok := CanonicalThemeName(name)
	if !ok {
		return DefaultTheme(), "dark"
	}
	switch canon {
	case "light":
		return LightTheme(), "light"
	case "high-contrast":
		return HighContrastTheme(), "high-contrast"
	default:
		return DefaultTheme(), "dark"
	}
}
