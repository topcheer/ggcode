package peers

import (
	"path/filepath"
	"sync/atomic"
	"testing"
)

// TestRestoreRacingCloseRoomKeepsTheRoomClosed: the roster restore builds
// full runtimes off the UI thread (seconds each). A /room close in that
// window must win: an agent whose runtime finishes building after the close
// must not come back (owner report 2026-12-28: after /room close and a new
// /room the Room showed home and a leftover agent - "另外一个哪里来的").
func TestRestoreRacingCloseRoomKeepsTheRoomClosed(t *testing.T) {
	dir := t.TempDir()
	if err := PersistRoster(filepath.Join(dir, "agents.json"), []*Agent{
		{Name: "home", Role: "main", Workspace: "/host/ws", Home: true},
		{Name: "slow", Role: "developer", Workspace: "/host/ws"},
	}); err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var retired atomic.Bool
	f, err := NewFleet(FleetConfig{HostWorkspace: "/host/ws", RoomDir: dir,
		Build: func(spec AgentSpec) (Runner, error) {
			if spec.Name == "slow" {
				entered <- struct{}{}
				<-release
			}
			return &fakeRunner{}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.OnRetired = func(name string) { retired.Store(true) }
	if err := f.Add(&Agent{Name: "home", Role: "main", Workspace: "/host/ws", Home: true, Status: StatusIdle}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	// Like startFleet: the restore runs off the UI thread and is busy
	// building "slow" while the human turns Room mode on and off again.
	done := make(chan error, 1)
	go func() { done <- f.Restore() }()
	<-entered
	if _, err := f.StartRoom(); err != nil {
		t.Fatal(err)
	}
	if err := f.CloseRoom(); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if f.Count() != 1 {
		names := []string{}
		for _, a := range f.Agents() {
			names = append(names, a.Name)
		}
		t.Fatalf("after /room close only home stays, got %v", names)
	}
	if !retired.Load() {
		t.Fatal("the runtime that finished building after the close must be released")
	}
	if _, err := f.StartRoom(); err != nil {
		t.Fatal(err)
	}
	if f.Count() != 2 {
		t.Fatalf("a new /room holds room + home, got %d", f.Count())
	}
}

// TestRestoreRacingCloseDropsTheClosedAgent: the same rule for one agent
// closed live while its runtime is still being built.
func TestRestoreRacingCloseDropsTheClosedAgent(t *testing.T) {
	dir := t.TempDir()
	if err := PersistRoster(filepath.Join(dir, "agents.json"), []*Agent{
		{Name: "home", Role: "main", Workspace: "/host/ws", Home: true},
		{Name: "slow", Role: "developer", Workspace: "/host/ws"},
	}); err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	f, err := NewFleet(FleetConfig{HostWorkspace: "/host/ws", RoomDir: dir,
		Build: func(spec AgentSpec) (Runner, error) {
			if spec.Name == "slow" {
				entered <- struct{}{}
				<-release
			}
			return &fakeRunner{}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Add(&Agent{Name: "home", Role: "main", Workspace: "/host/ws", Home: true, Status: StatusIdle}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- f.Restore() }()
	<-entered
	// A live removal (any) ends the pre-restore window: the human's close
	// rewrote the roster without "slow".
	if _, err := f.Close("nobody", Human, false); err == nil {
		t.Fatal("closing a missing agent must fail")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if f.Count() != 1 {
		t.Fatalf("only home stays, got %d", f.Count())
	}
}
