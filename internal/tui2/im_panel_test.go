package tui2

import (
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

func TestCurrentWorkspaceIMInfosScopesToWorkspace(t *testing.T) {
	sim := newSim(t, 80, 24)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App:     app,
		Backend: &fakeBackend{info: SessionInfo{WorkingDir: "/ws/alpha"}},
	})
	got := sh.currentWorkspaceIMInfos([]IMAdapterInfo{
		{Name: "alpha-slack", Workspace: "/ws/alpha"},
		{Name: "beta-telegram", Workspace: "/ws/beta"},
		{Name: "bound-no-workspace", Bound: true},
	})
	if len(got) != 1 || got[0].Name != "alpha-slack" {
		t.Fatalf("current workspace IM infos = %+v, want only alpha-slack", got)
	}
}
