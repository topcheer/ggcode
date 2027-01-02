package lanchat

import (
	"os"
	"path/filepath"
	"testing"
)

// A seat's LAN identity is its session's: RestoreSeatIdentity loads the
// nick/role/team the session persisted (the files a standalone instance in
// that session restores by) and the seat's set_identity persists there, so
// an old session loaded into a Room keeps the identity it had (owner report
// 2027-01-01: 30 old sessions showed the Room's placeholder and the process
// team instead). The standalone rules apply: the persisted nick and role
// win, the persisted team only when it was set explicitly, else the team is
// the seat's own workspace's.
func TestRestoreSeatIdentityLoadsTheSessionIdentity(t *testing.T) {
	hub := newRosterHub(t)
	hub.SetHomeAgentName("home")
	hub.SetNickRoleTeam("root", "developer", "process-team")
	hub.SetFleetRoster([]AgentInfo{
		{Name: "home", Role: "main", Workspace: "/w/host"},
		{Name: "k3s", Role: "main", Workspace: "/Volumes/new/ggai/infra-k3s"},
		{Name: "app", Role: "main", Workspace: "/Volumes/new/ggai/ggai"},
	})
	base := t.TempDir()
	// The session k3s resumes persisted nick_role "ggops_homeops", role
	// homeops, and chose team infra-k3s explicitly.
	write := func(session, file, value string) {
		dir := filepath.Join(base, "sessions", session)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("s-k3s", "lanchat-nick", "ggops_homeops\n")
	write("s-k3s", "lanchat-role", "homeops")
	write("s-k3s", "lanchat-team", "infra-k3s")
	write("s-k3s", "lanchat-team-explicit", "1")
	// The session app resumes persisted "creator_dev2" with role file "dev"
	// (the composite keeps its LAN nick) and a team it never chose.
	write("s-app", "lanchat-nick", "creator_dev2")
	write("s-app", "lanchat-role", "dev")
	write("s-app", "lanchat-team", "stale-team")

	id, ok := hub.RestoreSeatIdentity("k3s", base, "s-k3s", "/Volumes/new/ggai/infra-k3s", "main")
	if !ok || id != (SeatIdentity{Nick: "ggops", Role: "homeops", Team: "infra-k3s"}) {
		t.Fatalf("k3s = %+v %v", id, ok)
	}
	id, ok = hub.RestoreSeatIdentity("app", base, "s-app", "/Volumes/new/ggai/ggai", "main")
	if !ok || id != (SeatIdentity{Nick: "creator", Role: "dev2", Team: "ggai"}) {
		t.Fatalf("app = %+v %v", id, ok)
	}
	roster := hub.SelfParticipant().Agents
	if roster[0].Nick != "" {
		t.Fatalf("the home agent keeps the process identity: %+v", roster[0])
	}
	if roster[1].Nick != "ggops_homeops_agent" || roster[1].Team != "infra-k3s" {
		t.Fatalf("the roster announces the restored identity: %+v", roster[1])
	}
	if roster[2].Nick != "creator_dev2_agent" || roster[2].Team != "ggai" {
		t.Fatalf("the roster announces the restored identity: %+v", roster[2])
	}

	// set_identity persists into the seat's session directory, exactly like
	// a standalone instance's - so a restart (a fresh hub restoring from the
	// same files) brings the new identity back.
	if _, err := hub.SetSeatIdentity("k3s", "ggops", "", "platform"); err != nil {
		t.Fatal(err)
	}
	if got, _ := LoadNick(filepath.Join(base, "sessions", "s-k3s")); got != "ggops_homeops" {
		t.Fatalf("persisted composite = %q", got)
	}
	if got, _ := LoadTeam(filepath.Join(base, "sessions", "s-k3s")); got != "platform" || !LoadTeamExplicit(filepath.Join(base, "sessions", "s-k3s")) {
		t.Fatalf("persisted team = %q", got)
	}
	fresh := newRosterHub(t)
	fresh.SetHomeAgentName("home")
	fresh.SetFleetRoster([]AgentInfo{{Name: "home", Role: "main"}, {Name: "k3s", Role: "main", Workspace: "/elsewhere"}})
	if id, ok := fresh.RestoreSeatIdentity("k3s", base, "s-k3s", "/elsewhere", "main"); !ok || id != (SeatIdentity{Nick: "ggops", Role: "homeops", Team: "platform"}) {
		t.Fatalf("a restart restores the persisted identity, not the workspace default: %+v %v", id, ok)
	}

	// The home agent and the Room host never take a seat identity, and a
	// name outside the roster is refused.
	if _, ok := hub.RestoreSeatIdentity("home", base, "s-k3s", "/w", "main"); ok {
		t.Fatal("the home agent must not take a seat identity")
	}
	if _, ok := hub.RestoreSeatIdentity("nobody", base, "s-k3s", "/w", "main"); ok {
		t.Fatal("a name outside the roster must be refused")
	}
}

// A seat with nothing persisted anywhere is on its default (its own
// workspace's team) - under a session that never persisted one, and with no
// session at all. An identity the seat DID persist is kept across sessions
// (owner ruling 2027-01-02; this used to pin the opposite - a session switch
// dropped the seat to its default - which lost a set identity on every
// switch and on the fresh session a held one forces at a restart:
// TestSeatIdentitySurvivesRestartWithDifferentSessionID).
func TestRestoreSeatIdentityWithoutPersistedFilesYieldsDefault(t *testing.T) {
	hub := newRosterHub(t)
	hub.SetFleetRoster([]AgentInfo{{Name: "worker", Role: "main", Workspace: "/Volumes/new/ggai/first"}, {Name: "solo", Role: "main", Workspace: "/Volumes/new/ggai/first"}})
	base := t.TempDir()
	id, ok := hub.RestoreSeatIdentity("worker", base, "new", "/Volumes/new/ggai/first", "main")
	if !ok || id != (SeatIdentity{Nick: "worker", Role: "main", Team: "first"}) {
		t.Fatalf("default under a session without files = %+v %v", id, ok)
	}
	if a := hub.SelfParticipant().Agents[0]; a.Nick != "worker_main_agent" || a.Team != "first" {
		t.Fatalf("roster: %+v", a)
	}
	// No session yet (a seat that has not started one): the same default.
	id, ok = hub.RestoreSeatIdentity("solo", base, "", "/Volumes/new/ggai/first", "main")
	if !ok || id.Team != "first" {
		t.Fatalf("default without a session = %+v %v", id, ok)
	}
	// set_identity from here has no session directory to write: the identity
	// persists seat-keyed only, and a restart under any session keeps it.
	if _, err := hub.SetSeatIdentity("solo", "alice", "", ""); err != nil {
		t.Fatal(err)
	}
	if id, _ := hub.SeatIdentityOf("solo"); id.Nick != "alice" || id.Team != "first" {
		t.Fatalf("in-memory identity = %+v", id)
	}
	if entries, err := os.ReadDir(filepath.Join(base, "sessions")); err == nil && len(entries) != 0 {
		t.Fatalf("a seat without a session directory must not write one: %v", entries)
	}
	fresh := newRosterHub(t)
	fresh.SetFleetRoster([]AgentInfo{{Name: "solo", Role: "main", Workspace: "/Volumes/new/ggai/first"}})
	if id, ok := fresh.RestoreSeatIdentity("solo", base, "later", "/Volumes/new/ggai/first", "main"); !ok || id != (SeatIdentity{Nick: "alice", Role: "main", Team: "first"}) {
		t.Fatalf("the identity set without a session survives the restart: %+v %v", id, ok)
	}
}

// A persisted identity the composite cannot carry (a "_" in the role part,
// an unparsable value) falls back to the default rather than failing the
// seat; an unsafe session id never reaches the filesystem.
func TestRestoreSeatIdentityRejectsUnusableAndUnsafeInput(t *testing.T) {
	hub := newRosterHub(t)
	hub.SetFleetRoster([]AgentInfo{{Name: "worker", Role: "main", Workspace: "/w/ok"}})
	base := t.TempDir()
	dir := filepath.Join(base, "sessions", "s")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// A composite whose nick part is empty ("_dev"): the seat's name stands
	// in for the nick, the composite's role is kept.
	if err := os.WriteFile(filepath.Join(dir, "lanchat-nick"), []byte("_dev"), 0o600); err != nil {
		t.Fatal(err)
	}
	if id, ok := hub.RestoreSeatIdentity("worker", base, "s", "/w/ok", "main"); !ok || id != (SeatIdentity{Nick: "worker", Role: "dev", Team: "ok"}) {
		t.Fatalf("an empty nick part falls back to the seat's name: %+v %v", id, ok)
	}
	if _, ok := hub.RestoreSeatIdentity("worker", base, "../escape", "/w/ok", "main"); !ok {
		t.Fatal("an unsafe session id still yields the default")
	}
	if _, err := os.Stat(filepath.Join(base, "escape")); !os.IsNotExist(err) {
		t.Fatal("an unsafe session id must not be joined into the base dir")
	}
}

// The seat build runs before the fleet adds the seat (Fleet.Restore and
// Spawn build, then Add), so the restore sees no roster row yet: it records
// where to load from and the roster publish that follows the Add applies
// the identity - a status publish of another seat in between must not lose
// it (cross-review of #6371: the restore used to return false and the seat
// stayed on its default until a /resume).
func TestRestoreSeatIdentityBeforeTheSeatJoinsTheRoster(t *testing.T) {
	hub := newRosterHub(t)
	hub.SetHomeAgentName("home")
	hub.SetFleetRoster([]AgentInfo{{Name: "home", Role: "main"}})
	base := t.TempDir()
	dir := filepath.Join(base, "sessions", "s-vc")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for f, v := range map[string]string{"lanchat-nick": "vc_dev", "lanchat-role": "dev", "lanchat-team": "VirtualCourt", "lanchat-team-explicit": "1"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if id, ok := hub.RestoreSeatIdentity("vc_dev_agent", base, "s-vc", "/w/vc", "main"); ok || id != (SeatIdentity{}) {
		t.Fatalf("before the Add the restore only records: %+v %v", id, ok)
	}
	// Another seat's status change publishes the roster in between.
	hub.SetFleetRoster([]AgentInfo{{Name: "home", Role: "main"}, {Name: "other", Role: "main", Status: "working"}})
	// The Add: the seat's row appears and carries the restored identity at
	// once, so the first presence after the restart announces it.
	hub.SetFleetRoster([]AgentInfo{{Name: "home", Role: "main"}, {Name: "other", Role: "main", Status: "working"}, {Name: "vc_dev_agent", Role: "main", Workspace: "/w/vc"}})
	var row AgentInfo
	for _, a := range hub.SelfParticipant().Agents {
		if a.Name == "vc_dev_agent" {
			row = a
		}
	}
	if row.Nick != "vc_dev_agent" || row.Team != "VirtualCourt" {
		t.Fatalf("the publish after the Add must carry the restored identity: %+v", row)
	}
	// The session directory is registered from then on: a set_identity
	// persists there.
	if _, err := hub.SetSeatIdentity("vc_dev_agent", "vc", "", "platform"); err != nil {
		t.Fatal(err)
	}
	if got, _ := LoadTeam(dir); got != "platform" {
		t.Fatalf("persisted team = %q", got)
	}
	// The Room host is recognised by the role the seat was built with, not
	// by a roster row.
	if _, ok := hub.RestoreSeatIdentity("room", base, "s-vc", "/w/vc", "room"); ok {
		t.Fatal("the Room host never takes a seat identity")
	}
}

// TestSeatIdentitySurvivesAPublishWithoutTheSeat pins the drift a seat of
// the owner's Room showed (2027-01-01: DapperPanda came back as et_dev): a
// roster publish that leaves a seat out forgets its in-memory identity, and
// the next publish that lists it again must reload the persisted one, not
// the default. The session directory stays registered across the gap; a
// seat whose session persisted nothing is not stuck with a stale identity
// either - it gets its default back.
func TestSeatIdentitySurvivesAPublishWithoutTheSeat(t *testing.T) {
	base := t.TempDir()
	hub := newRosterHub(t)
	hub.SetHomeAgentName("home")
	withVC := []AgentInfo{{Name: "home", Role: "main"}, {Name: "vc", Role: "main", Workspace: "/w"}, {Name: "fresh", Role: "main", Workspace: "/f"}}
	hub.SetFleetRoster(withVC)
	if _, ok := hub.RestoreSeatIdentity("vc", base, "s-vc", "/w", "main"); !ok {
		t.Fatal("restore refused")
	}
	// A sibling whose session persisted nothing (its directory registered).
	hub.RestoreSeatIdentity("fresh", base, "s-fresh", "/f", "main")
	if _, err := hub.SetSeatIdentity("vc", "DapperPanda", "developer", "et"); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "sessions", "s-vc")
	if got, _ := LoadNick(dir); got != "DapperPanda_developer" {
		t.Fatalf("persisted composite = %q", got)
	}
	check := func(what string) {
		t.Helper()
		got, ok := hub.LocalRosterAgent("vc")
		if !ok || got.Nick != "DapperPanda_developer_agent" || got.Team != "et" {
			t.Fatalf("%s: vc = %+v, want DapperPanda_developer_agent @et", what, got)
		}
		if got, _ := LoadNick(dir); got != "DapperPanda_developer" {
			t.Fatalf("%s: on disk = %q", what, got)
		}
	}
	// Re-publishes that list the seat change nothing.
	hub.SetFleetRoster([]AgentInfo{{Name: "home", Role: "main"}, {Name: "vc", Role: "main", Status: "busy", Workspace: "/w"}})
	check("after a status re-publish")
	// A publish that leaves the seat out (a roster rebuilt, a stale roster).
	hub.SetFleetRoster([]AgentInfo{{Name: "home", Role: "main"}})
	// The row comes back: the persisted identity wins over the default.
	hub.SetFleetRoster(withVC)
	check("after a publish without the seat")

	// A seat whose session persisted nothing is back on its default after
	// the same gap - nothing stale sticks.
	if id, ok := hub.SeatIdentityOf("fresh"); !ok || id.Nick != "fresh" || id.Team != DefaultTeamFor("/f") {
		t.Fatalf("fresh = %+v %v, want its default", id, ok)
	}
}
