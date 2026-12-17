package tui2

import (
	"math"
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

func TestThemePresetsAndSlashCommand(t *testing.T) {
	dark, name := ThemeByName("")
	if name != "dark" || dark != DefaultTheme() {
		t.Fatalf("default theme = %v name=%q", dark, name)
	}
	light, name := ThemeByName("light")
	if name != "light" || light == DefaultTheme() || light.Bg == dark.Bg {
		t.Fatalf("light theme not distinct: %+v", light)
	}
	hc, name := ThemeByName("high-contrast")
	if name != "high-contrast" || hc == light || hc == dark {
		t.Fatalf("high-contrast theme not distinct: %+v", hc)
	}
	if _, ok := CanonicalThemeName("neon"); ok {
		t.Fatal("unknown theme should not be canonical")
	}

	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	var saved []string
	sh := New(Options{
		App: app, SessionName: "theme", Backend: &fakeBackend{},
		ThemeName: "light",
		OnThemeSelect: func(name string) error {
			mu.Lock()
			saved = append(saved, name)
			mu.Unlock()
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/theme")
	waitForUI(t, app, "show current theme", func() bool {
		if len(sh.entries) == 0 {
			return false
		}
		last := sh.entries[len(sh.entries)-1]
		return strings.Contains(last.Text, "Theme: light") && strings.Contains(last.Text, "high-contrast")
	})
	typeAndEnter(sim, "/theme high-contrast")
	waitForUI(t, app, "save theme", func() bool {
		mu.Lock()
		defer mu.Unlock()
		if len(saved) != 1 || saved[0] != "high-contrast" || len(sh.entries) == 0 {
			return false
		}
		last := sh.entries[len(sh.entries)-1]
		return strings.Contains(last.Text, "Theme saved: high-contrast")
	})
	typeAndEnter(sim, "/theme neon")
	waitForUI(t, app, "unknown theme error", func() bool {
		if len(sh.entries) == 0 {
			return false
		}
		last := sh.entries[len(sh.entries)-1]
		return last.Kind == EntryError && strings.Contains(last.Text, "Unknown theme")
	})
}

func xtermPaletteRGB(index int) [3]float64 {
	if index < 16 {
		standard := [16][3]float64{
			{0, 0, 0}, {128, 0, 0}, {0, 128, 0}, {128, 128, 0},
			{0, 0, 128}, {128, 0, 128}, {0, 128, 128}, {192, 192, 192},
			{128, 128, 128}, {255, 0, 0}, {0, 255, 0}, {255, 255, 0},
			{0, 0, 255}, {255, 0, 255}, {0, 255, 255}, {255, 255, 255},
		}
		return standard[index]
	}
	if index < 232 {
		i := index - 16
		component := func(v int) float64 {
			if v == 0 {
				return 0
			}
			return float64(55 + v*40)
		}
		return [3]float64{component(i / 36), component((i / 6) % 6), component(i % 6)}
	}
	v := float64(8 + (index-232)*10)
	return [3]float64{v, v, v}
}

func relativeLuminance(rgb [3]float64) float64 {
	linear := func(v float64) float64 {
		v /= 255
		if v <= 0.03928 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	r, g, b := linear(rgb[0]), linear(rgb[1]), linear(rgb[2])
	return 0.2126*r + 0.7152*g + 0.0722*b
}

func colorContrast(a, b core.Color) float64 {
	rgb := func(c core.Color) [3]float64 {
		if c.Indexed {
			return xtermPaletteRGB(c.Index)
		}
		return [3]float64{float64(c.R), float64(c.G), float64(c.B)}
	}
	l1, l2 := relativeLuminance(rgb(a)), relativeLuminance(rgb(b))
	if l2 > l1 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05)
}

func TestThemeContrastMeetsAccessibilityFloors(t *testing.T) {
	themes := map[string]Theme{
		"dark":          DefaultTheme(),
		"light":         LightTheme(),
		"high-contrast": HighContrastTheme(),
	}
	for name, th := range themes {
		backgrounds := []core.Color{th.Bg, th.Panel, th.Surface, th.CodeBg}
		for _, bg := range backgrounds {
			for _, fg := range []core.Color{th.Text, th.Muted} {
				if got := colorContrast(fg, bg); got < 4.5 {
					t.Errorf("%s text contrast %.2f < 4.5", name, got)
				}
			}
			for _, fg := range []core.Color{th.Accent, th.Success, th.Warning, th.Danger, th.Thinking, th.Cyan} {
				if got := colorContrast(fg, bg); got < 3.0 {
					t.Errorf("%s status contrast %.2f < 3.0", name, got)
				}
			}
		}
	}
}

func TestThemePickerAppliesLive(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var saved []string
	sh := New(Options{
		App:         app,
		SessionName: "theme-picker",
		Backend:     &fakeBackend{},
		OnThemeSelect: func(name string) error {
			saved = append(saved, name)
			return nil
		},
	})
	startRun(t, app)
	typeAndEnter(sim, "/themes")
	waitText(t, app, sim, "Themes")
	sim.InjectKey(tcell.KeyDown, 0, 0)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "light theme applied", func() bool {
		return sh.themeName == "light" && len(saved) == 1 && saved[0] == "light"
	})
}

func TestRoleColorsAcrossThemes(t *testing.T) {
	for _, name := range []string{"dark", "light", "high-contrast"} {
		t.Run(name, func(t *testing.T) {
			sim := newSim(t, 100, 30)
			app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
			sh := New(Options{
				App: app, SessionName: "theme-roles-" + name, Backend: &fakeBackend{},
				ThemeName: name,
				Messages: []Message{
					{Role: "assistant", Text: "answer"},
					{Role: "reasoning", Text: "thinking"},
					{Role: "tool", ToolID: "t1", ToolName: "bash", ToolResult: "ok"},
				},
			})
			stop := startRun(t, app)
			defer stop()
			waitForUI(t, app, "theme applied", func() bool { return sh.themeName == name })
			th := sh.theme
			if got := sh.entryRoleColor(&Entry{Kind: EntryAssistant}); got != th.Accent {
				t.Fatalf("%s assistant color = %v, want %v", name, got, th.Accent)
			}
			if got := sh.entryRoleColor(&Entry{Kind: EntryReasoning}); got != th.Thinking {
				t.Fatalf("%s reasoning color = %v, want %v", name, got, th.Thinking)
			}
			if got := sh.entryRoleColor(&Entry{Kind: EntryTool, Tool: ToolState{}}); got != th.Success {
				t.Fatalf("%s tool color = %v, want %v", name, got, th.Success)
			}
			if got := sh.entryRoleColor(&Entry{Kind: EntryError}); got != th.Danger {
				t.Fatalf("%s error color = %v, want %v", name, got, th.Danger)
			}
			if got := sh.entryRoleColor(&Entry{Kind: EntryShell, ShellStatus: "running"}); got != th.Warning {
				t.Fatalf("%s shell running color = %v, want %v", name, got, th.Warning)
			}
			if !strings.Contains(screenText(sim), "answer") {
				t.Fatalf("%s render did not include transcript content", name)
			}
		})
	}
}
