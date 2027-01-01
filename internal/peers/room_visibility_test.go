package peers

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

// TestFleetUnreadBadgesAndTurnEndNotice pins the Room's visibility rules:
// output the human does not see counts as unread, focus clears it, a Room
// post clears it, and a turn the Room started that ends without a post is
// announced while a failed or canceled one is not.
func TestFleetUnreadBadgesAndTurnEndNotice(t *testing.T) {
	f, _, _ := newTestFleet(t, 6)
	f.SetEventSink(func(FleetEvent) {})
	if _, err := f.Spawn(AgentSpec{Name: "home", Role: "main", Workspace: "/host/ws", Home: true}, &fakeRunner{}, ""); err != nil {
		t.Fatal(err)
	}
	rv, err := f.Spawn(AgentSpec{Name: "reviewer", Role: "main", Workspace: "/host/ws"}, &fakeRunner{}, "")
	if err != nil {
		t.Fatal(err)
	}
	// The human looks at the Room (focus ""): the agent's stream is unread.
	f.RecordStream("reviewer", provider.StreamEvent{Type: provider.StreamEventText, Text: "partial"})
	f.RecordStream("reviewer", provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "c1", Name: "read_file"}})
	f.RecordStream("reviewer", provider.StreamEvent{Type: provider.StreamEventReasoning, Text: ""}) // empty: not shown, not counted
	if rv.Unread != 2 {
		t.Fatalf("unread = %d, want 2", rv.Unread)
	}
	// Looking at the agent reads it, and nothing counts while it is focused.
	if err := f.SetFocus("reviewer"); err != nil {
		t.Fatal(err)
	}
	if rv.Unread != 0 {
		t.Fatalf("focus must clear the badge, got %d", rv.Unread)
	}
	f.RecordStream("reviewer", provider.StreamEvent{Type: provider.StreamEventText, Text: "seen"})
	if rv.Unread != 0 {
		t.Fatalf("a focused agent must not accrue unread, got %d", rv.Unread)
	}
	_ = f.SetFocus("")
	f.RecordStream("reviewer", provider.StreamEvent{Type: provider.StreamEventText, Text: "unseen"})
	if rv.Unread != 1 {
		t.Fatalf("unread = %d, want 1", rv.Unread)
	}
	// The Room host's words are the Room: never a badge on it.
	if _, err := f.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	host, _ := f.Agent(NameRoom)
	f.RecordStream(NameRoom, provider.StreamEvent{Type: provider.StreamEventText, Text: "routing"})
	if host.Unread != 0 {
		t.Fatalf("the Room host must not accrue unread, got %d", host.Unread)
	}

	// A turn the Room started (a wake) that ends without a Room post is
	// announced once; with a post, not.
	if _, err := f.HumanSay("@reviewer please review the diff"); err != nil {
		t.Fatal(err)
	}
	f.SetStatus("reviewer", true)
	if rv.WorkingSince.IsZero() {
		t.Fatal("a working agent carries a start time")
	}
	f.SetStatus("reviewer", false)
	if n := countNotices(f, "reviewer finished its turn"); n != 1 {
		t.Fatalf("said-nothing notice = %d, want 1", n)
	}
	f.SetStatus("reviewer", true)
	if _, err := f.Say("reviewer", "here is the review"); err != nil {
		t.Fatal(err)
	}
	if rv.Unread != 0 {
		t.Fatalf("a Room post clears the badge, got %d", rv.Unread)
	}
	f.SetStatus("reviewer", false)
	if n := countNotices(f, "reviewer finished its turn"); n != 1 {
		t.Fatalf("a turn that posted must not be announced, notices = %d", n)
	}
	// A failed turn marks the agent failed without the notice, and the next
	// turn un-fails it; a canceled turn is silent.
	f.SetStatus("reviewer", true)
	f.TurnDone("reviewer", true, false)
	if rv.Status != StatusFailed {
		t.Fatalf("a failed turn must mark the agent failed, got %q", rv.Status)
	}
	f.SetStatus("reviewer", false) // sticky until the next turn
	if rv.Status != StatusFailed {
		t.Fatalf("failed must stay until the next turn, got %q", rv.Status)
	}
	f.SetStatus("reviewer", true)
	if rv.Status != StatusWorking {
		t.Fatalf("a new turn clears failed, got %q", rv.Status)
	}
	f.TurnDone("reviewer", false, true)
	if rv.Status != StatusIdle || !rv.WorkingSince.IsZero() {
		t.Fatalf("a canceled turn goes idle silently, got %q since %v", rv.Status, rv.WorkingSince)
	}
	if n := countNotices(f, "reviewer finished its turn"); n != 1 {
		t.Fatalf("failed/canceled turns must not be announced, notices = %d", n)
	}
}

