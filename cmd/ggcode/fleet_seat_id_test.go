package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/util"
)

// Seat ids end to end (owner ruling 2027-01-01, option B): a seat is known
// by its LAN identity before the fleet first publishes it, the Room shows
// that id everywhere (the stream's speaker labels, the AGENTS list, the
// rows), every /agent form takes it, and a set_identity renames the seat on
// every surface at once.

// seatHub is a hub wired to the fleet the way startFleet does it (newFleetLAN:
// the identity hooks and the set_identity refresh). Its endpoint is a test
// placeholder (no HTTP is made: the hub's peers are unreachable by design).
func seatHub(t *testing.T, fleet *peers.Fleet) *lanchat.Hub {
	t.Helper()
	hub := lanchat.NewHub("node-me", "tui", "http://node-me", "test-key", lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(hub.Close)
	newFleetLAN(hub, fleet)
	return hub
}

// wireRosterPublish chains the roster publish into the fleet's OnChange the
// way startFleet does (behind the UI refresh): a spawn's joined row and first
// frame then read the identity the hub completed at publish time.
func wireRosterPublish(fleet *peers.Fleet, l *fleetLAN) {
	prev := fleet.OnChange
	fleet.OnChange = func() {
		if prev != nil {
			prev()
		}
		l.publishRoster()
	}
}

// writeSeatIdentity persists a seat identity the way a standalone instance's
// set_identity would have, under <base>/sessions/<sessionID>/.
func writeSeatIdentity(t *testing.T, base, sessionID, nick, role string) {
	t.Helper()
	dir := filepath.Join(base, "sessions", sessionID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for file, value := range map[string]string{"lanchat-nick": nick, "lanchat-role": role} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(value+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestSeatIdentityIsKnownBeforeTheFirstPublish (seat ids, construction
// order): the seat build preloads the identity its session persisted BEFORE
// the fleet adds the seat, so the id every surface reads is the persisted one
// from the first frame and the first roster publish carries it. The
// activation path's restore alone (the earlier order) left the seat on its
// default until the publish - the nick-change flash the owner saw.
func TestSeatIdentityIsKnownBeforeTheFirstPublish(t *testing.T) {
	s, ses := newWiringTestSeat(t)
	fleet := s.host.fleet
	hub := seatHub(t, fleet)
	hub.SetHomeAgentName(homeAgentName)
	s.host.deps.lanchat = hub
	base := t.TempDir()
	s.identityDir = func() string { return base }
	writeSeatIdentity(t, base, ses.ID, "DapperPanda", "developer")
	s.spec = peers.AgentSpec{Name: "worker", Role: "main", Workspace: "/ws/worker"}

	// Without the preload (RestoreSeatIdentity before the Add): the hub only
	// records where to load from, the seat is not in its roster yet, so the
	// fleet has no identity to show and falls back to the roster name.
	s.restoreLANIdentity()
	if got := fleet.SeatID("worker"); got != "worker" {
		t.Fatalf("before the preload the id must be the bare roster name (the RED state), got %q", got)
	}
	// The preload (what the seat build runs before Fleet.Add).
	s.preloadLANIdentity()
	if got := fleet.SeatID("worker"); got != "DapperPanda_developer_agent" {
		t.Fatalf("the preload must make the persisted identity known before the Add, got %q", got)
	}
	if got := s.host.seatID("worker"); got != "DapperPanda_developer_agent" {
		t.Fatalf("the panel label source must read the id, got %q", got)
	}
	// The seat joins and the roster is published once: the first row carries
	// the nick; no second publish changes it (no flash).
	fleet.Build = func(peers.AgentSpec) (peers.Runner, error) { return &fakeRunner{}, nil }
	if _, err := fleet.Spawn(peers.AgentSpec{Name: "worker", Role: "main", Workspace: "/ws/worker"}, &fakeRunner{}, ""); err != nil {
		t.Fatal(err)
	}
	l := &fleetLAN{hub: hub, fleet: fleet, relay: fleet.LAN()}
	l.publishRoster()
	ag, ok := hub.LocalRosterAgent("worker")
	if !ok || ag.Nick != "DapperPanda_developer_agent" {
		t.Fatalf("the first published roster row must carry the persisted nick, got %+v, %v", ag, ok)
	}
	before := hub.SelfParticipant().Agents
	l.publishRoster()
	if after := hub.SelfParticipant().Agents; len(after) != len(before) || after[0] != before[0] {
		t.Fatalf("the roster must be stable after the first publish: %+v vs %+v", before, after)
	}
	// The activation path on top stays idempotent.
	s.restoreLANIdentity()
	if got := fleet.SeatID("worker"); got != "DapperPanda_developer_agent" {
		t.Fatalf("restoreLANIdentity after the preload must keep the id, got %q", got)
	}
}

// TestBuildPeerSeatPreloadsIdentityBeforeAdd: the real seat build (a resumed
// session whose directory holds the identity) knows the seat's id before the
// fleet adds it, and the first roster publish carries it.
func TestBuildPeerSeatPreloadsIdentityBeforeAdd(t *testing.T) {
	lh := newLifecycleHost(t)
	fleet := lh.host.fleet
	hub := seatHub(t, fleet)
	lh.host.deps.lanchat = hub
	hub.SetHomeAgentName(homeAgentName)
	// A session the seat resumes, with the identity a standalone instance of
	// it set (under the config dir's lanchat/, where the seat's restore and
	// set_identity look).
	ses := newOpenTUISession(lh.cfg, lh.ws)
	if err := lh.store.Save(ses); err != nil {
		t.Fatal(err)
	}
	// util.HomeDir honours the HOME override the way the seat's restore does
	// (os.UserHomeDir bypasses it; TestNoDirectOsUserHomeDirOutsideUtil).
	base := filepath.Join(util.HomeDir(), ".ggcode", "lanchat")
	writeSeatIdentity(t, base, ses.ID, "DapperPanda", "developer")
	seat := lh.buildSeat(t, ses.ID)
	if got := fleet.SeatID("worker"); got != "DapperPanda_developer_agent" {
		t.Fatalf("the built seat must be known by its persisted id before any Add, got %q", got)
	}
	fleet.Build = func(peers.AgentSpec) (peers.Runner, error) { return &fakeRunner{}, nil }
	if err := fleet.Add(&peers.Agent{Name: "worker", Role: "main", Workspace: lh.ws, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, seat); err != nil {
		t.Fatal(err)
	}
	(&fleetLAN{hub: hub, fleet: fleet, relay: fleet.LAN()}).publishRoster()
	ag, ok := hub.LocalRosterAgent("worker")
	if !ok || ag.Nick != "DapperPanda_developer_agent" {
		t.Fatalf("the first published roster row must carry the persisted nick, got %+v, %v", ag, ok)
	}
	if seat.spec.Name != "worker" {
		t.Fatalf("the roster name stays the internal key, got %q", seat.spec.Name)
	}
}

// TestRoomShowsSeatIDsAndFollowsSetIdentity: the Room stream's speaker
// labels and the AGENTS list show a seat by its id, never by its roster
// name; a post @<id> wakes it; after set_identity the Room shows the new id
// everywhere at once, the NEW id wakes the seat and the OLD one no longer
// does; the /agent forms take the id.
func TestRoomShowsSeatIDsAndFollowsSetIdentity(t *testing.T) {
	fleet, ui, runners, sim := roomUI(t)
	hub := seatHub(t, fleet)
	ui.fleetLAN = &fleetLAN{hub: hub, fleet: fleet, relay: fleet.LAN()}
	wireRosterPublish(fleet, ui.fleetLAN)
	seatRunner, err := fleet.Build(peers.AgentSpec{Name: "init-4", Role: "main", Workspace: "/ws/seat-four"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fleet.Spawn(peers.AgentSpec{Name: "init-4", Role: "main", Workspace: "/ws/seat-four", SpawnedBy: "human"}, seatRunner, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := fleet.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	ui.app.Post(ui.refresh)
	// The default identity (no set_identity yet): the AGENTS list and the
	// stream name the seat by it - the joined row too - and the roster name
	// is nowhere.
	screen := waitScreen(t, ui.app, sim, "init-4_main_agent")
	waitRoomText(t, fleet, "init-4_main_agent joined:")
	if strings.Contains(screen, "init-4 ") {
		t.Fatalf("the roster name must not show in the Room:\n%s", screen)
	}
	// set_identity renames the seat on every surface at once (the hub's hook
	// rebuilds the fleet's ids and announces the change).
	if _, err := hub.SetSeatIdentity("init-4", "DapperPanda", "developer", ""); err != nil {
		t.Fatal(err)
	}
	screen = waitScreen(t, ui.app, sim, "DapperPanda_developer_agent")
	// The AGENTS list and the completions name the seat by the new id only;
	// the joined row's text is history and keeps the id the seat had when it
	// joined.
	for _, c := range ui.agentNames("") {
		if c.Name == "init-4" || c.Name == "init-4_main_agent" {
			t.Fatalf("the completions must offer the new id only, got %+v", ui.agentNames(""))
		}
	}
	if got := fleet.SeatID("init-4"); got != "DapperPanda_developer_agent" {
		t.Fatalf("fleet id = %q", got)
	}
	// A post by the NEW id wakes the seat and the row's speaker label is the
	// id; the old id addresses nobody.
	if _, err := fleet.HumanSay("@DapperPanda_developer_agent status?"); err != nil {
		t.Fatal(err)
	}
	got := waitRunnerTexts(t, runners["init-4"], 1)
	if !strings.HasPrefix(got[0], "[Room] DapperPanda_developer_agent was woken") {
		t.Fatalf("the digest must name the seat by its new id, got %q", got[0])
	}
	waitScreen(t, ui.app, sim, "@DapperPanda_developer_agent status?")
	if fleet.Addressed(peers.Message{Text: "@init-4_main_agent hi"}, "init-4") {
		t.Fatal("the old id must no longer address the seat")
	}
	// /agent by seat id: direct, subscribe, list, show.
	if !ui.Command("/agent DapperPanda_developer_agent ping by id") {
		t.Fatal("/agent <id> <text> must be taken")
	}
	got = waitRunnerTexts(t, runners["init-4"], 2)
	if got[1] != "ping by id" {
		t.Fatalf("Direct by seat id must be verbatim, got %q", got[1])
	}
	if !ui.Command("/agent subscribe dapperpanda_developer all") {
		t.Fatal("/agent subscribe <id> must be taken")
	}
	if fleet.Room().Subscription("init-4") != peers.SubAll {
		t.Fatal("subscribe by the composite must land on the seat")
	}
	// The fixture's catalog is zh: the notice reads "<id> 的唤醒规则已改为 all".
	waitRoomText(t, fleet, "DapperPanda_developer_agent 的唤醒规则已改为 all")
	if !ui.Command("/agent list") {
		t.Fatal("/agent list must be taken")
	}
	waitRoomText(t, fleet, "- DapperPanda_developer_agent ·")
	// The completion offers the ids.
	for _, c := range ui.agentNames("") {
		if c.Name == "init-4" {
			t.Fatalf("completion must offer the seat id, got %+v", ui.agentNames(""))
		}
	}
	// /all mentions the ids (roster order); the row reads them.
	ui.Command("/all standup")
	waitRoomText(t, fleet, "@"+fleet.SeatID(homeAgentName)+" @DapperPanda_developer_agent standup")
}

// TestRoomSeatIDRowsFromHistory: rows persisted under a roster name (the
// Room log of an earlier build) render through the id at display time.
func TestRoomSeatIDRowsFromHistory(t *testing.T) {
	fleet, ui, _, sim := roomUI(t)
	hub := seatHub(t, fleet)
	ui.fleetLAN = &fleetLAN{hub: hub, fleet: fleet, relay: fleet.LAN()}
	wireRosterPublish(fleet, ui.fleetLAN)
	if _, err := fleet.Spawn(peers.AgentSpec{Name: "init-4", Role: "main", Workspace: "/ws/seat-four"}, &fakeRunner{}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := fleet.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	if _, err := hub.SetSeatIdentity("init-4", "DapperPanda", "developer", ""); err != nil {
		t.Fatal(err)
	}
	// A row persisted by an earlier build: the speaker is the roster name.
	if _, err := fleet.Room().Append(peers.Message{From: "init-4", Kind: peers.KindPost, Text: "an old row"}); err != nil {
		t.Fatal(err)
	}
	ui.app.Post(ui.refresh)
	screen := waitScreen(t, ui.app, sim, "an old row")
	// The stream's speaker column is capped (roomNameMaxWidth): the label is
	// the id's head, never the roster name.
	if !strings.Contains(screen, "DapperPanda_develop") || strings.Contains(screen, "init-4 ") {
		t.Fatalf("history must render the speaker through the id:\n%s", screen)
	}
}

// TestFleetIMLinesNameSeatsByID: the IM relay's roster, lines and status rows
// name a seat by its id (the human's inbox never shows the roster name).
func TestFleetIMLinesNameSeatsByID(t *testing.T) {
	f, _ := newIMTestFleet(t)
	hub := seatHub(t, f)
	(&fleetLAN{hub: hub, fleet: f, relay: f.LAN()}).publishRoster()
	if _, err := hub.SetSeatIdentity("reviewer", "DapperPanda", "developer", ""); err != nil {
		t.Fatal(err)
	}
	fim := &fleetIM{fleet: f, host: nil, ui: nil}
	agents := fim.Agents()
	var reviewer im.RoomAgent
	for _, a := range agents {
		if a.Name == "reviewer" {
			reviewer = a
		}
	}
	if reviewer.ID != "DapperPanda_developer_agent" || reviewer.Role != "reviewer" {
		t.Fatalf("the roster row carries the seat id for the lines: %+v", reviewer)
	}
	post := imRoomPost(f, 9, peers.RoomPostData{From: "reviewer", Kind: peers.KindPost, Text: "does the build pass?"})
	if post.From != "DapperPanda_developer_agent" || post.Role != "" {
		t.Fatalf("the IM line's speaker is the seat id (no second role): %+v", post)
	}
	if row := fim.statusRow("reviewer", peers.AgentStatusData{Status: peers.StatusWorking}); row != "" {
		t.Fatalf("idle -> working is noise, got %q", row)
	}
	if row := fim.statusRow("reviewer", peers.AgentStatusData{Status: peers.StatusIdle}); row != "DapperPanda_developer_agent finished" {
		t.Fatalf("the status row names the seat by its id, got %q", row)
	}
}

// TestFleetLANSeatDMBySeatIDRoutesToTheSeat: a LAN DM whose to_agent is a
// seat's id (its LAN agent nick or the composite) enters the Room as a post
// to that seat under its roster name (the internal key) and wakes it.
func TestFleetLANSeatDMBySeatIDRoutesToTheSeat(t *testing.T) {
	fleet, l, hub, tester := identityFleet(t)
	if _, err := hub.SetSeatIdentity("tester", "qa", "dev", "gg"); err != nil {
		t.Fatal(err)
	}
	for _, to := range []string{"qa_dev", "qa_dev_agent"} {
		msg := lanchat.Message{ID: "dm-" + to, FromNick: homeAgentName, FromNodeID: "node-me", FromRole: lanchat.RoleAgent,
			ToNodeID: "node-me", ToRole: lanchat.RoleAgent, ToAgent: to, Content: "check the login form " + to}
		if !l.room(msg) {
			t.Fatalf("a DM naming the seat by %q must enter the Room", to)
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && len(runnerTexts(tester)) < 2 {
		time.Sleep(5 * time.Millisecond)
	}
	if got := runnerTexts(tester); len(got) != 2 {
		t.Fatalf("the seat must be woken once per DM, got %#v", got)
	}
	hist := fleet.Room().Since(0)
	for _, m := range hist {
		if m.From == homeAgentName && (len(m.Mentions) != 1 || m.Mentions[0] != "tester") {
			t.Fatalf("the post mentions the seat by its roster name (the key): %+v", m)
		}
	}
	// A remote sender naming the seat by its id on the wire prefix is named
	// back by it: the reply's ToAgent is the id the sender used.
	hub.HandlePresence(lanchat.Participant{NodeID: "node-zoe", HumanNick: "zoe", AgentNick: "zoe_dev_agent", Endpoint: "http://node-zoe", Online: true,
		Agents: []lanchat.AgentInfo{{Name: "zoe_seat", Role: "main"}}})
	if !l.room(lanchat.Message{FromNick: "zoe_seat", FromNodeID: "node-zoe", FromRole: lanchat.RoleAgent,
		ToNodeID: "node-me", ToRole: lanchat.RoleAgent, ToAgent: "qa_dev_agent", Content: "tester, is the API up?"}) {
		t.Fatal("a remote DM naming our seat by its id must enter the Room")
	}
	if members := l.remoteMembers(); len(members) != 1 || members[0] != "zoe/zoe_seat" {
		t.Fatalf("the sending seat must be the remote member: %v", members)
	}
	if _, err := fleet.Say("tester", "yes, since 9:00"); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && len(hub.Messages()) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	ms := hub.Messages()
	if len(ms) != 1 || ms[0].FromNick != "qa_dev_agent" || ms[0].ToAgent != "zoe_seat" || !strings.HasPrefix(ms[0].Content, "<qa_dev_agent> yes") {
		t.Fatalf("the reply must go out under the seat's id, naming the sender's seat: %+v", ms)
	}
}
