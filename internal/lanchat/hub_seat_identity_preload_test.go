package lanchat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Seat ids before the first publish (owner ruling 2027-01-01): a seat built
// from a session that persisted an identity is known by it before it joins
// the roster (PreloadSeatIdentity), so the first roster row carries it; the
// three forms of its id (roster name, nick_role composite, LAN agent nick)
// all name it on the wire.

func writeIdentity(t *testing.T, dir, nick, role string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := SaveNick(dir, nick); err != nil {
		t.Fatal(err)
	}
	if err := SaveRole(dir, role); err != nil {
		t.Fatal(err)
	}
}

// TestPreloadSeatIdentityAnswersBeforeTheRoster: PreloadSeatIdentity, run
// before the seat is in the roster, makes SeatIdentityOf answer with the
// persisted identity at once, and the first SetFleetRoster row carries it.
// RestoreSeatIdentity alone (the earlier order) only recorded where to load
// from: the seat was on its default until the publish.
func TestPreloadSeatIdentityAnswersBeforeTheRoster(t *testing.T) {
	newSeatHub := func(t *testing.T) (*Hub, string) {
		hub := NewHub("node-me", "tui", "http://node-me", "test-key", NewStore(t.TempDir()), WorkspaceMeta{Workspace: "/host/ws"})
		t.Cleanup(hub.Close)
		hub.SetHomeAgentName("home")
		base := t.TempDir()
		writeIdentity(t, filepath.Join(base, "sessions", "ses-1"), "DapperPanda_developer", "developer")
		return hub, base
	}
	home := []AgentInfo{{Name: "home", Role: "main", Workspace: "/host/ws"}}

	// The earlier order: RestoreSeatIdentity before the Add only records the
	// pending entry - the seat is on its default (not even rostered) until
	// the publish applies it.
	hub, base := newSeatHub(t)
	if _, ok := hub.RestoreSeatIdentity("worker", base, "ses-1", "/ws/worker", "main"); ok {
		t.Fatal("RestoreSeatIdentity before the Add does not answer yet")
	}
	if _, ok := hub.SeatIdentityOf("worker"); ok {
		t.Fatal("before the publish the seat has no identity of its own (the RED state)")
	}
	hub.SetFleetRoster(append(append([]AgentInfo{}, home...), AgentInfo{Name: "worker", Role: "main", Workspace: "/ws/worker"}))
	if row, ok := hub.LocalRosterAgent("worker"); !ok || row.Nick != "DapperPanda_developer_agent" {
		t.Fatalf("the publish after the Add applies the pending identity, got %+v", row)
	}

	// The preload: known before the Add and before any publish.
	hub, base = newSeatHub(t)
	id, ok := hub.PreloadSeatIdentity("worker", base, "ses-1", "/ws/worker", "main")
	if !ok || id.Nick != "DapperPanda" || id.Role != "developer" {
		t.Fatalf("PreloadSeatIdentity = %+v, %v", id, ok)
	}
	if got, ok := hub.SeatIdentityOf("worker"); !ok || got != id {
		t.Fatalf("SeatIdentityOf before the Add = %+v, %v; want %+v", got, ok, id)
	}
	// A publish that does not carry the seat yet (another agent's status
	// change) keeps the preloaded identity: its pending entry marks it.
	hub.SetFleetRoster(home)
	if got, ok := hub.SeatIdentityOf("worker"); !ok || got != id {
		t.Fatalf("an intermediate publish must not drop the preloaded identity: %+v, %v", got, ok)
	}
	// The first publish with the seat carries the persisted nick; the
	// activation path's restore on top is idempotent.
	hub.SetFleetRoster(append(append([]AgentInfo{}, home...), AgentInfo{Name: "worker", Role: "main", Workspace: "/ws/worker"}))
	if row, ok := hub.LocalRosterAgent("worker"); !ok || row.Nick != "DapperPanda_developer_agent" || row.Team != DefaultTeamFor("/ws/worker") {
		t.Fatalf("the first roster row must carry the preloaded identity, got %+v", row)
	}
	if again, ok := hub.RestoreSeatIdentity("worker", base, "ses-1", "/ws/worker", "main"); !ok || again != id {
		t.Fatalf("RestoreSeatIdentity after the preload = %+v, %v", again, ok)
	}
	if row, _ := hub.LocalRosterAgent("worker"); row.Nick != "DapperPanda_developer_agent" {
		t.Fatalf("the roster row after the restore = %+v", row)
	}
	// A session without a persisted identity preloads the default the row
	// will carry, so the id is stable from the first frame.
	hub2 := NewHub("node-me", "tui", "http://node-me", "test-key", NewStore(t.TempDir()), WorkspaceMeta{Workspace: "/host/ws"})
	t.Cleanup(hub2.Close)
	hub2.SetHomeAgentName("home")
	if id, ok := hub2.PreloadSeatIdentity("fresh", t.TempDir(), "ses-none", "/ws/fresh", "main"); !ok || id.Nick != "fresh" || id.Role != "main" {
		t.Fatalf("a session without an identity preloads the default, got %+v, %v", id, ok)
	}
	// The home agent and the Room host never take one.
	if _, ok := hub.PreloadSeatIdentity("home", base, "ses-1", "/host/ws", "main"); ok {
		t.Fatal("the home agent must not take a seat identity")
	}
	if _, ok := hub.PreloadSeatIdentity("room", base, "ses-1", "/host/ws", "room"); ok {
		t.Fatal("the Room host must not take a seat identity")
	}
}

