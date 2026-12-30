package peers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestRestoreDropsTheAgentsADissolveRemoved: owner report 2026-12-30 - a
// 30-agent Room was dissolved and the restart came back in Room mode with 15
// agents. The build the human ran then had no guard against a roster restore
// that was still building while /room close ran: the agents it had not yet
// reached were added after the close and written back into agents.json, and
// the next start restored them. The dissolve is now recorded in meta.json
// and the restore drops every roster entry created before it, healing the
// file; one written after it belongs to the Room built since.
func TestRestoreDropsTheAgentsADissolveRemoved(t *testing.T) {
	dir := t.TempDir()
	roster := filepath.Join(dir, "agents.json")
	before := time.Now().Add(-time.Hour)
	stale := []*Agent{
		{Name: "home", Role: "main", Workspace: "/host/ws", Home: true, CreatedAt: before},
		{Name: "ggcode", Role: "main", Workspace: "/host/ws", SessionID: "s1", CreatedAt: before},
		{Name: "ssh-nas", Role: "main", Workspace: "/Users/x", SessionID: "s2", CreatedAt: before},
	}
	if err := PersistRoster(roster, stale); err != nil {
		t.Fatal(err)
	}
	build := func(AgentSpec) (Runner, error) { return &fakeRunner{}, nil }
	f, err := NewFleet(FleetConfig{HostWorkspace: "/host/ws", RoomDir: dir, Build: build})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Add(&Agent{Name: "home", Role: "main", Workspace: "/host/ws", Home: true, Status: StatusIdle}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	if err := f.CloseRoom(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, MetaFile))
	if err != nil {
		t.Fatalf("meta.json after /room close: %v", err)
	}
	var m roomMeta
	if err := json.Unmarshal(raw, &m); err != nil || m.On || m.DissolvedAt == "" {
		t.Fatalf("meta.json after /room close = %s (%v)", raw, err)
	}
	dissolved, err := time.Parse(time.RFC3339Nano, m.DissolvedAt)
	if err != nil {
		t.Fatal(err)
	}

	// The pollution the older build left behind: the stale agents written
	// back after the close - and a fresh one the human spawned since.
	fresh := &Agent{Name: "newer", Role: "main", Workspace: "/host/ws", SessionID: "s3", CreatedAt: time.Now().Add(time.Hour)}
	if err := PersistRoster(roster, append(stale, fresh)); err != nil {
		t.Fatal(err)
	}
	// The next start: a new fleet over the same Room dir restores.
	g, err := NewFleet(FleetConfig{HostWorkspace: "/host/ws", RoomDir: dir, Build: build})
	if err != nil {
		t.Fatal(err)
	}
	if !g.dissolvedAt.Equal(dissolved) || g.RoomOn() {
		t.Fatalf("dissolvedAt = %v (want %v), RoomOn = %v", g.dissolvedAt, dissolved, g.RoomOn())
	}
	if err := g.Add(&Agent{Name: "home", Role: "main", Workspace: "/host/ws", Home: true, Status: StatusIdle}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	if err := g.Restore(); err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0)
	for _, a := range g.Agents() {
		names = append(names, a.Name)
	}
	if len(names) != 2 || names[0] != "home" || names[1] != "newer" {
		t.Fatalf("after the dissolve only home and what came later are back, got %v", names)
	}
	entries, err := LoadRoster(roster)
	if err != nil || len(entries) != 2 || !entries[0].Home || entries[1].Name != "newer" {
		t.Fatalf("the stale entries must leave agents.json, got %+v (%v)", entries, err)
	}
}