func countNotices(f *Fleet, needle string) int {
	n := 0
	for _, m := range f.Room().Messages() {
		if m.Kind == KindNotice && strings.Contains(m.Text, needle) {
			n++
		}
	}
	return n
}

// TestFleetSubscriptionNoneAndCaseInsensitiveMentions pins the wake rules:
// "none" is never woken, @Dev wakes dev.
func TestFleetSubscriptionNoneAndCaseInsensitiveMentions(t *testing.T) {
	f, runners, _ := newTestFleet(t, 6)
	home := &Agent{Name: "home", Role: "main", Workspace: "/host/ws", Home: true, Status: StatusIdle}
	runners["home"] = &fakeRunner{}
	if err := f.Add(home, runners["home"]); err != nil {
		t.Fatal(err)
	}
	runners["Dev"] = &fakeRunner{}
	if _, err := f.Spawn(AgentSpec{Name: "Dev", Role: "main", Workspace: "/host/ws"}, runners["Dev"], ""); err != nil {
		t.Fatal(err)
	}
	runners["quiet"] = &fakeRunner{}
	if _, err := f.Spawn(AgentSpec{Name: "quiet", Role: "main", Workspace: "/host/ws"}, runners["quiet"], ""); err != nil {
		t.Fatal(err)
	}
	if err := f.Subscribe("quiet", SubNone); err != nil {
		t.Fatal(err)
	}
	if _, err := f.HumanSay("@DEV look at this @quiet"); err != nil {
		t.Fatal(err)
	}
	if got := runners["Dev"].texts(); len(got) != 1 || !strings.Contains(got[0], "@DEV") {
		t.Fatalf("@DEV must wake Dev case-insensitively, got %v", got)
	}
	if got := runners["quiet"].texts(); len(got) != 0 {
		t.Fatalf("subscribe none must never wake, got %v", got)
	}
	// @all wakes everyone except a "none" subscriber.
	if _, err := f.HumanSay("@ALL standup"); err != nil {
		t.Fatal(err)
	}
	if got := runners["home"].texts(); len(got) == 0 {
		t.Fatal("@ALL must wake home")
	}
	if got := runners["quiet"].texts(); len(got) != 0 {
		t.Fatalf("@ALL must skip a none subscriber, got %v", got)
	}
}

