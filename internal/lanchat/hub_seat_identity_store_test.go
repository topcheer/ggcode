package lanchat

import (
	"os"
	"path/filepath"
	"testing"
)

// The seat-keyed identity store (owner ruling 2027-01-02: an identity a seat
// persisted with set_identity survives a host restart regardless of the
// session id the seat resumes under). Two paths used to hand a seat a
// different session than the one it set its identity in - a runtime session
// switch (the roster keeps the session the seat was built with) and the fresh
// session a held one forces at a restart (lockSeatSession) - and both dropped
// the seat to its derived default (owner reports 2027-01-01 and 2027-01-02).

// init4Roster is the seat of the report: roster name init-4, role main,
// workspace /Volumes/new/ggai/et, beside the home agent.
var init4Roster = []AgentInfo{
	{Name: "home", Role: "main", Workspace: "/Volumes/new/ggai/ggcode"},
	{Name: "init-4", Role: "main", Workspace: "/Volumes/new/ggai/et"},
}

// seatIdentityFiles writes an identity into a session directory the way a
// standalone instance's set_identity does (explicit marks the team chosen).
func seatIdentityFiles(t *testing.T, base, session, nick, role, team string, explicit bool) string {
	t.Helper()
	dir := filepath.Join(base, "sessions", session)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for f, v := range map[string]string{"lanchat-nick": nick, "lanchat-role": role, "lanchat-team": team} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if explicit {
		if err := os.WriteFile(filepath.Join(dir, "lanchat-team-explicit"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// seatIdentityFilesIn lists the identity files a session directory holds.
func seatIdentityFilesIn(dir string) []string {
	var found []string
	for _, f := range []string{"lanchat-nick", "lanchat-role", "lanchat-team", "lanchat-team-explicit"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			found = append(found, f)
		}
	}
	return found
}

// TestSeatIdentitySurvivesRestartWithDifferentSessionID is the report's
// shape: init-4 sets DapperPanda/developer/et while running session A; the
// restart (a fresh hub) resumes it under ANOTHER session id, and the seat
// must still be DapperPanda - never its derived default init-4_main_agent -
// with the files under A untouched. The preload (the spawn path, before the
// Add) reads it under a third id as well.
func TestSeatIdentitySurvivesRestartWithDifferentSessionID(t *testing.T) {
	base := t.TempDir()
	hub := newRosterHub(t)
	hub.SetHomeAgentName("home")
	hub.SetFleetRoster(init4Roster)
	if _, ok := hub.RestoreSeatIdentity("init-4", base, "sess-a", "/Volumes/new/ggai/et", "main"); !ok {
		t.Fatal("restore refused")
	}
	if _, err := hub.SetSeatIdentity("init-4", "DapperPanda", "developer", "et"); err != nil {
		t.Fatal(err)
	}
	dirA := filepath.Join(base, "sessions", "sess-a")
	if got, _ := LoadNick(dirA); got != "DapperPanda_developer" {
		t.Fatalf("the seat's session directory still receives the files: %q", got)
	}

	// The restart: the roster row comes back, the session id differs.
	fresh := newRosterHub(t)
	fresh.SetHomeAgentName("home")
	fresh.SetFleetRoster(init4Roster)
	id, ok := fresh.RestoreSeatIdentity("init-4", base, "sess-b", "/Volumes/new/ggai/et", "main")
	if !ok || id != (SeatIdentity{Nick: "DapperPanda", Role: "developer", Team: "et"}) {
		t.Fatalf("after the restart under another session id: %+v %v, want DapperPanda/developer/et", id, ok)
	}
	if row, _ := fresh.LocalRosterAgent("init-4"); row.Nick != "DapperPanda_developer_agent" || row.Team != "et" {
		t.Fatalf("the roster announces the persisted identity: %+v", row)
	}
	if got := seatIdentityFilesIn(dirA); len(got) != 4 {
		t.Fatalf("a restore under another session must not touch the files under A: %v", got)
	}

	pre := newRosterHub(t)
	pre.SetHomeAgentName("home")
	pre.SetFleetRoster([]AgentInfo{{Name: "home", Role: "main"}})
	if id, ok := pre.PreloadSeatIdentity("init-4", base, "sess-c", "/Volumes/new/ggai/et", "main"); !ok || id.Nick != "DapperPanda" {
		t.Fatalf("the preload under a third session id: %+v %v", id, ok)
	}
}

// TestSeatIdentitySurvivesLockFallbackFreshSession: at the restart another
// holder has the seat's session and lockSeatSession starts a fresh one - a
// directory that does not exist yet. The seat keeps its identity, the restore
// writes nothing for the fresh session, and a later set there is the newest
// intent: a restart under the roster's (old) session id reads it too.
func TestSeatIdentitySurvivesLockFallbackFreshSession(t *testing.T) {
	base := t.TempDir()
	hub := newRosterHub(t)
	hub.SetHomeAgentName("home")
	hub.SetFleetRoster(init4Roster)
	hub.RestoreSeatIdentity("init-4", base, "sess-a", "/Volumes/new/ggai/et", "main")
	if _, err := hub.SetSeatIdentity("init-4", "DapperPanda", "developer", "et"); err != nil {
		t.Fatal(err)
	}
	fresh := newRosterHub(t)
	fresh.SetHomeAgentName("home")
	fresh.SetFleetRoster(init4Roster)
	id, ok := fresh.RestoreSeatIdentity("init-4", base, "sess-fresh", "/Volumes/new/ggai/et", "main")
	if !ok || id != (SeatIdentity{Nick: "DapperPanda", Role: "developer", Team: "et"}) {
		t.Fatalf("the fresh session: %+v %v", id, ok)
	}
	if _, err := os.Stat(filepath.Join(base, "sessions", "sess-fresh")); !os.IsNotExist(err) {
		t.Fatalf("the restore must not create the fresh session's directory: %v", err)
	}
	// A set in the fresh session is the newest intent, there and seat-keyed.
	if _, err := fresh.SetSeatIdentity("init-4", "DapperPanda", "developer", "platform"); err != nil {
		t.Fatal(err)
	}
	if got, _ := LoadTeam(filepath.Join(base, "sessions", "sess-fresh")); got != "platform" {
		t.Fatalf("the fresh session receives the set: %q", got)
	}
	older := newRosterHub(t)
	older.SetHomeAgentName("home")
	older.SetFleetRoster(init4Roster)
	if id, ok := older.RestoreSeatIdentity("init-4", base, "sess-a", "/Volumes/new/ggai/et", "main"); !ok || id.Team != "platform" {
		t.Fatalf("the newest intent wins over the older session's files: %+v %v", id, ok)
	}
}

// TestSeatIdentityClearDoesNotResurrect: an explicit clear
// (ClearSeatIdentity) puts the seat on its default and that choice outlives a
// restart - under the session the identity was set in and under any other:
// the record is a tombstone and that session's legacy files are gone (the one
// case a persisted identity is replaced for its exact key). A later set is
// honoured again.
func TestSeatIdentityClearDoesNotResurrect(t *testing.T) {
	base := t.TempDir()
	hub := newRosterHub(t)
	hub.SetHomeAgentName("home")
	hub.SetFleetRoster(init4Roster)
	hub.RestoreSeatIdentity("init-4", base, "sess-a", "/Volumes/new/ggai/et", "main")
	if _, err := hub.SetSeatIdentity("init-4", "DapperPanda", "developer", "et"); err != nil {
		t.Fatal(err)
	}
	def, ok, err := hub.ClearSeatIdentity("init-4")
	if err != nil || !ok || def != (SeatIdentity{Nick: "init-4", Role: "main", Team: "et"}) {
		t.Fatalf("clear = %+v %v %v", def, ok, err)
	}
	if row, _ := hub.LocalRosterAgent("init-4"); row.Nick != "init-4_main_agent" || row.Team != "et" {
		t.Fatalf("the roster after the clear: %+v", row)
	}
	if got := seatIdentityFilesIn(filepath.Join(base, "sessions", "sess-a")); len(got) != 0 {
		t.Fatalf("the clear replaces the session's files for its exact key: %v", got)
	}
	for _, sess := range []string{"sess-a", "sess-b"} {
		fresh := newRosterHub(t)
		fresh.SetHomeAgentName("home")
		fresh.SetFleetRoster(init4Roster)
		id, _ := fresh.RestoreSeatIdentity("init-4", base, sess, "/Volumes/new/ggai/et", "main")
		if id != (SeatIdentity{Nick: "init-4", Role: "main", Team: "et"}) {
			t.Fatalf("a restart under %s after the clear: %+v, want the default", sess, id)
		}
	}
	if _, err := hub.SetSeatIdentity("init-4", "DapperPanda", "developer", "et"); err != nil {
		t.Fatal(err)
	}
	fresh := newRosterHub(t)
	fresh.SetHomeAgentName("home")
	fresh.SetFleetRoster(init4Roster)
	if id, ok := fresh.RestoreSeatIdentity("init-4", base, "sess-b", "/Volumes/new/ggai/et", "main"); !ok || id.Nick != "DapperPanda" {
		t.Fatalf("a set after the clear is kept: %+v %v", id, ok)
	}
	if _, ok, err := hub.ClearSeatIdentity("home"); ok || err == nil {
		t.Fatal("the home agent never carries a seat identity to clear")
	}
}

// TestSeatIdentityLegacySessionFilesRestoreAndMigrate: an identity set before
// the seat-keyed store existed lives only in the session directory - still
// restored under the standalone rules (nick and role win, the team only when
// it was set explicitly, else the seat's workspace) and moved into the store
// on the way, so a later session switch keeps it too. The files stay.
func TestSeatIdentityLegacySessionFilesRestoreAndMigrate(t *testing.T) {
	base := t.TempDir()
	dir := seatIdentityFiles(t, base, "old", "creator_dev2", "dev", "stale-team", false)
	roster := []AgentInfo{{Name: "home", Role: "main"}, {Name: "app", Role: "main", Workspace: "/Volumes/new/ggai/ggai"}}
	hub := newRosterHub(t)
	hub.SetHomeAgentName("home")
	hub.SetFleetRoster(roster)
	id, ok := hub.RestoreSeatIdentity("app", base, "old", "/Volumes/new/ggai/ggai", "main")
	if !ok || id != (SeatIdentity{Nick: "creator", Role: "dev2", Team: "ggai"}) {
		t.Fatalf("legacy restore: %+v %v", id, ok)
	}
	rec, ok := loadSeatIdentityRecord(base, "app", "/Volumes/new/ggai/ggai")
	if !ok || rec.Nick != "creator" || rec.Role != "dev2" || rec.Team != "ggai" || rec.TeamExplicit {
		t.Fatalf("the legacy identity is migrated with its team rule: %+v %v", rec, ok)
	}
	fresh := newRosterHub(t)
	fresh.SetHomeAgentName("home")
	fresh.SetFleetRoster(roster)
	if id, ok := fresh.RestoreSeatIdentity("app", base, "new", "/Volumes/new/ggai/ggai", "main"); !ok || id != (SeatIdentity{Nick: "creator", Role: "dev2", Team: "ggai"}) {
		t.Fatalf("after a session switch: %+v %v", id, ok)
	}
	if got := seatIdentityFilesIn(dir); len(got) != 3 {
		t.Fatalf("the legacy files stay: %v", got)
	}
}

// TestSeatIdentityDefaultIsNeverPersisted: a seat that never set an identity
// is on its derived default, and the restore persists nothing - not into the
// session directory, not into the store - through a publish that leaves the
// seat out and back as well. So the default keeps following the row, and no
// file can later be mistaken for an identity the seat chose.
func TestSeatIdentityDefaultIsNeverPersisted(t *testing.T) {
	base := t.TempDir()
	hub := newRosterHub(t)
	hub.SetHomeAgentName("home")
	hub.SetFleetRoster(init4Roster)
	id, ok := hub.RestoreSeatIdentity("init-4", base, "sess-new", "/Volumes/new/ggai/et", "main")
	if !ok || id != (SeatIdentity{Nick: "init-4", Role: "main", Team: "et"}) {
		t.Fatalf("the default: %+v %v", id, ok)
	}
	hub.SetFleetRoster([]AgentInfo{{Name: "home", Role: "main"}})
	hub.SetFleetRoster(init4Roster)
	if id, ok := hub.SeatIdentityOf("init-4"); !ok || id != (SeatIdentity{Nick: "init-4", Role: "main", Team: "et"}) {
		t.Fatalf("still the default after a publish without the seat: %+v %v", id, ok)
	}
	if _, err := os.Stat(filepath.Join(base, "sessions", "sess-new")); !os.IsNotExist(err) {
		t.Fatalf("the restore must not create the session's directory: %v", err)
	}
	if entries, err := os.ReadDir(filepath.Join(base, seatIdentityDir)); err == nil && len(entries) != 0 {
		t.Fatalf("a derived default must never be persisted: %v", entries)
	}
}

// TestSeatRestoreIgnoresACarriedIdentity: the home panel's session switch
// stamps the process identity of the moment into a session that never had
// one (Hub.SetSessionID), so the process identity survives a restart resuming
// that session - marked carried since this fix. A seat resuming that session
// is not the process: it stays on its default instead of taking the home's
// nick (the non-explicit writer of owner report 2027-01-02). The process
// reads its own stamp back as before; an identity set for that session
// clears the mark, and from then on a seat reads it like any session
// identity. A legacy identity without any mark predates both and is read.
func TestSeatRestoreIgnoresACarriedIdentity(t *testing.T) {
	base := t.TempDir()
	proc := newRosterHub(t)
	if err := proc.SetNickRoleTeam("MagicDrake", "dev", "et"); err != nil {
		t.Fatal(err)
	}
	proc.SetSessionID(base, "visited")
	dir := filepath.Join(base, "sessions", "visited")
	if got, _ := LoadNick(dir); got != "MagicDrake_dev" || !LoadIdentityCarried(dir) {
		t.Fatalf("the switch stamps the process identity, marked carried: %q carried=%v", got, LoadIdentityCarried(dir))
	}
	// The process identity survives the switch (a restart resuming it).
	again := newRosterHub(t)
	again.SetSessionID(base, "visited")
	if got := again.HumanNick(); got != "MagicDrake_dev" {
		t.Fatalf("the process reads its own stamp back: %q", got)
	}
	// A seat resuming that session: its default, not the process nick.
	hub := newRosterHub(t)
	hub.SetHomeAgentName("home")
	hub.SetFleetRoster(init4Roster)
	id, ok := hub.RestoreSeatIdentity("init-4", base, "visited", "/Volumes/new/ggai/et", "main")
	if !ok || id != (SeatIdentity{Nick: "init-4", Role: "main", Team: "et"}) {
		t.Fatalf("a carried identity is not the seat's: %+v %v", id, ok)
	}
	if got := seatIdentityFilesIn(dir); len(got) != 3 {
		t.Fatalf("the seat's restore leaves the carried files alone: %v", got)
	}
	// An explicit set for that session makes the identity its own.
	if err := again.SetNickRoleTeam("creator", "dev2", "ggai"); err != nil {
		t.Fatal(err)
	}
	if LoadIdentityCarried(dir) {
		t.Fatal("an explicit set clears the carried mark")
	}
	set := newRosterHub(t)
	set.SetHomeAgentName("home")
	set.SetFleetRoster(init4Roster)
	if id, ok := set.RestoreSeatIdentity("init-4", base, "visited", "/Volumes/new/ggai/et", "main"); !ok || id != (SeatIdentity{Nick: "creator", Role: "dev2", Team: "ggai"}) {
		t.Fatalf("a session identity set explicitly is the seat's: %+v %v", id, ok)
	}
}
