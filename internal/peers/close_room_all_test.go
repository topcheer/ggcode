package peers

import (
	"testing"
)

// TestCloseRoomRemovesEveryAgent: /room close walks f.agents while
// removeLocked shifts the slice in place, so a plain range skipped every
// second agent - a 30-agent Room kept 14 after the dissolve, and the next
// start restored them (owner report 2026-12-30).
func TestCloseRoomRemovesEveryAgent(t *testing.T) {
	f, _, _ := newTestFleet(t, 0)
	if err := f.Add(&Agent{Name: "home", Role: "main", Workspace: "/host/ws", Home: true, Status: StatusIdle}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a1", "a2", "a3", "a4", "a5", "a6"} {
		if _, err := f.Spawn(AgentSpec{Name: name, Role: "developer", Workspace: "/host/ws"}, &fakeRunner{}, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.CloseRoom(); err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0)
	for _, a := range f.Agents() {
		names = append(names, a.Name)
	}
	if len(names) != 1 || names[0] != "home" {
		t.Fatalf("every agent but home must leave, got %v", names)
	}
	disk, err := LoadRoster(f.rosterPath)
	if err != nil || len(disk) != 1 || !disk[0].Home {
		t.Fatalf("the roster keeps home only: %+v %v", disk, err)
	}
}