// TestRoomPostMentioningANoneSubscriberLeavesOneSystemRow (owner ruling
// 2027-01-01, Room closure): "none" keeps its meaning - never woken, even
// when mentioned - but the sender is told: a post that directly mentions a
// none subscriber adds ONE system row in the host's language naming the
// sender and the member. @all is not a direct mention; a post that does not
// mention the member adds no row; the member is never woken.
func TestRoomPostMentioningANoneSubscriberLeavesOneSystemRow(t *testing.T) {
	f, runners, _ := newTestFleet(t, 6)
	f.Translate = func(text string) string { return "«zh» " + text }
	home := &Agent{Name: "home", Role: "main", Workspace: "/host/ws", Home: true, Status: StatusIdle}
	runners["home"] = &fakeRunner{}
	if err := f.Add(home, runners["home"]); err != nil {
		t.Fatal(err)
	}
	runners["dev"] = &fakeRunner{}
	if _, err := f.Spawn(AgentSpec{Name: "dev", Role: "main", Workspace: "/host/ws"}, runners["dev"], ""); err != nil {
		t.Fatal(err)
	}
	runners["quiet"] = &fakeRunner{}
	if _, err := f.Spawn(AgentSpec{Name: "quiet", Role: "main", Workspace: "/host/ws"}, runners["quiet"], ""); err != nil {
		t.Fatal(err)
	}
	if err := f.Subscribe("quiet", SubNone); err != nil {
		t.Fatal(err)
	}
	if _, err := f.HumanSay("@dev look at this @quiet"); err != nil {
		t.Fatal(err)
	}
	if got := runners["dev"].texts(); len(got) != 1 {
		t.Fatalf("dev must be woken once, got %v", got)
	}
	if n := countNotices(f, "«zh» @human: @quiet subscribes none - it is not woken; it will see this when it reads the Room"); n != 1 {
		t.Fatalf("a direct mention of a none subscriber must leave one system row in the host's language, got %d (notices: %+v)", n, f.Room().Messages())
	}
	// No mention of the member: no row.
	if _, err := f.HumanSay("@dev and now without the quiet one"); err != nil {
		t.Fatal(err)
	}
	if n := countNotices(f, "subscribes none"); n != 1 {
		t.Fatalf("a post that does not mention the none subscriber adds no row, got %d", n)
	}
	// @all is not a direct mention.
	if _, err := f.HumanSay("@ALL standup"); err != nil {
		t.Fatal(err)
	}
	if n := countNotices(f, "subscribes none"); n != 1 {
		t.Fatalf("@all must not earn the row, got %d", n)
	}
	// An agent's post that mentions the member earns it too, naming the agent.
	if _, err := f.Say("dev", "@quiet fyi, the build is green"); err != nil {
		t.Fatal(err)
	}
	if n := countNotices(f, "«zh» @dev: @quiet subscribes none"); n != 1 {
		t.Fatalf("an agent's mention must leave the row naming the agent, got %d", n)
	}
	// Case-insensitive like the routing.
	if _, err := f.HumanSay("@Quiet one more"); err != nil {
		t.Fatal(err)
	}
	if n := countNotices(f, "subscribes none"); n != 3 {
		t.Fatalf("@Quiet is a mention of quiet, got %d rows", n)
	}
	// The member itself is never woken, and the rows are system rows.
	if got := runners["quiet"].texts(); len(got) != 0 {
		t.Fatalf("subscribe none must never wake, got %v", got)
	}
	for _, m := range f.Room().Messages() {
		if strings.Contains(m.Text, "subscribes none") && (m.Kind != KindNotice || m.From != SystemFrom) {
			t.Fatalf("the row must be a system notice: %+v", m)
		}
	}
}

