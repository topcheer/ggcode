package main

import (
	"testing"

	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/session"
)

// TestResolveSpecRestoreToleratesAVanishedSession pins the restart rule: a
// spawn naming a session that does not exist is refused, but the same spec
// rebuilt from the roster keeps its workspace and starts a fresh session -
// an agent that never ran has no session file (the store deletes empty ones
// as litter), and that must not leave it unavailable forever.
func TestResolveSpecRestoreToleratesAVanishedSession(t *testing.T) {
	store, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f, err := peers.NewFleet(peers.FleetConfig{HostWorkspace: "/host/ws"})
	if err != nil {
		t.Fatal(err)
	}
	h := &peerHost{store: store, fleet: f}
	spec := peers.AgentSpec{Name: "x", Role: "main", Workspace: ".ggcode/worktrees/x", SessionID: "gone"}
	if _, err := h.resolveSpec(spec); err == nil {
		t.Fatal("a spawn naming an unknown session must be refused")
	}
	spec.FromRestore = true
	got, err := h.resolveSpec(spec)
	if err != nil {
		t.Fatalf("a restore with a vanished session must not fail: %v", err)
	}
	if got.SessionID != "" {
		t.Fatalf("the rebuilt agent starts a fresh session, got %q", got.SessionID)
	}
	if got.Workspace != "/host/ws/.ggcode/worktrees/x" {
		t.Fatalf("Workspace = %q, want the recorded worktree", got.Workspace)
	}
}

// TestDisplayWorkspace pins how the Room shows a workspace: "." is the host
// workspace, "./rel" a worktree of it, anything else the full path.
func TestDisplayWorkspace(t *testing.T) {
	cases := map[string]string{
		"/host/ws":                        ".",
		"/host/ws/":                       ".",
		"/host/ws/.ggcode/worktrees/test": "./.ggcode/worktrees/test",
		"/elsewhere/proj":                 "/elsewhere/proj",
		"":                                "",
	}
	for ws, want := range cases {
		if got := displayWorkspace("/host/ws", ws); got != want {
			t.Errorf("displayWorkspace(%q) = %q, want %q", ws, got, want)
		}
	}
}
