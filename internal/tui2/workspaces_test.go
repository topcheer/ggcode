package tui2

import (
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestWorkspaceSwitcherSelectsWorkspace(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var selected []string
	now := time.Now()
	sh := New(Options{
		App: app, SessionName: "workspaces", Backend: &fakeBackend{},
		ActiveWorkspace: "/tmp/ws-a",
		WorkspaceProvider: func() []WorkspaceInfo {
			return []WorkspaceInfo{
				{Path: "/tmp/ws-a", Name: "ws-a", Sessions: 2, LastUsed: now, Active: true},
				{Path: "/tmp/ws-b", Name: "ws-b", Sessions: 1, LastUsed: now.Add(-time.Hour)},
			}
		},
		OnWorkspaceSelect: func(path string) error {
			selected = append(selected, path)
			return nil
		},
	})
	startRun(t, app)
	typeAndEnter(sim, "/workspaces")
	waitText(t, app, sim, "Workspaces")
	sim.InjectKey(tcell.KeyDown, 0, 0)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "workspace selected", func() bool {
		return len(selected) == 1 && selected[0] == "/tmp/ws-b" && sh.opts.ActiveWorkspace == "/tmp/ws-b"
	})
}

func TestWorkspaceSwitcherUnavailableWithoutProvider(t *testing.T) {
	sh := newPaletteHintShell(t)
	sh.OpenWorkspaces()
	if len(sh.entries) == 0 {
		t.Fatal("expected an explanatory system entry")
	}
}