// TestFleetBareMessageSkipsUnavailableHost pins the fallback: a bare human
// message reaches the home agent when the Room host cannot run.
func TestFleetBareMessageSkipsUnavailableHost(t *testing.T) {
	f, _, _ := newTestFleet(t, 6)
	home := &Agent{Name: "home", Role: "main", Workspace: "/host/ws", Home: true, Status: StatusIdle}
	homeRunner := &fakeRunner{}
	if err := f.Add(home, homeRunner); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Spawn(AgentSpec{Name: "reviewer", Role: "main", Workspace: "/host/ws"}, &fakeRunner{}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	// The host loses its runner (a failed restore on a restart).
	host, _ := f.Agent(NameRoom)
	f.mu.Lock()
	host.runner = nil
	host.Status, host.Reason = StatusUnavailable, "builder refused"
	f.mu.Unlock()
	if _, err := f.HumanSay("hello?"); err != nil {
		t.Fatal(err)
	}
	if got := homeRunner.texts(); len(got) != 1 || !strings.Contains(got[0], "hello?") {
		t.Fatalf("the home agent must be woken with the bare message, got %v", got)
	}
	// A mention of the dead host is announced, not swallowed.
	if _, err := f.HumanSay("@room status"); err != nil {
		t.Fatal(err)
	}
	if n := countNotices(f, "room could not be woken"); n != 1 {
		t.Fatalf("waking an unavailable agent must be announced, notices = %d", n)
	}
}

// TestFleetRestoreDropsFailedRoomHost pins that a Room host whose build
// fails on restart is not added as unavailable (EnsureHost brings a new one).
func TestFleetRestoreDropsFailedRoomHost(t *testing.T) {
	dir := t.TempDir()
	if err := PersistRoster(filepath.Join(dir, "agents.json"), []*Agent{
		{Name: "dev", Role: "main", Workspace: "/host/ws", Home: true},
		{Name: NameRoom, Role: RoleRoom, Workspace: "/host/ws"},
		{Name: "reviewer", Role: "main", Workspace: "/host/ws"},
	}); err != nil {
		t.Fatal(err)
	}
	runners := map[string]*fakeRunner{}
	build := fakeBuild(runners, nil)
	refuseRoom := true
	f, err := NewFleet(FleetConfig{HostWorkspace: "/host/ws", RoomDir: dir, Build: func(spec AgentSpec) (Runner, error) {
		if spec.Role == RoleRoom && refuseRoom {
			return nil, errors.New("no room runtime")
		}
		return build(spec)
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Add(&Agent{Name: "dev", Role: "main", Workspace: "/host/ws", Home: true, Status: StatusIdle}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	if err := f.Restore(); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.Agent(NameRoom); ok {
		t.Fatal("a Room host that failed to build must not be restored as unavailable")
	}
	if f.Count() != 2 {
		t.Fatalf("Count = %d, want 2 (home + reviewer)", f.Count())
	}
	if n := countNotices(f, "1 agents restored"); n != 1 {
		t.Fatalf("the restore must be announced once, notices = %d", n)
	}
	// The next spawn brings a fresh host up (the builder works again).
	refuseRoom = false
	if _, err := f.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	if runners[NameRoom] == nil {
		t.Fatal("EnsureHost must build the dropped host")
	}
}

// TestFleetRosterSurvivesAddBeforeRestore pins the restart flow: the host
// registers its own agent before restoring, and that registration must not
// erase the persisted Room. After the restore the roster is managed live.
func TestFleetRosterSurvivesAddBeforeRestore(t *testing.T) {
	dir := t.TempDir()
	roster := filepath.Join(dir, "agents.json")
	if err := PersistRoster(roster, []*Agent{
		{Name: "dev", Role: "main", Workspace: "/host/ws", Home: true},
		{Name: "reviewer", Role: "main", Workspace: "/host/ws"},
	}); err != nil {
		t.Fatal(err)
	}
	runners := map[string]*fakeRunner{}
	f, err := NewFleet(FleetConfig{HostWorkspace: "/host/ws", RoomDir: dir, Build: fakeBuild(runners, nil)})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Add(&Agent{Name: "dev", Role: "main", Workspace: "/host/ws", Home: true, Status: StatusIdle}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadRoster(roster)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 2 {
		t.Fatalf("registering the home agent must not erase the persisted Room: %d records", len(loaded))
	}
	if err := f.Restore(); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.Agent("reviewer"); !ok {
		t.Fatal("reviewer must be restored")
	}
	if runners["dev"] != nil {
		t.Fatal("the live home agent must never be rebuilt")
	}
	// From here on the roster is live: a closed agent leaves the file.
	if pending, err := f.Close("reviewer", Human, true); err != nil || pending {
		t.Fatalf("Close = pending %v, %v; want closed", pending, err)
	}
	loaded, err = LoadRoster(roster)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 1 || loaded[0].Name != "dev" {
		t.Fatalf("after the restore a closed agent must leave agents.json, got %d records", len(loaded))
	}
}

// TestFleetRecordPromptAnnouncesPromptKind pins the wake items: the text a
// turn was started with is announced (and replayed) as kind "prompt" - the
// human's words, never a badge on the agent.
func TestFleetRecordPromptAnnouncesPromptKind(t *testing.T) {
	f, _, _ := newTestFleet(t, 6)
	sink := &recordingSink{}
	f.SetEventSink(sink.record)
	if _, err := f.Spawn(AgentSpec{Name: "reviewer", Role: "main", Workspace: "/host/ws"}, &fakeRunner{}, ""); err != nil {
		t.Fatal(err)
	}
	sink.take() // the spawn's own events
	f.RecordPrompt("reviewer", "@reviewer please review the diff")
	events := sink.take()
	if got := kinds(events); got != "agent_text:reviewer:0" {
		t.Fatalf("after RecordPrompt = %q", got)
	}
	if d := events[0].Data.(AgentTextData); d.Kind != TextKindPrompt || d.Text != "@reviewer please review the diff" {
		t.Fatalf("prompt item = %#v", d)
	}
	if a, _ := f.Agent("reviewer"); a.Unread != 0 {
		t.Fatalf("a prompt is the human's words, unread = %d", a.Unread)
	}
	// A replay (a panel page) sees the same kind.
	replayed := f.Replay(FleetCursor{}, 0, 10)
	var kindsSeen []string
	for _, ev := range replayed {
		if ev.Kind == EventAgentText {
			kindsSeen = append(kindsSeen, ev.Data.(AgentTextData).Kind)
		}
	}
	if len(kindsSeen) != 1 || kindsSeen[0] != TextKindPrompt {
		t.Fatalf("replay must carry the prompt kind, got %v", kindsSeen)
	}
}

// TestFleetCloseWorkingAgentNeedsForceEvenForTheHuman pins the close rule
// every surface relies on: a working agent is asked (or closed by its
// spawner / with force) whoever asks - the human included; the UIs turn
// that into their own confirmation step.
func TestFleetCloseWorkingAgentNeedsForceEvenForTheHuman(t *testing.T) {
	f, _, _ := newTestFleet(t, 6)
	if err := f.Add(&Agent{Name: "home", Role: "main", Workspace: "/host/ws", Home: true, Status: StatusIdle}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{}
	if _, err := f.Spawn(AgentSpec{Name: "reviewer", Role: "main", Workspace: "/host/ws"}, runner, ""); err != nil {
		t.Fatal(err)
	}
	runner.setBusy(true)
	f.SetStatus("reviewer", true)
	pending, err := f.Close("reviewer", Human, false)
	if err != nil || !pending {
		t.Fatalf("Close without force = pending %v, %v; want the Room asked", pending, err)
	}
	if _, ok := f.Agent("reviewer"); !ok {
		t.Fatal("a working agent must stay in the roster until it is forced")
	}
	if n := countNotices(f, "asks to close the working reviewer"); n != 1 {
		t.Fatalf("the Room must hear the request once, got %d", n)
	}
	pending, err = f.Close("reviewer", Human, true)
	if err != nil || pending {
		t.Fatalf("Close with force = pending %v, %v; want closed", pending, err)
	}
	if _, ok := f.Agent("reviewer"); ok {
		t.Fatal("force must close the working agent")
	}
}

// TestFleetUnreadCountsItemsNotChunks pins the badge: a streamed reply is
// one item, not one per delta; tool calls, results and reasoning are items.
func TestFleetUnreadCountsItemsNotChunks(t *testing.T) {
	f, _, _ := newTestFleet(t, 6)
	sink := &recordingSink{}
	f.SetEventSink(sink.record)
	if err := f.Add(&Agent{Name: "home", Role: "main", Workspace: "/host/ws", Home: true, Status: StatusIdle}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	a, err := f.Spawn(AgentSpec{Name: "reviewer", Role: "main", Workspace: "/host/ws"}, &fakeRunner{}, "")
	if err != nil {
		t.Fatal(err)
	}
	sink.take()
	chunk := provider.StreamEvent{Type: provider.StreamEventText, Text: "delta"}
	for i := 0; i < 50; i++ {
		f.RecordStream("reviewer", chunk)
	}
	if a.Unread != 1 {
		t.Fatalf("50 text chunks must be one item, unread = %d", a.Unread)
	}
	f.RecordStream("reviewer", provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "c1", Name: "read_file"}})
	for i := 0; i < 20; i++ {
		f.RecordStream("reviewer", chunk)
	}
	f.RecordStream("reviewer", provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{ID: "c1", Name: "read_file"}, Result: "ok"})
	f.RecordStream("reviewer", provider.StreamEvent{Type: provider.StreamEventReasoning, Text: "hmm"})
	if a.Unread != 5 {
		t.Fatalf("unread = %d, want 5 (reply, tool, reply, result, reasoning)", a.Unread)
	}
}

// TestFleetRestoreBuildsWithFromRestore pins that the rebuild is marked as a
// restore (the host may then start a fresh session when the recorded one
// never got a message).
func TestFleetRestoreBuildsWithFromRestore(t *testing.T) {
	dir := t.TempDir()
	if err := PersistRoster(filepath.Join(dir, "agents.json"), []*Agent{
		{Name: "dev", Role: "main", Workspace: "/host/ws", Home: true},
		{Name: "reviewer", Role: "main", Workspace: "/host/ws", SessionID: "gone"},
	}); err != nil {
		t.Fatal(err)
	}
	var seen []AgentSpec
	f, err := NewFleet(FleetConfig{HostWorkspace: "/host/ws", RoomDir: dir, Build: func(spec AgentSpec) (Runner, error) {
		seen = append(seen, spec)
		return &fakeRunner{}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Restore(); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || !seen[0].FromRestore || seen[0].SessionID != "gone" {
		t.Fatalf("restore builds = %+v, want one FromRestore build carrying the session id", seen)
	}
}
