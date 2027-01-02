package lanchat

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The seat identity log (owner report 2027-01-02: a seat came back after a
// restart as a derived identity and the debug ring had already rolled past
// the restore lines that would have said why). Every event that gives a seat
// its LAN identity is appended to <lanchat dir>/identity.log: a preload (the
// spawn path, before the roster row), the reload by the publish that lists
// the seat again, a restore on activation, a set_identity, and a restore
// that waits for the seat to join the roster. Each line names the session
// directory and whether the identity came from its files or is the seat's
// default - the two facts that tell a persisted stale value from a roster
// rewrite.
func TestSeatIdentityLogRecordsEveryIdentityEvent(t *testing.T) {
	hub := newRosterHub(t)
	hub.SetHomeAgentName("home")
	base := t.TempDir()
	dir := filepath.Join(base, "sessions", "s-k3s")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for f, v := range map[string]string{"lanchat-nick": "ggops_homeops", "lanchat-role": "homeops", "lanchat-team": "infra-k3s", "lanchat-team-explicit": "1"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// The spawn path: the identity loads before the seat joins the roster.
	if id, ok := hub.PreloadSeatIdentity("k3s", base, "s-k3s", "/Volumes/new/ggai/infra-k3s", "main"); !ok || id.Nick != "ggops" {
		t.Fatalf("preloaded = %+v %v", id, ok)
	}
	// The publish after the Add consumes the pending entry.
	hub.SetFleetRoster([]AgentInfo{
		{Name: "home", Role: "main", Workspace: "/w/host"},
		{Name: "k3s", Role: "main", Workspace: "/Volumes/new/ggai/infra-k3s"},
		{Name: "app", Role: "main", Workspace: "/Volumes/new/ggai/ggai"},
	})
	// Activation: a session without persisted files leaves the seat on its default.
	if id, ok := hub.RestoreSeatIdentity("app", base, "s-app", "/Volumes/new/ggai/ggai", "main"); !ok || id.Nick != "app" || id.Team != "ggai" {
		t.Fatalf("restored default = %+v %v", id, ok)
	}
	// set_identity records what it replaced.
	if _, err := hub.SetSeatIdentity("app", "creator", "", ""); err != nil {
		t.Fatal(err)
	}
	// A seat outside the roster: the restore waits (pending), no identity yet.
	if _, ok := hub.RestoreSeatIdentity("ghost", base, "s-ghost", "/w", "main"); ok {
		t.Fatal("a name outside the roster must be refused")
	}

	got, err := os.ReadFile(hub.seatIdentityLogPath())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(got), "\n"), "\n")
	want := []string{
		"kind=preload seat=k3s dir=" + dir + " nick=ggops role=homeops team=infra-k3s ok=true source=persisted",
		"kind=reload seat=k3s dir=" + dir + " nick=ggops role=homeops team=infra-k3s ok=true source=persisted",
		"kind=restore seat=app dir=" + filepath.Join(base, "sessions", "s-app") + " nick=app role=main team=ggai ok=true source=default",
		"kind=set seat=app dir=" + filepath.Join(base, "sessions", "s-app") + " nick=creator role=main team=ggai ok=true source=set prev_nick=app prev_role=main prev_team=ggai",
		"kind=restore seat=ghost dir=" + filepath.Join(base, "sessions", "s-ghost") + " nick= role= team= ok=false source=pending",
	}
	if len(lines) != len(want) {
		t.Fatalf("lines = %d, want %d:\n%s", len(lines), len(want), got)
	}
	stamp := regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2}) `)
	for i, line := range lines {
		if !stamp.MatchString(line) {
			t.Fatalf("line %d has no timestamp: %q", i, line)
		}
		if rest := stamp.ReplaceAllString(line, ""); rest != want[i] {
			t.Fatalf("line %d =\n  %s\nwant\n  %s", i, rest, want[i])
		}
	}
}

// A value with a newline or a tab in it never breaks the one-line-per-event
// format the log is read by.
func TestSeatIdentityLogLineStaysOneLine(t *testing.T) {
	hub := newRosterHub(t)
	hub.SetFleetRoster([]AgentInfo{{Name: "app", Role: "main", Workspace: "/w"}})
	if _, err := hub.SetSeatIdentity("app", "cre_ator", "", ""); err == nil {
		t.Fatal("a nick with an underscore must be refused by identityPart")
	}
	// The refusal is not logged; a valid set with a tab in the team is, on one line.
	if _, err := hub.SetSeatIdentity("app", "creator", "", "team\twith\ttabs"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(hub.seatIdentityLogPath())
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(got), "\n"); n != 1 {
		t.Fatalf("lines = %d, want 1:\n%s", n, got)
	}
	if strings.ContainsAny(strings.TrimRight(string(got), "\n"), "\t\r") {
		t.Fatalf("a tab or CR leaked into the line: %q", got)
	}
}

// The log is bounded: a file at the limit is rotated to identity.log.1 and
// the event starts a fresh file.
func TestSeatIdentityLogRotates(t *testing.T) {
	hub := newRosterHub(t)
	hub.SetFleetRoster([]AgentInfo{{Name: "app", Role: "main", Workspace: "/w"}})
	path := hub.seatIdentityLogPath()
	big := make([]byte, seatIdentityLogMaxBytes)
	for i := range big {
		big[i] = 'x'
	}
	if err := os.WriteFile(path, big, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := hub.SetSeatIdentity("app", "creator", "", ""); err != nil {
		t.Fatal(err)
	}
	rotated, err := os.ReadFile(path + ".1")
	if err != nil || len(rotated) != seatIdentityLogMaxBytes {
		t.Fatalf("rotated file = %d bytes, err %v", len(rotated), err)
	}
	fresh, err := os.ReadFile(path)
	if err != nil || strings.Count(string(fresh), "\n") != 1 {
		t.Fatalf("fresh file = %q, err %v", fresh, err)
	}
}

// A session switch stamps the process identity into a session directory that
// holds none (SetSessionID) - the writer that put derived values into old
// sessions' directories. The log names the directory and the parts written,
// and stays in the base dir while the store moves to the session directory.
func TestSeatIdentityLogRecordsTheSessionStampInTheBaseDir(t *testing.T) {
	hub := newRosterHub(t)
	base := t.TempDir()
	logPath := hub.seatIdentityLogPath()
	hub.SetSessionID(base, "s-empty")
	// The store followed the session; the log did not.
	if hub.store.dir != filepath.Join(base, "sessions", "s-empty") {
		t.Fatalf("store dir = %q", hub.store.dir)
	}
	if hub.seatIdentityLogPath() != logPath {
		t.Fatalf("log path moved with the session: %q", hub.seatIdentityLogPath())
	}
	got, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.TrimRight(string(got), "\n")
	for _, want := range []string{" kind=stamp ", " dir=" + filepath.Join(base, "sessions", "s-empty") + " ", " ok=true source=process stamped=nick-role-team"} {
		if !strings.Contains(line, want) {
			t.Fatalf("stamp line %q lacks %q", line, want)
		}
	}
	if strings.Count(line, "\n") != 0 {
		t.Fatalf("one stamp, one line: %q", got)
	}
	// A directory that already holds the nick and role is read back, not
	// stamped again; the team is, every time, because a stamp never writes the
	// explicit-team marker (the team keeps following the workspace) - exactly
	// the repetition the log makes visible.
	hub.SetSessionID(base, "s-empty")
	again, _ := os.ReadFile(logPath)
	lines := strings.Split(strings.TrimRight(string(again), "\n"), "\n")
	if len(lines) != 2 || !strings.HasSuffix(lines[1], "stamped=team") {
		t.Fatalf("a second switch to the same session must log the team stamp only:\n%s", again)
	}
	// What the stamp wrote is what a seat restoring the session reads.
	if nick, _ := LoadNick(hub.store.dir); nick != hub.humanNick {
		t.Fatalf("stamped nick = %q, process nick = %q", nick, hub.humanNick)
	}
}

// A seat whose store holds no identity (doodra / meetipal after the 18:05
// restart of 2027-01-02: a session directory that does not exist, no seat
// record) stays on its default and is neither re-read nor logged by every
// roster publish - the one line is its activation (restore, default). A
// set_identity that persists while the seat is absent is still picked up
// when the row comes back, and logged once.
func TestSeatIdentityLogReloadWithoutAStoredIdentityIsLoggedOnce(t *testing.T) {
	hub := newRosterHub(t)
	hub.SetHomeAgentName("home")
	base := t.TempDir()
	row := AgentInfo{Name: "doodra", Role: "doodra", Workspace: "/w/GGAiDoodle"}
	hub.SetFleetRoster([]AgentInfo{{Name: "home", Role: "main"}, row})
	// Activation: the session directory does not exist, so the seat is on its
	// default - computed per publish, never stored - the doodra case.
	if id, ok := hub.RestoreSeatIdentity("doodra", base, "s-never-written", row.Workspace, row.Role); !ok || id.Nick != "doodra" {
		t.Fatalf("restored = %+v %v", id, ok)
	}
	logPath := hub.seatIdentityLogPath()
	logged := func() []string {
		got, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, l := range strings.Split(strings.TrimRight(string(got), "\n"), "\n") {
			if strings.Contains(l, " seat=doodra ") {
				out = append(out, l)
			}
		}
		return out
	}
	// Six publishes (status flips republish the roster): the row never leaves
	// the roster, and nothing is re-read or logged per publish.
	for i := 0; i < 3; i++ {
		hub.SetFleetRoster([]AgentInfo{{Name: "home", Role: "main"}, row})
		busy := row
		busy.Status = "working"
		hub.SetFleetRoster([]AgentInfo{{Name: "home", Role: "main"}, busy})
	}
	lines := logged()
	if len(lines) != 1 {
		t.Fatalf("lines for the seat = %d, want its activation only:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	if !strings.Contains(lines[0], "kind=restore ") || !strings.HasSuffix(lines[0], "ok=true source=default") {
		t.Fatalf("the activation line = %q", lines[0])
	}
	// The roster row carries the seat's default, like any seat that never
	// ran set_identity.
	for _, a := range hub.SelfParticipant().Agents {
		if a.Name == "doodra" && a.Nick != "doodra_doodra_agent" {
			t.Fatalf("default identity on the row: %+v", a)
		}
	}

	// set_identity persists into the seat store (a value other than the
	// default - a same-value re-set is a no-op); the seat leaves a publish
	// and comes back: the reload reads it and logs it - once, however many
	// times the row returns afterwards.
	if _, err := hub.SetSeatIdentity("doodra", "Doodra", "", ""); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		hub.SetFleetRoster([]AgentInfo{{Name: "home", Role: "main"}}) // the seat is left out
		hub.SetFleetRoster([]AgentInfo{{Name: "home", Role: "main"}, row})
	}
	lines = logged()
	reloadPersisted := 0
	for _, l := range lines {
		if strings.Contains(l, "kind=reload ") && strings.HasSuffix(l, "ok=true source=persisted") {
			reloadPersisted++
		}
	}
	if reloadPersisted != 1 || len(lines) != 3 {
		t.Fatalf("lines = %d (persisted reloads %d), want 3 - activation, set, one reload (1):%s", len(lines), reloadPersisted, strings.Join(append([]string{""}, lines...), "\n"))
	}
	for _, a := range hub.SelfParticipant().Agents {
		if a.Name == "doodra" && a.Nick != "Doodra_doodra_agent" {
			t.Fatalf("the restored identity on the row: %+v", a)
		}
	}
}
