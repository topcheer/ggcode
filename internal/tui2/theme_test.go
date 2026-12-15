package tui2

import (
	"strings"
	"sync"
	"testing"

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
