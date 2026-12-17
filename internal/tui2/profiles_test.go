package tui2

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestProfileSwitcherSelectsProfile(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var selected []string
	sh := New(Options{
		App: app, SessionName: "profiles", Backend: &fakeBackend{},
		ActiveProfile: "/home/u/.ggcode/ggcode.yaml",
		ProfileProvider: func() []ProfileInfo {
			return []ProfileInfo{
				{Name: "default", Path: "/home/u/.ggcode/ggcode.yaml", Active: true},
				{Name: "work", Path: "/home/u/.ggcode/profiles/work.yaml"},
			}
		},
		OnProfileSelect: func(path string) error {
			selected = append(selected, path)
			return nil
		},
	})
	startRun(t, app)
	typeAndEnter(sim, "/profiles")
	waitText(t, app, sim, "Profiles")
	sim.InjectKey(tcell.KeyDown, 0, 0)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "profile selected", func() bool {
		return len(selected) == 1 && selected[0] == "/home/u/.ggcode/profiles/work.yaml" &&
			sh.opts.ActiveProfile == "/home/u/.ggcode/profiles/work.yaml"
	})
}

func TestProfileSwitcherUnavailableWithoutProvider(t *testing.T) {
	sh := newPaletteHintShell(t)
	sh.OpenProfiles()
	if len(sh.entries) == 0 {
		t.Fatal("expected an explanatory system entry")
	}
}