// TestSeatIDFormsNameTheSeat: the roster name, the nick_role composite and
// the LAN agent nick all name a seat of this process - for the relay's nick
// lookup (LocalSeatNameByNick), the approval paths (SeatAddressed) and the
// roster match (LocalRosterAgent) - case-insensitively.
func TestSeatIDFormsNameTheSeat(t *testing.T) {
	hub := NewHub("node-me", "tui", "http://node-me", "test-key", NewStore(t.TempDir()), WorkspaceMeta{Workspace: "/host/ws"})
	t.Cleanup(hub.Close)
	hub.SetHomeAgentName("home")
	hub.SetFleetRoster([]AgentInfo{{Name: "home", Role: "main"}, {Name: "init-4", Role: "main", Workspace: "/ws/init-4"}, {Name: "room", Role: "room"}})
	if _, err := hub.SetSeatIdentity("init-4", "DapperPanda", "developer", ""); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"init-4", "Init-4", "DapperPanda_developer", "dapperpanda_developer", "DapperPanda_developer_agent"} {
		if seat := hub.LocalSeatNameByNick(id); seat != "init-4" {
			t.Errorf("LocalSeatNameByNick(%q) = %q, want init-4", id, seat)
		}
		if seat := hub.SeatAddressed(Message{ToAgent: id}); seat != "init-4" {
			t.Errorf("SeatAddressed(%q) = %q, want init-4", id, seat)
		}
		if row, ok := hub.LocalRosterAgent(id); !ok || row.Name != "init-4" {
			t.Errorf("LocalRosterAgent(%q) = %+v, %v; want init-4", id, row, ok)
		}
	}
	for _, id := range []string{"nobody", "DapperPanda", "", "home_developer_agent"} {
		if seat := hub.LocalSeatNameByNick(id); seat != "" {
			t.Errorf("LocalSeatNameByNick(%q) = %q, want none", id, seat)
		}
	}
	// A seat's default identity (never set) names it by its composite too.
	hub.SetFleetRoster([]AgentInfo{{Name: "home", Role: "main"}, {Name: "init-4", Role: "main", Workspace: "/ws/init-4"}, {Name: "tester", Role: "tester", Workspace: "/ws/t"}, {Name: "room", Role: "room"}})
	if seat := hub.LocalSeatNameByNick("tester_tester"); seat != "tester" {
		t.Errorf("a default identity's composite names the seat, got %q", seat)
	}
	// The home agent's panel is home's: its id names nobody's seat.
	if seat := hub.SeatAddressed(Message{ToAgent: "home"}); seat != "" {
		t.Errorf("the home agent is never a seat, got %q", seat)
	}
	if !strings.HasSuffix(hub.SelfParticipant().Agents[1].Nick, "_agent") {
		t.Fatalf("the roster row's nick is the LAN agent nick: %+v", hub.SelfParticipant().Agents[1])
	}
}
