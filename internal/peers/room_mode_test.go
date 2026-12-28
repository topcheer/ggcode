package peers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// roomFleet is a fleet with the home agent and (optionally) one worker.
func roomFleet(t *testing.T, worker bool) (*Fleet, map[string]*fakeRunner, string) {
	t.Helper()
	f, runners, _ := newTestFleet(t, 0)
	if _, err := f.Spawn(AgentSpec{Name: "dev", Role: "developer", Workspace: "/host/ws", Home: true}, &fakeRunner{}, ""); err != nil {
		t.Fatal(err)
	}
	if worker {
		if err := f.Add(&Agent{Name: "alice", Role: "developer", Workspace: "/host/ws", Status: StatusIdle, Ring: NewRing(10)}, &fakeRunner{}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.EnsureHost(); err != nil {
			t.Fatal(err)
		}
	}
	return f, runners, f.roomDir
}

// TestStartRoomWithOnlyHome: /room in single-agent mode brings the Room host
// up beside home (the two of them in the Room), Room mode is on and
// persisted, and a second /room changes nothing.
func TestStartRoomWithOnlyHome(t *testing.T) {
	f, runners, dir := roomFleet(t, false)
	if f.RoomActive() || f.RoomOn() {
		t.Fatal("a single-agent fleet has no Room")
	}
	a, err := f.StartRoom()
	if err != nil {
		t.Fatal(err)
	}
	if a == nil || a.Name != NameRoom || !f.RoomActive() || !f.RoomOn() {
		t.Fatalf("StartRoom must bring the host up: %+v active=%v on=%v", a, f.RoomActive(), f.RoomOn())
	}
	if len(f.Agents()) != 2 {
		t.Fatalf("the Room holds room + home: %+v", f.Agents())
	}
	if runners[NameRoom] == nil {
		t.Fatal("the host was not built")
	}
	raw, err := os.ReadFile(filepath.Join(dir, MetaFile))
	if err != nil || !strings.Contains(string(raw), `"on":true`) {
		t.Fatalf("meta.json must record Room mode: %q %v", raw, err)
	}
	// Already on: a no-op (same host, no rebuild).
	again, err := f.StartRoom()
	if err != nil || again != a {
		t.Fatalf("a second StartRoom must be a no-op: %v %v", again, err)
	}
	if f.RoomName() != "" {
		t.Fatalf("the Room is unnamed until the human names it: %q", f.RoomName())
	}
}

// TestRoomModeKeepsTheHostWhenWorkersLeave: with Room mode on, closing the
// last worker keeps the host; with it off (spawn-driven), the host goes.
func TestRoomModeKeepsTheHostWhenWorkersLeave(t *testing.T) {
	f, _, _ := roomFleet(t, true)
	if !f.RoomActive() {
		t.Fatal("two agents bring the host up")
	}
	if pending, err := f.Close("alice", Human, true); pending || err != nil {
		t.Fatalf("close alice: %v %v", pending, err)
	}
	if f.RoomActive() {
		t.Fatal("without Room mode the host leaves with its last worker")
	}
	if err := f.Add(&Agent{Name: "alice", Role: "developer", Workspace: "/host/ws", Status: StatusIdle, Ring: NewRing(10)}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.StartRoom(); err != nil {
		t.Fatal(err)
	}
	if pending, err := f.Close("alice", Human, true); pending || err != nil {
		t.Fatalf("close alice: %v %v", pending, err)
	}
	if !f.RoomActive() || len(f.Agents()) != 2 {
		t.Fatalf("Room mode keeps the host: active=%v agents=%+v", f.RoomActive(), f.Agents())
	}
}

// TestCloseRoomDeletesThePersistedState: /room close leaves home only and
// deletes the log, the roster rows, the board's plans, the claims and the
// meta; remote members are forgotten; the next start is single-agent.
func TestCloseRoomDeletesThePersistedState(t *testing.T) {
	f, _, dir := roomFleet(t, true)
	if _, err := f.HumanSay("build the login API"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Say("alice", "on it"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.board.CreatePlan("login", "ship it", "alice", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Claims().Claim("alice", []string{"/host/ws/a.go"}, time.Minute); err != nil {
		t.Fatal(err)
	}
	relay := f.LAN()
	if _, err := relay.Inbound(t.Context(), LANInbound{Nick: "box", NodeID: "n-box", Role: RoleHuman, Content: "hi"}); err != nil {
		t.Fatal(err)
	}
	if len(f.RemoteMembers()) != 1 {
		t.Fatal("the remote member must be listed before the close")
	}
	if err := f.CloseRoom(); err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0)
	for _, a := range f.Agents() {
		names = append(names, a.Name)
	}
	if strings.Join(names, ",") != "dev" || f.RoomActive() || f.RoomOn() {
		t.Fatalf("only home stays: %v active=%v on=%v", names, f.RoomActive(), f.RoomOn())
	}
	// Only the closing notice (a system row) is in the log afterwards.
	var posts []Message
	for _, m := range f.Room().Messages() {
		if !IsSystem(m) {
			posts = append(posts, m)
		}
	}
	if len(posts) != 0 {
		t.Fatalf("the log must be empty: %+v", posts)
	}
	// On disk the log holds that one system line only.
	raw, err := os.ReadFile(filepath.Join(dir, "room.jsonl"))
	if err != nil || strings.Count(string(raw), "\n") != 1 || !strings.Contains(string(raw), "system") {
		t.Fatalf("room.jsonl must hold only the closing notice: %q %v", raw, err)
	}
	if plans := f.board.Plans(); len(plans) != 0 {
		t.Fatalf("the board must be empty: %v", plans)
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "board")); len(entries) != 0 {
		t.Fatalf("plan files must be deleted: %v", entries)
	}
	if _, err := os.Stat(filepath.Join(dir, ClaimsFile)); !os.IsNotExist(err) {
		t.Fatalf("claims.json must be deleted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, MetaFile)); !os.IsNotExist(err) {
		t.Fatalf("meta.json must be deleted: %v", err)
	}
	if remote := f.RemoteMembers(); len(remote) != 0 {
		t.Fatalf("remote members must be forgotten: %v", remote)
	}
	disk, err := LoadRoster(filepath.Join(dir, "agents.json"))
	if err != nil || len(disk) != 1 || disk[0].Name != "dev" {
		t.Fatalf("the roster keeps home only: %+v %v", disk, err)
	}
	// The Room still works after the reset (a fresh log).
	if _, err := f.HumanSay("hello again"); err != nil {
		t.Fatal(err)
	}
	if msgs := f.Room().Messages(); len(msgs) != 2 {
		t.Fatalf("the reset Room must take new posts: %+v", msgs)
	}
}

// TestRoomNamePersists: a name is reduced, stored in meta.json, restored
// by the next start; invalid names are refused; the default is "".
func TestRoomNamePersists(t *testing.T) {
	f, _, dir := roomFleet(t, false)
	if err := f.SetRoomName("  nova \t room  "); err != nil {
		t.Fatal(err)
	}
	if got := f.RoomName(); got != "nova room" {
		t.Fatalf("RoomName = %q", got)
	}
	if got := f.RoomDisplay("fallback"); got != "nova room" {
		t.Fatalf("RoomDisplay = %q", got)
	}
	raw, err := os.ReadFile(filepath.Join(dir, MetaFile))
	if err != nil || !strings.Contains(string(raw), `"name":"nova room"`) {
		t.Fatalf("meta.json = %q %v", raw, err)
	}
	for _, bad := range []string{"", "   ", "a\x1b[31mb", strings.Repeat("x", MaxRoomName+1)} {
		if err := f.SetRoomName(bad); err == nil {
			t.Fatalf("%q must be refused", bad)
		}
	}
	// A restart restores the name (and the switch).
	if _, err := f.StartRoom(); err != nil {
		t.Fatal(err)
	}
	again, err := NewFleet(FleetConfig{HostWorkspace: "/host/ws", RoomDir: dir, Build: fakeBuild(map[string]*fakeRunner{}, map[string]bool{})})
	if err != nil {
		t.Fatal(err)
	}
	if !again.RoomOn() || again.RoomName() != "nova room" {
		t.Fatalf("restart: on=%v name=%q", again.RoomOn(), again.RoomName())
	}
	// Without a name the header default is the host's.
	if err := again.SetRoomName(""); err == nil {
		t.Fatal("an empty name is refused")
	}
	if f2, _, _ := roomFleet(t, false); f2.RoomDisplay("") != DefaultRoomName || f2.RoomDisplay("nick") != "nick" {
		t.Fatal("the display falls back to the host's default")
	}
}
