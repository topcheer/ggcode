package peers

import (
	"strings"
	"sync"
	"testing"
	"time"
)

// Seat ids (owner ruling 2027-01-01, option B): the id every surface shows
// for a seat is its LAN identity - the nick_role agent nick - and every id
// a surface takes (the roster name, the composite, the agent nick) resolves
// to the seat. These pins run against a fleet whose identity hook is a map
// (what the host wires from lanchat.Hub.SeatIdentityOf).

// seatIDs is a test's identity hook: roster name -> nick and role.
type seatIDs struct {
	mu      sync.Mutex
	nick    map[string]string
	role    map[string]string
	process string
}

func (s *seatIDs) identity() LANIdentity {
	return func(agent string) (string, string, bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		nick, ok := s.nick[agent]
		if !ok {
			return "", "", false
		}
		return nick, s.role[agent], true
	}
}

func (s *seatIDs) processNick() ProcessIdentity {
	return func() string {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.process
	}
}

func (s *seatIDs) set(seat, nick, role string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nick == nil {
		s.nick, s.role = map[string]string{}, map[string]string{}
	}
	s.nick[seat], s.role[seat] = nick, role
}

// idFleet is a fleet with home, a seat "init-4" carrying the identity
// DapperPanda/developer and its Room host.
func idFleet(t *testing.T) (*Fleet, map[string]*fakeRunner, *seatIDs) {
	t.Helper()
	f, runners, _ := newTestFleet(t, 0)
	ids := &seatIDs{process: "asc_dev_agent"}
	ids.set("init-4", "DapperPanda", "developer")
	f.SetLANIdentity(ids.identity())
	f.SetProcessIdentity(ids.processNick())
	home, _ := f.Build(AgentSpec{Name: "home"})
	if _, err := f.Spawn(AgentSpec{Name: "home", Role: "main", Workspace: "/host/ws", Home: true}, home, ""); err != nil {
		t.Fatal(err)
	}
	seat, _ := f.Build(AgentSpec{Name: "init-4"})
	if _, err := f.Spawn(AgentSpec{Name: "init-4", Role: "main", Workspace: "/wt/seat-ws", SpawnedBy: "home"}, seat, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	return f, runners, ids
}

// TestSeatIDAndResolveSeat: the id table - the roster name, the composite and
// the LAN agent nick all address the seat (case-insensitively); home is known
// by its process agent nick, the Room host as "room"; the human, a remote
// member and an unknown name resolve to nothing and show as they are.
func TestSeatIDAndResolveSeat(t *testing.T) {
	f, _, _ := idFleet(t)
	for _, c := range []struct{ name, want string }{
		{"init-4", "DapperPanda_developer_agent"},
		{"home", "asc_dev_agent"},
		{"room", "room"},
		{"human", "human"},
		{"system", "system"},
		{"zoe/human", "zoe/human"},
		{"ghost", "ghost"},
		{"", ""},
	} {
		if got := f.SeatID(c.name); got != c.want {
			t.Errorf("SeatID(%q) = %q, want %q", c.name, got, c.want)
		}
	}
	for _, c := range []struct {
		id   string
		want string
		ok   bool
	}{
		{"init-4", "init-4", true}, // the roster name (backward compat)
		{"Init-4", "init-4", true},
		{"DapperPanda_developer", "init-4", true}, // the nick_role composite
		{"dapperpanda_developer", "init-4", true},
		{"DapperPanda_developer_agent", "init-4", true}, // the LAN agent nick
		{"DAPPERPANDA_DEVELOPER_AGENT", "init-4", true},
		{" asc_dev_agent ", "home", true},
		{"home", "home", true},
		{"room", "room", true},
		{"human", "", false},
		{"nobody", "", false},
		{"", "", false},
	} {
		got, ok := f.ResolveSeat(c.id)
		if got != c.want || ok != c.ok {
			t.Errorf("ResolveSeat(%q) = %q, %v; want %q, %v", c.id, got, ok, c.want, c.ok)
		}
	}
	// Every id-taking surface resolves: Agent, Direct, Subscribe, SetFocus,
	// Close's refusal names the seat.
	if a, ok := f.Agent("DapperPanda_developer_agent"); !ok || a.Name != "init-4" {
		t.Fatalf("Agent by seat id = %v, %v", a, ok)
	}
	if err := f.Subscribe("dapperpanda_developer", SubAll); err != nil {
		t.Fatalf("Subscribe by composite: %v", err)
	}
	if f.Room().Subscription("init-4") != SubAll {
		t.Fatal("the subscription must land on the roster name")
	}
	if err := f.SetFocus("DapperPanda_developer_agent"); err != nil || f.Focus() != "init-4" {
		t.Fatalf("SetFocus by seat id: %v, focus %q", err, f.Focus())
	}
	if err := f.Direct("DapperPanda_developer_agent", "ping"); err != nil {
		t.Fatalf("Direct by seat id: %v", err)
	}
	if a, ok := f.AgentInfo("DapperPanda_developer"); !ok || a.Name != "init-4" || a.SeatID != "DapperPanda_developer_agent" {
		t.Fatalf("AgentInfo by composite = %+v, %v", a, ok)
	}
}

// TestFleetSummaryShowsSeatIDs: fleet_summary names every seat by its LAN id
// and never by its roster name - the model reads the ids it must address.
func TestFleetSummaryShowsSeatIDs(t *testing.T) {
	f, _, _ := idFleet(t)
	f.SetAgentModel("init-4", "glm-5.3")
	sum := f.Summary("init-4")
	for _, want := range []string{"you are DapperPanda_developer_agent", "- DapperPanda_developer_agent · main ·", "- asc_dev_agent · main ·", "- room · room ·"} {
		if !strings.Contains(sum, want) {
			t.Errorf("summary lacks %q:\n%s", want, sum)
		}
	}
	if strings.Contains(sum, "init-4") || strings.Contains(sum, "- home ") {
		t.Errorf("summary shows a roster name:\n%s", sum)
	}
	// The roster rows the LAN presence keys on keep the names (Roster), the
	// single row a surface shows carries the seat id beside it (AgentInfo).
	for _, a := range f.Roster() {
		if a.SeatID != "" {
			t.Errorf("Roster must not carry seat ids (the hub keys on names): %+v", a)
		}
	}
}

// TestRoomMentionBySeatIDWakesTheSeat: a Room post @<seat id> wakes the seat,
// the digest it receives names it and the speakers by their ids, and the
// roster-name mention still works (what every earlier surface sends).
func TestRoomMentionBySeatIDWakesTheSeat(t *testing.T) {
	f, runners, _ := idFleet(t)
	f.HumanSay("@DapperPanda_developer_agent check the lock order")
	got := waitSubmitted(t, runners["init-4"], 1)
	if !strings.HasPrefix(got[0], "[Room] DapperPanda_developer_agent was woken") {
		t.Fatalf("the digest must name the seat by its id, got %q", got[0])
	}
	if !strings.Contains(got[0], "> human: @DapperPanda_developer_agent check the lock order") {
		t.Fatalf("the digest must carry the post, got %q", got[0])
	}
	if n := len(runners[NameRoom].texts()); n != 0 {
		t.Fatalf("a post with a mention must not wake the Room host, got %d", n)
	}
	// The composite and the roster name address it too; a stale mention of
	// another seat's id wakes nobody.
	f.room.SetSubscription("init-4", SubAll)
	f.HumanSay("@dapperpanda_developer by composite")
	got = waitSubmitted(t, runners["init-4"], 2)
	if !strings.Contains(got[1], "by composite") {
		t.Fatalf("the composite must address the seat, got %q", got[1])
	}
	f.HumanSay("@init-4 by roster name")
	got = waitSubmitted(t, runners["init-4"], 3)
	if !strings.Contains(got[2], "by roster name") {
		t.Fatalf("the roster name must still address the seat, got %q", got[2])
	}
	// A seat's post under its id: the speaker label in the digest is the id.
	f.Say("init-4", "@home the lock order is fine")
	dev := waitSubmitted(t, runners["home"], 1)
	if !strings.Contains(dev[0], "> DapperPanda_developer_agent: @home the lock order is fine") {
		t.Fatalf("the speaker must show as its seat id, got %q", dev[0])
	}
	// FormatDigest with the fleet's ids renders the same labels; the plain
	// form (a Room without seat ids) keeps the names.
	msgs := []Message{{From: "init-4", Text: "hello", Kind: KindPost}}
	if d := FormatDigestIDs("init-4", msgs, f.ResolveSeat, f.SeatID); d != "> DapperPanda_developer_agent: hello" {
		t.Errorf("FormatDigestIDs = %q", d)
	}
	if d := FormatDigest("init-4", msgs); d != "> init-4: hello" {
		t.Errorf("FormatDigest = %q", d)
	}
}

// TestAskBySeatIDMentionsTheSeatID: peer_ask names the peer by its id and the
// question's mention is the id; the reply routes back to the asker.
func TestAskBySeatIDMentionsTheSeatID(t *testing.T) {
	f, runners, _ := idFleet(t)
	f.room.SetSubscription("init-4", SubAll)
	done := make(chan AskOutcome, 1)
	go func() {
		out, err := f.Ask(t.Context(), "home", "DapperPanda_developer_agent", "does the build pass?", time.Second)
		if err != nil {
			t.Errorf("Ask by seat id: %v", err)
		}
		done <- out
	}()
	got := waitSubmitted(t, runners["init-4"], 1)
	if !strings.Contains(got[0], "@DapperPanda_developer_agent does the build pass?") {
		t.Fatalf("the question must mention the peer by its seat id, got %q", got[0])
	}
	if !strings.Contains(got[0], "> asc_dev_agent: @DapperPanda_developer_agent does the build pass?") {
		t.Fatalf("the asker's speaker label must be its id (home = the process agent nick), got %q", got[0])
	}
	// The answer carries the token; the waiting Ask receives it.
	for _, m := range f.Room().Messages() {
		if strings.Contains(m.Text, "[reply_to=") {
			f.Reply("init-4", "yes, green", m.ID)
			break
		}
	}
	out := <-done
	if out.Reply == nil || out.Reply.Text != "yes, green" {
		t.Fatalf("the ask must receive the seat's reply, got %+v", out)
	}
}

// TestSetIdentityChangesEverySurfaceAtOnce: after the identity changes the
// summary and the Room row labels show the new id, a mention of the NEW id
// wakes the seat and the OLD id no longer does (the resolver reads the
// current identity).
func TestSetIdentityChangesEverySurfaceAtOnce(t *testing.T) {
	f, runners, ids := idFleet(t)
	if got := f.SeatID("init-4"); got != "DapperPanda_developer_agent" {
		t.Fatalf("before: %q", got)
	}
	// set_identity: the hook answers with the new identity and the host
	// rebuilds the index (RefreshSeatIDs, wired to the hub's hook).
	ids.set("init-4", "CleverOtter", "reviewer")
	f.RefreshSeatIDs()
	if got := f.SeatID("init-4"); got != "CleverOtter_reviewer_agent" {
		t.Fatalf("after set_identity: %q", got)
	}
	if sum := f.Summary("room"); !strings.Contains(sum, "- CleverOtter_reviewer_agent · main ·") || strings.Contains(sum, "- DapperPanda_developer_agent") || strings.Contains(sum, "- init-4 ") {
		t.Errorf("fleet_summary must show the new id only:\n%s", sum)
	}
	f.room.SetSubscription("init-4", SubAll)
	f.HumanSay("@CleverOtter_reviewer_agent the new id")
	got := waitSubmitted(t, runners["init-4"], 1)
	if !strings.HasPrefix(got[0], "[Room] CleverOtter_reviewer_agent was woken") || !strings.Contains(got[0], "the new id") {
		t.Fatalf("the NEW id must wake the seat, got %q", got[0])
	}
	// The old id is nobody's now: the post addresses no seat.
	f.room.SetSubscription("init-4", SubNone)
	row, err := f.HumanSay("@DapperPanda_developer_agent anyone?")
	if err != nil {
		t.Fatal(err)
	}
	if f.Addressed(row, "init-4") {
		t.Fatalf("the old id must no longer address the seat: %+v / %+v", row.Mentions, f.seatIdx.Load())
	}
	// The roster name and the new id still do.
	if !f.Addressed(Message{Text: "@init-4 hi"}, "init-4") || !f.Addressed(Message{Text: "@cleverotter_reviewer hi"}, "init-4") {
		t.Fatal("the roster name and the new composite must address the seat")
	}
}

// TestNoticesNameSeatsByTheirID: the rows the human reads - joined, left,
// failed, finished its turn - name a seat by its id.
func TestNoticesNameSeatsByTheirID(t *testing.T) {
	f, runners, _ := idFleet(t)
	timers := useFinishedTimers(f)
	joined := f.Room().Messages()
	if len(joined) == 0 || !strings.Contains(joined[0].Text, "DapperPanda_developer_agent joined:") || strings.Contains(joined[0].Text, "init-4") {
		t.Fatalf("the joined row must name the seat by its id, got %+v", joined)
	}
	f.HumanSay("@DapperPanda_developer_agent are you there?")
	waitSubmitted(t, runners["init-4"], 1)
	f.SetStatus("init-4", true)
	f.SetStatus("init-4", false)
	timers.settle()
	msgs := f.Room().Messages()
	last := msgs[len(msgs)-1].Text
	if !strings.HasPrefix(last, "DapperPanda_developer_agent finished its turn") || strings.Contains(last, "init-4") {
		t.Fatalf("the finished row must name the seat by its id, got %q", last)
	}
	f.Fail("init-4", "boom")
	msgs = f.Room().Messages()
	if last = msgs[len(msgs)-1].Text; !strings.HasPrefix(last, "DapperPanda_developer_agent failed: boom") {
		t.Fatalf("the failed row must name the seat by its id, got %q", last)
	}
	if _, err := f.Close("DapperPanda_developer_agent", "home", false); err != nil {
		t.Fatalf("Close by seat id: %v", err)
	}
	msgs = f.Room().Messages()
	if last = msgs[len(msgs)-1].Text; last != "DapperPanda_developer_agent left (by asc_dev_agent)" {
		t.Fatalf("the left row must name both seats by their ids, got %q", last)
	}
	if _, ok := f.Agent("init-4"); ok {
		t.Fatal("the seat must be gone")
	}
	_ = runners
}
