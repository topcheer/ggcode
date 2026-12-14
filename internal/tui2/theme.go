package tui2

import "github.com/topcheer/go-opentui/core"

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
