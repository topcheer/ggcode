package main

// Tests of the desktop fleet bridge (peer-agents tasks.md #18): the agents
// list for two workspaces (room · host first), panel open / back (the focus
// calls), spawn with a searched session, catch-up, notification routing (a
// mention for agent X names X, approvals too), the frame forwarding and the
// Board actions. The fleets are real peers.Fleets on a temp Room dir with a
// recording runner, so the contract the bridge codes against is exercised.

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
)

// fakeRunner records what the fleet submits to an agent.
type fakeRunner struct {
	mu        sync.Mutex
	submitted []string
	session   string
	busy      bool
}

func (r *fakeRunner) Submit(text string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.submitted = append(r.submitted, text)
	return nil
}

func (r *fakeRunner) Busy() bool { return r.busy }
func (r *fakeRunner) Cancel() error {
	return nil
}
func (r *fakeRunner) Close() error { return nil }
func (r *fakeRunner) SessionID() string {
	return r.session
}

func (r *fakeRunner) got() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.submitted...)
}

// recordingBuilder is a peers.Builder that records every spec it was asked
// to build and hands out fake runners by agent name.
type recordingBuilder struct {
	mu      sync.Mutex
	specs   []peers.AgentSpec
	runners map[string]*fakeRunner
}

func (b *recordingBuilder) build(spec peers.AgentSpec) (peers.Runner, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.specs = append(b.specs, spec)
	if b.runners == nil {
		b.runners = map[string]*fakeRunner{}
	}
	if r, ok := b.runners[spec.Name]; ok {
		return r, nil
	}
	r := &fakeRunner{session: "ses-" + spec.Name}
	b.runners[spec.Name] = r
	return r, nil
}

func (b *recordingBuilder) last() (peers.AgentSpec, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.specs) == 0 {
		return peers.AgentSpec{}, false
	}
	return b.specs[len(b.specs)-1], true
}

func (b *recordingBuilder) runner(name string) *fakeRunner {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.runners[name]
}

// specFor returns the last spec built for name.
func (b *recordingBuilder) specFor(name string) (peers.AgentSpec, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := len(b.specs) - 1; i >= 0; i-- {
		if b.specs[i].Name == name {
			return b.specs[i], true
		}
	}
	return peers.AgentSpec{}, false
}

// frameSink captures the Wails events the bridge emits.
type frameSink struct {
	mu     sync.Mutex
	frames []map[string]interface{}
	names  []string
}

func (s *frameSink) emit(name string, payload interface{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.names = append(s.names, name)
	if m, ok := payload.(map[string]interface{}); ok {
		s.frames = append(s.frames, m)
	}
}

func (s *frameSink) of(kind string) []map[string]interface{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []map[string]interface{}
	for _, f := range s.frames {
		if f["type"] == kind {
			out = append(out, f)
		}
	}
	return out
}

func (s *frameSink) types() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.frames))
	for _, f := range s.frames {
		if t, ok := f["type"].(string); ok {
			out = append(out, t)
		}
	}
	return out
}

// clear forgets the frames recorded so far (the next replay is read alone).
func (s *frameSink) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.frames, s.names = nil, nil
}

// note is one native notification the bridge asked for.
type note struct{ title, body string }

// recordingNotifier stands in for NotificationManager.
type recordingNotifier struct {
	mu        sync.Mutex
	notes     []note
	approvals []note
}

func (n *recordingNotifier) Notify(title, body string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.notes = append(n.notes, note{title, body})
}

func (n *recordingNotifier) NotifyApprovalNeeded(title, body string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.approvals = append(n.approvals, note{title, body})
}

func (n *recordingNotifier) snapshot() ([]note, []note) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]note(nil), n.notes...), append([]note(nil), n.approvals...)
}

// testRig is a bridge over a real fleet on a temp Room dir.
type testRig struct {
	t      *testing.T
	fleet  *peers.Fleet
	build  *recordingBuilder
	home   *fakeRunner
	sink   *frameSink
	notify *recordingNotifier
	app    *App
}

func newRig(t *testing.T, hostWs string) *testRig {
	t.Helper()
	fleet, err := peers.NewFleet(peers.FleetConfig{HostWorkspace: hostWs, RoomDir: filepath.Join(t.TempDir(), "room")})
	if err != nil {
		t.Fatalf("new fleet: %v", err)
	}
	rig := &testRig{t: t, fleet: fleet, build: &recordingBuilder{}, sink: &frameSink{}, notify: &recordingNotifier{}}
	fleet.Build = rig.build.build
	bridge := NewAgentBridge(rig.sink.emit, func() fleetNotifier { return rig.notify })
	rig.app = &App{fleet: bridge}
	return rig
}

// addHome registers the home agent on hostWs with its own runner.
func (r *testRig) addHome(hostWs string) {
	r.t.Helper()
	r.home = &fakeRunner{session: "ses-home"}
	if err := r.fleet.Add(&peers.Agent{Name: homeAgentName, Role: "main", Workspace: hostWs, Model: "glm-5", Home: true}, r.home); err != nil {
		r.t.Fatalf("add home: %v", err)
	}
}

// spawn adds a worker through the fleet (built by the recording builder).
func (r *testRig) spawn(name, role, ws string) *fakeRunner {
	r.t.Helper()
	a, err := r.fleet.SpawnBuilt(peers.AgentSpec{Name: name, Role: role, Workspace: ws, SpawnedBy: peers.Human}, "")
	if err != nil {
		r.t.Fatalf("spawn %s: %v", name, err)
	}
	r.fleet.SetStatus(a.Name, false)
	return r.build.runner(name)
}

func (r *testRig) attach() {
	r.app.fleet.Attach(r.fleet)
}

func agentNames(rows []FleetAgentInfo) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Name)
	}
	return out
}

func frameStr(f map[string]interface{}, key string) string {
	s, _ := f[key].(string)
	return s
}

func frameNum(f map[string]interface{}, key string) int {
	switch n := f[key].(type) {
	case float64:
		return int(n)
	case int:
		return n
	}
	return -1
}

// tasks.md #18: "desktop tests cover the agents list for two workspaces".
func TestFleetAgentsListRoomHostFirstWithTwoWorkspaces(t *testing.T) {
	hostWs := t.TempDir()
	otherWs := t.TempDir()
	rig := newRig(t, hostWs)
	rig.addHome(hostWs)
	rig.spawn("alice", "dev", otherWs)
	if _, err := rig.fleet.EnsureHost(); err != nil {
		t.Fatalf("ensure host: %v", err)
	}
	rig.attach()

	rows := rig.app.FleetAgents()
	want := []string{peers.NameRoom, homeAgentName, "alice"}
	if got := agentNames(rows); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("roster order = %v, want %v (room · host first)", got, want)
	}
	byName := map[string]FleetAgentInfo{}
	for _, row := range rows {
		byName[row.Name] = row
	}
	if !byName[peers.NameRoom].IsRoom || byName[peers.NameRoom].Role != peers.RoleRoom {
		t.Errorf("room row = %+v, want the Room agent", byName[peers.NameRoom])
	}
	if byName[peers.NameRoom].Workspace != hostWs {
		t.Errorf("room workspace = %q, want the host workspace", byName[peers.NameRoom].Workspace)
	}
	if !byName[homeAgentName].Home || byName[homeAgentName].CanClose {
		t.Errorf("home row = %+v, want Home and not closable", byName[homeAgentName])
	}
	alice := byName["alice"]
	if alice.Workspace != otherWs || alice.Role != "dev" || !alice.CanClose {
		t.Errorf("alice row = %+v, want workspace %s, role dev, closable", alice, otherWs)
	}
	if alice.Status != peers.StatusIdle {
		t.Errorf("alice status = %q, want idle (a built runner)", alice.Status)
	}
	if byName[homeAgentName].Model != "glm-5" {
		t.Errorf("home model = %q, want glm-5", byName[homeAgentName].Model)
	}
}

// tasks.md #18: "panel open / back" - the focus calls and their frames.
func TestFleetOpenAgentAndBackFocusCalls(t *testing.T) {
	hostWs := t.TempDir()
	rig := newRig(t, hostWs)
	rig.addHome(hostWs)
	rig.spawn("alice", "dev", t.TempDir())
	rig.attach()

	info, err := rig.app.FleetOpenAgent("alice")
	if err != nil {
		t.Fatalf("open alice: %v", err)
	}
	if info.Name != "alice" || info.Workspace == "" {
		t.Fatalf("open returned %+v, want alice with her workspace", info)
	}
	if rig.fleet.Focus() != "alice" {
		t.Fatalf("focus after open = %q, want alice", rig.fleet.Focus())
	}
	focus := rig.sink.of(peers.EventFleetFocus)
	if len(focus) != 1 || focus[0]["agent"] != "alice" {
		t.Fatalf("fleet_focus frames = %v, want one for alice", focus)
	}

	if err := rig.app.FleetBack(); err != nil {
		t.Fatalf("back: %v", err)
	}
	if rig.fleet.Focus() != "" {
		t.Fatalf("focus after back = %q, want the Room", rig.fleet.Focus())
	}
	focus = rig.sink.of(peers.EventFleetFocus)
	if len(focus) != 2 || focus[1]["agent"] != "" {
		t.Fatalf("fleet_focus frames after back = %v, want the second one for the Room", focus)
	}

	if _, err := rig.app.FleetOpenAgent("nobody"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("open unknown agent: err = %v, want not found", err)
	}
	if rig.fleet.Focus() != "" {
		t.Fatalf("focus must not move on an unknown agent, got %q", rig.fleet.Focus())
	}
}

// Attach replays the roster, the Room, the rings and the Board as frames and
// closes with fleet_replay_done; live events follow as frames of the same shape.
func TestFleetAttachReplaysAndForwardsLiveFrames(t *testing.T) {
	hostWs := t.TempDir()
	rig := newRig(t, hostWs)
	rig.addHome(hostWs)
	rig.spawn("alice", "dev", t.TempDir())
	if _, err := rig.fleet.Say("alice", "hello from alice"); err != nil {
		t.Fatalf("say: %v", err)
	}
	rig.attach()

	// The replay opens with fleet_reset (the frontend drops a previous Room:
	// cursors restart at 1) flagged as followed by a replay, and ends with
	// fleet_replay_done.
	types := rig.sink.types()
	if len(types) < 2 || types[0] != fleetReset || types[len(types)-1] != fleetReplayDone {
		t.Fatalf("replay must open with %s and end with %s, got %v", fleetReset, fleetReplayDone, types)
	}
	if first := rig.sink.of(fleetReset)[0]; first["replay"] != true {
		t.Fatalf("the reset that opens a replay must say so: %v", first)
	}
	var spawns, statuses, posts, boards int
	for _, ty := range types {
		switch ty {
		case peers.EventAgentSpawn:
			spawns++
		case peers.EventAgentStatus:
			statuses++
		case peers.EventRoomPost:
			posts++
		case peers.EventBoardUpdate:
			boards++
		}
	}
	if spawns != 2 || statuses != 2 {
		t.Errorf("replay announced %d spawns / %d statuses, want 2 / 2", spawns, statuses)
	}
	// alice's join notice + her post.
	if posts < 2 {
		t.Errorf("replay carried %d room posts, want at least the join notice and the post", posts)
	}
	if boards != 1 {
		t.Errorf("replay carried %d board frames, want 1", boards)
	}
	for _, name := range rig.sink.names {
		if name != fleetFrameEvent {
			t.Fatalf("every frame must ride %s, got event %q", fleetFrameEvent, name)
		}
	}

	// A live Room post arrives flattened: type, agent, cursor, at, kind, text.
	if _, err := rig.fleet.HumanSay("@alice please review"); err != nil {
		t.Fatalf("human say: %v", err)
	}
	postsFrames := rig.sink.of(peers.EventRoomPost)
	last := postsFrames[len(postsFrames)-1]
	if last["agent"] != peers.Human || last["kind"] != string(peers.KindPost) || last["text"] != "@alice please review" {
		t.Fatalf("live room_post frame = %v", last)
	}
	if last["cursor"] == nil || last["at"] == nil {
		t.Fatalf("room_post frame carries no cursor / at: %v", last)
	}

	// The home agent's desktop stream events become agent_text frames.
	rig.app.fleet.RecordStream("text", json.RawMessage(`{"content":"home is on it"}`))
	rig.app.fleet.RecordStream("tool_call_done", json.RawMessage(`{"id":"c1","name":"read_file","arguments":"{\"path\":\"a.go\"}"}`))
	rig.app.fleet.RecordStream("done", json.RawMessage(`{"turn_id":"t1"}`))
	texts := rig.sink.of(peers.EventAgentText)
	if len(texts) != 2 {
		t.Fatalf("agent_text frames = %d, want 2 (text + tool call; done is not a transcript item)", len(texts))
	}
	if texts[0]["agent"] != homeAgentName || texts[0]["kind"] != peers.TextKindText || texts[0]["text"] != "home is on it" {
		t.Errorf("first agent_text = %v", texts[0])
	}
	if texts[1]["kind"] != peers.TextKindToolCall || texts[1]["tool"] != "read_file" {
		t.Errorf("tool call agent_text = %v", texts[1])
	}

	// Status / approvals of the home agent ride the desktop events too.
	rig.app.fleet.SetHomeWorking(true)
	rig.app.fleet.SetHomeApprovals(1)
	home := map[string]map[string]interface{}{}
	for _, f := range rig.sink.of(peers.EventAgentStatus) {
		home[frameStr(f, "agent")] = f
	}
	hf := home[homeAgentName]
	if hf == nil || frameStr(hf, "status") != peers.StatusWorking || frameNum(hf, "approvals") != 1 {
		t.Fatalf("home status frame = %v, want working with 1 approval", hf)
	}
	if frameStr(hf, "inflight") != "read_file" {
		t.Errorf("home inflight = %q, want read_file (the open tool call)", frameStr(hf, "inflight"))
	}
	rows := map[string]FleetAgentInfo{}
	for _, row := range rig.app.FleetAgents() {
		rows[row.Name] = row
	}
	if rows[homeAgentName].Inflight != "read_file" || rows[homeAgentName].Approvals != 1 || rows[homeAgentName].Status != peers.StatusWorking {
		t.Errorf("home row = %+v, want working on read_file with 1 approval", rows[homeAgentName])
	}
	if got := rig.app.notifyTitle(); got != "GGCode · home" {
		t.Errorf("notify title = %q, want the agent named once the fleet has members", got)
	}
	// The page the agent panel opens with is the same ring.
	items, err := rig.app.FleetAgentTranscript(homeAgentName, 10)
	if err != nil || len(items) != 2 || items[0].Kind != peers.TextKindText {
		t.Fatalf("transcript = %+v (%v), want the two ring items", items, err)
	}
}

// tasks.md #18: "spawn with a searched session" - the picker's keyword search
// finds a session, the spawn carries its id and resolves the workspace from it.
func TestSessionSearchThenSpawnWithSearchedSession(t *testing.T) {
	hostWs := t.TempDir()
	otherWs := t.TempDir()
	store, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	prev := openSessionStore
	openSessionStore = func() (*session.JSONLStore, error) { return store, nil }
	t.Cleanup(func() { openSessionStore = prev })

	ses := &session.Session{ID: "ses-login-fix", Title: "Fix login redirect loop", Workspace: otherWs, UpdatedAt: time.Now()}
	if err := store.Save(ses); err != nil {
		t.Fatalf("save session: %v", err)
	}
	if err := store.AppendMessage(ses, provider.Message{Role: "user", Origin: "human", Content: []provider.ContentBlock{{Type: "text", Text: "the login redirect loop reproduces on refresh"}}}); err != nil {
		t.Fatalf("append message: %v", err)
	}
	// The meta record (title, workspace) is only persisted once the session
	// has a user interaction - the desktop's own flow does the same.
	if err := store.AppendMetaToDisk(ses); err != nil {
		t.Fatalf("persist session meta: %v", err)
	}
	other := &session.Session{ID: "ses-other", Title: "Unrelated renaming", Workspace: hostWs, UpdatedAt: time.Now()}
	if err := store.Save(other); err != nil {
		t.Fatalf("save other: %v", err)
	}
	if err := store.AppendMessage(other, provider.Message{Role: "user", Origin: "human", Content: []provider.ContentBlock{{Type: "text", Text: "rename the helper"}}}); err != nil {
		t.Fatalf("append other message: %v", err)
	}
	if err := store.AppendMetaToDisk(other); err != nil {
		t.Fatalf("persist other meta: %v", err)
	}

	rig := newRig(t, hostWs)
	rig.addHome(hostWs)
	rig.attach()
	rig.fleet.ResolveSpec = func(spec peers.AgentSpec) (peers.AgentSpec, error) {
		return resolveSpawnSpec(store, spec, hostWs)
	}

	hits := rig.app.SessionSearch("login", "", 10)
	if len(hits) != 1 || hits[0].ID != "ses-login-fix" {
		t.Fatalf("session search = %+v, want the login session", hits)
	}
	if hits[0].Workspace != otherWs {
		t.Errorf("hit workspace = %q, want %s", hits[0].Workspace, otherWs)
	}
	// Narrowed to the host workspace the other-workspace session is not offered.
	if ws := rig.app.SessionSearch("login", hostWs, 10); len(ws) != 0 {
		t.Errorf("search narrowed to %s = %+v, want none", hostWs, ws)
	}
	if empty := rig.app.SessionSearch("   ", "", 10); len(empty) != 0 {
		t.Errorf("a blank query lists nothing, got %+v", empty)
	}

	info, err := rig.app.FleetSpawn(FleetSpawnRequest{Name: "carol", Role: "dev", Charter: "fix the login flow", SessionID: hits[0].ID})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	spec, ok := rig.build.specFor("carol")
	if !ok {
		t.Fatalf("carol was never built")
	}
	if spec.SessionID != "ses-login-fix" {
		t.Errorf("builder saw session %q, want the searched session", spec.SessionID)
	}
	if spec.Workspace != otherWs {
		t.Errorf("builder saw workspace %q, want the session's %s", spec.Workspace, otherWs)
	}
	if info.Name != "carol" || info.SessionID == "" {
		t.Errorf("spawn returned %+v, want carol with her session", info)
	}
	if rig.fleet.Focus() != "" {
		t.Fatalf("spawn must not move the focus, got %q", rig.fleet.Focus())
	}
	// Two agents: the Room agent is ensured (US2b).
	if _, ok := rig.fleet.Agent(peers.NameRoom); !ok {
		t.Fatalf("room agent not ensured after the second agent")
	}

	// A session that does not exist is refused before anything is built.
	before := len(rig.build.specs)
	if _, err := rig.app.FleetSpawn(FleetSpawnRequest{Name: "dave", SessionID: "ses-missing"}); err == nil {
		t.Fatalf("spawn with a missing session must fail")
	}
	if len(rig.build.specs) != before {
		t.Errorf("a failing spawn must not build anything")
	}
	// Close from the UI: the panel-less agent leaves and the roster shrinks.
	if err := rig.app.FleetClose("carol", true); err != nil {
		t.Fatalf("close carol: %v", err)
	}
	if _, ok := rig.fleet.Agent("carol"); ok {
		t.Fatalf("carol still in the roster after close")
	}
	if rig.sink.of(peers.EventAgentStatus) == nil {
		t.Fatalf("close must announce the agent_status (closed) frame")
	}
}

// tasks.md #18: "catch-up" - the Room agent when it exists, one agent when
// named, every agent when there is no Room agent. The prompts are English
// (the frontend passes its translations; blank keeps the default).
func TestFleetCatchUpRoutes(t *testing.T) {
	hostWs := t.TempDir()
	rig := newRig(t, hostWs)
	rig.addHome(hostWs)
	alice := rig.spawn("alice", "dev", t.TempDir())
	rig.attach()

	// One worker: no Room agent yet - every agent is asked for its progress.
	if err := rig.app.FleetCatchUp("", "", ""); err != nil {
		t.Fatalf("catch up: %v", err)
	}
	if got := alice.got(); len(got) != 1 || !strings.Contains(got[0], "progress") || strings.Contains(got[0], "进展") {
		t.Errorf("alice got %v, want the English progress prompt", got)
	}
	if got := rig.home.got(); len(got) != 1 {
		t.Errorf("home got %v, want the progress prompt too", got)
	}

	// With the Room agent: the digest request goes to it alone.
	if _, err := rig.fleet.EnsureHost(); err != nil {
		t.Fatalf("ensure host: %v", err)
	}
	roomRunner := rig.build.runner(peers.NameRoom)
	if err := rig.app.FleetCatchUp("", "", "请根据 Room 最近的内容给出进展摘要。"); err != nil {
		t.Fatalf("catch up: %v", err)
	}
	if got := roomRunner.got(); len(got) != 1 || !strings.Contains(got[0], "进展摘要") || strings.Contains(got[0], "Summarize") {
		t.Errorf("room got %v, want the translated Room digest prompt", got)
	}
	if got := alice.got(); len(got) != 1 {
		t.Errorf("alice got %v, want nothing more", got)
	}

	// Named: that agent only, with the frontend's translation of the copy.
	if err := rig.app.FleetCatchUp("alice", "请用 3 行以内汇报进展。", ""); err != nil {
		t.Fatalf("catch up alice: %v", err)
	}
	if got := alice.got(); len(got) != 2 || !strings.Contains(got[1], "汇报进展") {
		t.Errorf("alice got %v, want the translated prompt as a second one", got)
	}
	if got := roomRunner.got(); len(got) != 1 {
		t.Errorf("room got %v, want nothing for a named catch-up", got)
	}
	if err := rig.app.FleetCatchUp("nobody", "", ""); err == nil {
		t.Fatalf("catch up an unknown agent must fail")
	}
}

// tasks.md #18: "notification routing" - a mention for agent X produces a
// notification naming X; approvals too; the human's own words do not.
func TestFleetNotificationsNameTheAgent(t *testing.T) {
	hostWs := t.TempDir()
	rig := newRig(t, hostWs)
	rig.addHome(hostWs)
	rig.spawn("alice", "dev", t.TempDir())
	rig.spawn("bob", "reviewer", t.TempDir())
	rig.attach()

	if _, err := rig.fleet.Say("alice", "@human the login fix is ready for review"); err != nil {
		t.Fatalf("alice say: %v", err)
	}
	notes, _ := rig.notify.snapshot()
	if len(notes) != 1 || notes[0].title != "alice" || !strings.Contains(notes[0].body, "login fix") {
		t.Fatalf("notes = %+v, want one from alice", notes)
	}

	// Not for the human: an agent-to-agent post and the human's own post.
	if _, err := rig.fleet.Say("bob", "@alice can you look at the tests?"); err != nil {
		t.Fatalf("bob say: %v", err)
	}
	if _, err := rig.fleet.HumanSay("@alice thanks"); err != nil {
		t.Fatalf("human say: %v", err)
	}
	if notes, _ = rig.notify.snapshot(); len(notes) != 1 {
		t.Fatalf("notes = %+v, want still one", notes)
	}

	// An urgent post notifies even without a mention.
	if _, err := rig.fleet.Room().Append(peers.Message{From: "bob", Kind: peers.KindPost, Text: "CI is red", Urgent: true}); err != nil {
		t.Fatalf("append urgent: %v", err)
	}
	if notes, _ = rig.notify.snapshot(); len(notes) != 2 || notes[1].title != "bob" {
		t.Fatalf("notes = %+v, want bob's urgent post", notes)
	}

	// An approval waiting on bob names bob, once per rising edge.
	rig.fleet.SetApprovals("bob", 1)
	rig.fleet.SetUnread("bob", 3) // another status change: no second banner
	rig.fleet.SetApprovals("bob", 2)
	_, approvals := rig.notify.snapshot()
	if len(approvals) != 2 || approvals[0].title != "bob" || approvals[1].title != "bob" {
		t.Fatalf("approvals = %+v, want two for bob (1 waiting, then 2)", approvals)
	}
	if !strings.Contains(approvals[0].body, "Approval needed") {
		t.Errorf("approval body = %q", approvals[0].body)
	}
	// The home agent's approval banner is raised by its own approval:request
	// stream event (with the tool and request id); the roster frame must not
	// repeat it.
	rig.fleet.SetApprovals(homeAgentName, 1)
	if _, ap := rig.notify.snapshot(); len(ap) != 2 {
		t.Fatalf("approvals = %+v, want no roster banner for the home agent", ap)
	}
	// A multiline mention reaches the banner on one line.
	if _, err := rig.fleet.Say("alice", "@human here is the summary:\n- login fixed\n- tests green"); err != nil {
		t.Fatalf("alice multiline: %v", err)
	}
	if notes, _ = rig.notify.snapshot(); strings.Contains(notes[len(notes)-1].body, "\n") {
		t.Errorf("notification body must be one line: %q", notes[len(notes)-1].body)
	}
}

// The home agent's own approval / question (desktop stream events) names the
// agent in the banner once the fleet has members, and stays "GGCode" alone.
func TestHomeNotificationsTitleFollowsTheFleet(t *testing.T) {
	rig := newRig(t, t.TempDir())
	rig.addHome(t.TempDir())
	rig.attach()
	if got := rig.app.notifyTitle(); got != "GGCode" {
		t.Fatalf("title with one agent = %q, want GGCode", got)
	}
	rig.spawn("alice", "dev", t.TempDir())
	if got := rig.app.notifyTitle(); got != "GGCode · home" {
		t.Fatalf("title with two agents = %q, want GGCode · home", got)
	}
	if (&App{}).notifyTitle() != "GGCode" {
		t.Fatalf("an App without a bridge must still title GGCode")
	}
}

// The desktop stream events drive the home agent's roster state through
// emitStreamEvent (working / idle, approvals) and its notifications name it.
func TestEmitStreamEventFeedsTheFleet(t *testing.T) {
	hostWs := t.TempDir()
	rig := newRig(t, hostWs)
	rig.addHome(hostWs)
	rig.spawn("alice", "dev", t.TempDir())
	rig.attach()
	app := rig.app
	app.ctx = context.Background()
	app.streamEvents = make(chan uiEvent, 64)
	app.notifications = NewNotificationManager()
	app.notifications.SetEnabled(false) // no OS banner in tests; the lanes still count nothing

	app.emitStreamEvent("user_message", json.RawMessage(`{"text":"hi"}`))
	if home := rig.homeRow(); home.Status != peers.StatusWorking {
		t.Fatalf("home status after a turn starts = %q, want working", home.Status)
	}
	app.emitStreamEvent("text", json.RawMessage(`{"content":"working on it"}`))
	if texts := rig.sink.of(peers.EventAgentText); len(texts) != 1 || texts[0]["text"] != "working on it" {
		t.Fatalf("agent_text frames = %v", texts)
	}
	app.emitStreamEvent("run_done", json.RawMessage(`{"turn_id":"t1","error":""}`))
	if home := rig.homeRow(); home.Status != peers.StatusIdle {
		t.Fatalf("home status after run_done = %q, want idle", home.Status)
	}
	// The chat:stream envelope still reaches the frontend untouched.
	select {
	case ev := <-app.streamEvents:
		if ev.name != "chat:stream" {
			t.Fatalf("first UI event = %q, want chat:stream", ev.name)
		}
	default:
		t.Fatalf("emitStreamEvent must queue chat:stream")
	}
	// An App without a fleet (and without a chat) is unaffected.
	bare := &App{ctx: context.Background(), streamEvents: make(chan uiEvent, 4)}
	bare.emitStreamEvent("approval:request", json.RawMessage(`{"requestID":"r1","toolName":"bash"}`))
	select {
	case ev := <-bare.streamEvents:
		if ev.name != "chat:stream" {
			t.Fatalf("bare app event = %q", ev.name)
		}
	default:
		t.Fatalf("bare app must still queue chat:stream")
	}
}

func (r *testRig) homeRow() FleetAgentInfo {
	for _, row := range r.app.FleetAgents() {
		if row.Name == homeAgentName {
			return row
		}
	}
	r.t.Fatalf("home missing from the roster")
	return FleetAgentInfo{}
}

// Every action is reachable by its wire name; an unknown one is an error the
// UI shows.
func TestFleetActionByNameAndUnknownAction(t *testing.T) {
	hostWs := t.TempDir()
	rig := newRig(t, hostWs)
	rig.addHome(hostWs)
	rig.spawn("alice", "dev", t.TempDir())
	rig.attach()

	ack, err := rig.app.FleetAction("fleet_focus", `{"agent":"alice"}`)
	if err != nil {
		t.Fatalf("fleet_focus: %v", err)
	}
	var reply struct {
		Type   string `json:"type"`
		Action string `json:"action"`
		Result struct {
			Name string `json:"name"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(ack), &reply); err != nil {
		t.Fatalf("ack %q: %v", ack, err)
	}
	if reply.Type != fleetAck || reply.Action != "fleet_focus" || reply.Result.Name != "alice" {
		t.Fatalf("ack = %+v", reply)
	}
	if _, err := rig.app.FleetAction("catch_up", `{"agent":"alice","prompt":"请汇报进展"}`); err != nil {
		t.Fatalf("catch_up: %v", err)
	}
	if got := rig.build.runner("alice").got(); len(got) != 1 || got[0] != "请汇报进展" {
		t.Fatalf("the catch_up action must pass the translated prompt, got %v", got)
	}
	if _, err := rig.app.FleetAction("session_search", `{"query":"x"}`); err != nil {
		t.Fatalf("session_search: %v", err)
	}
	if _, err := rig.app.FleetAction("room_post", `{"text":"hello everyone"}`); err != nil {
		t.Fatalf("room_post: %v", err)
	}
	if msgs := rig.fleet.Room().Messages(); msgs[len(msgs)-1].Text != "hello everyone" {
		t.Fatalf("room_post did not reach the Room: %+v", msgs[len(msgs)-1])
	}
	if _, err := rig.app.FleetAction("teleport", `{}`); err == nil || !strings.Contains(err.Error(), `unknown action "teleport"`) {
		t.Fatalf("unknown action err = %v, want the unknown-action text", err)
	}
	if _, err := rig.app.FleetAction("room_post", `not json`); err == nil {
		t.Fatalf("a malformed payload must fail")
	}

	// Without a fleet every action answers errNoFleet instead of panicking.
	bare := &App{fleet: NewAgentBridge(nil, nil)}
	if _, err := bare.FleetAction("catch_up", `{}`); err != errNoFleet {
		t.Fatalf("catch_up without a fleet = %v, want errNoFleet", err)
	}
	if rows := bare.FleetAgents(); len(rows) != 0 {
		t.Fatalf("agents without a fleet = %+v, want none", rows)
	}
	if plans := bare.FleetBoard(); len(plans) != 0 {
		t.Fatalf("board without a fleet = %+v, want none", plans)
	}
	// A bare App (no bridge at all) answers the replay and the capabilities.
	(&App{}).FleetReplay()
	if (&App{}).FleetCapabilities().CanSpawn {
		t.Fatalf("an App without a host must not claim it can spawn")
	}
}

// FleetPost addresses the text to an agent (a leading @name unless the text
// mentions it already) and refuses an empty post.
func TestFleetPostAddressesTheAgent(t *testing.T) {
	rig := newRig(t, t.TempDir())
	rig.addHome(t.TempDir())
	rig.attach()
	if err := rig.app.FleetPost("please review", "alice"); err != nil {
		t.Fatalf("post: %v", err)
	}
	if err := rig.app.FleetPost("@alice already mentioned", "alice"); err != nil {
		t.Fatalf("post 2: %v", err)
	}
	if err := rig.app.FleetPost("bare message to the Room", ""); err != nil {
		t.Fatalf("post 3: %v", err)
	}
	msgs := rig.fleet.Room().Messages()
	if len(msgs) != 3 {
		t.Fatalf("room has %d messages, want 3", len(msgs))
	}
	if msgs[0].Text != "@alice please review" {
		t.Errorf("addressed post = %q", msgs[0].Text)
	}
	if msgs[1].Text != "@alice already mentioned" {
		t.Errorf("post with its own mention = %q", msgs[1].Text)
	}
	if msgs[2].Text != "bare message to the Room" || msgs[2].From != peers.Human {
		t.Errorf("bare post = %+v", msgs[2])
	}
	if err := rig.app.FleetPost("   ", ""); err == nil {
		t.Fatalf("an empty post must fail")
	}
}

// The Board tab: plans grouped by task with blocked-by, evidence on
// delivered rows, and the human actions.
func TestFleetBoardSnapshotAndHumanActions(t *testing.T) {
	hostWs := t.TempDir()
	rig := newRig(t, hostWs)
	rig.addHome(hostWs)
	rig.spawn("alice", "dev", t.TempDir())
	rig.spawn("bob", "reviewer", t.TempDir())
	rig.attach()
	board := rig.fleet.Board()
	plan, err := board.CreatePlan("Add login", "users can log in", "alice", []peers.TaskSpec{{Title: "Write the form"}, {Title: "Review the form", DependsOn: []string{"t-1"}}})
	if err != nil {
		t.Fatalf("create plan: %v", err)
	}
	if _, _, err := board.AssignTask(plan.ID, plan.Rev, "t-1", "", "alice", nil); err != nil {
		t.Fatalf("assign: %v", err)
	}
	if _, err := board.StartTask(plan.ID, plan.Rev+1, "t-1", "alice"); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := board.DoneTask(plan.ID, plan.Rev+2, "t-1", "alice", "form + tests", "go test ./... green; PR #12"); err != nil {
		t.Fatalf("done: %v", err)
	}

	plans := rig.app.FleetBoard()
	if len(plans) != 1 || plans[0].Subject != "Add login" || plans[0].Coordinator != "alice" || plans[0].Acceptance != peers.AcceptByHuman {
		t.Fatalf("plans = %+v", plans)
	}
	tasks := plans[0].Tasks
	if len(tasks) != 2 {
		t.Fatalf("tasks = %+v", tasks)
	}
	if tasks[0].State != peers.TaskDelivered || tasks[0].Evidence != "go test ./... green; PR #12" || tasks[0].Summary != "form + tests" {
		t.Errorf("delivered task = %+v, want its summary and evidence", tasks[0])
	}
	if tasks[1].State != peers.TaskUnassigned || len(tasks[1].BlockedBy) != 1 || tasks[1].BlockedBy[0] != "t-1" {
		t.Errorf("dependent task = %+v, want blocked by t-1", tasks[1])
	}

	// Reopen with a note, accept, reassign the dependent task to bob (waking
	// it in the Room), delegate acceptance, drop the plan.
	plans, err = rig.app.FleetBoardAction(FleetBoardAction{Action: boardReopen, Plan: plan.ID, Task: "t-1", Note: "the e2e test is missing"})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if plans[0].Tasks[0].State != peers.TaskActive || plans[0].Tasks[0].Note != "the e2e test is missing" {
		t.Errorf("reopened task = %+v", plans[0].Tasks[0])
	}
	if _, err := board.DoneTask(plan.ID, plans[0].Rev, "t-1", "alice", "form + tests + e2e", "all green"); err != nil {
		t.Fatalf("done again: %v", err)
	}
	plans, err = rig.app.FleetBoardAction(FleetBoardAction{Action: boardAccept, Plan: plan.ID, Task: "t-1"})
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	if plans[0].Tasks[0].State != peers.TaskAccepted || len(plans[0].Tasks[1].BlockedBy) != 0 {
		t.Errorf("after accept: %+v, want t-1 accepted and t-2 unblocked", plans[0].Tasks)
	}
	plans, err = rig.app.FleetBoardAction(FleetBoardAction{Action: boardReassign, Plan: plan.ID, Task: "t-2", Owner: "bob"})
	if err != nil {
		t.Fatalf("reassign: %v", err)
	}
	if plans[0].Tasks[1].Owner != "bob" || plans[0].Tasks[1].State != peers.TaskAssigned {
		t.Errorf("reassigned task = %+v, want bob / assigned", plans[0].Tasks[1])
	}
	msgs := rig.fleet.Room().Messages()
	if last := msgs[len(msgs)-1]; last.From != peers.Human || !strings.Contains(last.Text, "@bob") {
		t.Errorf("reassign must wake bob in the Room, last message = %+v", last)
	}
	if _, err := rig.app.FleetBoardAction(FleetBoardAction{Action: boardReassign, Plan: plan.ID, Task: "t-2", Owner: "nobody"}); err == nil {
		t.Fatalf("reassign to an unknown agent must fail")
	}
	plans, err = rig.app.FleetBoardAction(FleetBoardAction{Action: boardDelegate, Plan: plan.ID})
	if err != nil {
		t.Fatalf("delegate: %v", err)
	}
	if plans[0].Acceptance != peers.AcceptByCoordinator {
		t.Errorf("acceptance = %q, want coordinator", plans[0].Acceptance)
	}
	if _, err := rig.app.FleetBoardAction(FleetBoardAction{Action: boardDropPlan, Plan: plan.ID}); err != nil {
		t.Fatalf("drop: %v", err)
	}
	if got := rig.sink.of(peers.EventBoardUpdate); len(got) < 4 {
		t.Fatalf("board actions must announce board_update frames, got %d", len(got))
	}
	if _, err := rig.app.FleetBoardAction(FleetBoardAction{Action: "explode", Plan: plan.ID}); err == nil {
		t.Fatalf("an unknown board action must fail")
	}
	if _, err := rig.app.FleetBoardAction(FleetBoardAction{Action: boardAccept, Plan: "plan-nope"}); err == nil {
		t.Fatalf("an unknown plan must fail")
	}
}

// The desktop stream events map to the ring events the transcripts show.
func TestDesktopStreamToProviderMapping(t *testing.T) {
	ev, ok := desktopStreamToProvider("tool_result", json.RawMessage(`{"tool_id":"c1","name":"read_file","result":"package main","isError":true}`))
	if !ok || ev.Type != provider.StreamEventToolResult || ev.Tool.ID != "c1" || ev.Tool.Name != "read_file" || !ev.IsError || ev.Result != "package main" {
		t.Fatalf("tool_result mapping = %+v (%v)", ev, ok)
	}
	if _, ok := desktopStreamToProvider("run_done", json.RawMessage(`{}`)); ok {
		t.Fatalf("run_done is not a transcript item")
	}
	if ev, ok := desktopStreamToProvider("tool_call_done", json.RawMessage(`{bad`)); !ok || ev.Type != provider.StreamEventToolCallDone {
		t.Fatalf("a tool call without a parsable body still maps (empty fields): %+v %v", ev, ok)
	}
	// A streamed chunk is kept (the agents list names the tool while it runs)
	// but is not a transcript item.
	chunk, chunkOK := desktopStreamToProvider("tool_call_chunk", json.RawMessage(`{"id":"c9","name":"bash"}`))
	if !chunkOK || chunk.Type != provider.StreamEventToolCallChunk || chunk.Tool.Name != "bash" {
		t.Fatalf("tool_call_chunk mapping = %+v (%v)", chunk, chunkOK)
	}
	a := &peers.Agent{Ring: peers.NewRing(10)}
	a.Ring.Add(chunk)
	if got := inflightTool(a); got != "bash" {
		t.Errorf("inflight after a chunk = %q, want bash", got)
	}
	a.Ring.Add(provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "c9", Name: "bash"}})
	a.Ring.Add(provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{ID: "c9", Name: "bash"}, Result: "ok"})
	if got := inflightTool(a); got != "" {
		t.Errorf("inflight after the result = %q, want idle", got)
	}
}

// The desktop host registers the running runtime as home and brings the
// roster a TUI session persisted back as unavailable (nothing is lost).
func TestStartFleetRegistersHomeAndRestoresRoster(t *testing.T) {
	hostWs := t.TempDir()
	roomDir, err := peers.RoomDir(hostWs)
	if err != nil {
		t.Fatalf("room dir: %v", err)
	}
	if err := peers.PersistRoster(filepath.Join(roomDir, "agents.json"), []*peers.Agent{
		{Name: homeAgentName, Role: "main", Workspace: hostWs, Home: true},
		{Name: "alice", Role: "dev", Workspace: filepath.Join(hostWs, ".ggcode", "worktrees", "alice"), SessionID: "ses-alice"},
	}); err != nil {
		t.Fatalf("persist roster: %v", err)
	}
	prevStore := openSessionStore
	openSessionStore = func() (*session.JSONLStore, error) { return session.NewJSONLStore(t.TempDir()) }
	t.Cleanup(func() { openSessionStore = prevStore })

	app := NewApp()
	app.startFleet(hostWs, nil)
	if !app.fleet.Attached() {
		t.Fatalf("fleet not attached")
	}
	rows := app.FleetAgents()
	names := agentNames(rows)
	if strings.Join(names, ",") != homeAgentName+",alice" {
		t.Fatalf("roster = %v, want home then the restored alice", names)
	}
	alice := rows[1]
	if alice.Status != peers.StatusUnavailable || !strings.Contains(alice.Reason, "cannot build") {
		t.Errorf("restored alice = %+v, want unavailable with the builder's reason", alice)
	}
	if !rows[0].Home || rows[0].Status != peers.StatusIdle {
		t.Errorf("home = %+v, want the live runtime (idle)", rows[0])
	}
	// A spawn from the dialog returns the builder's text as the error.
	if _, err := app.FleetSpawn(FleetSpawnRequest{Name: "carol", Role: "dev", Workspace: hostWs}); err == nil || !strings.Contains(err.Error(), "cannot build") {
		t.Fatalf("spawn err = %v, want the builder's reason", err)
	}
	if err := app.FleetClose(homeAgentName, true); err == nil {
		t.Fatalf("the home agent cannot be closed")
	}
	app.fleet.Detach()
	if app.fleet.Attached() {
		t.Fatalf("detach left the fleet attached")
	}
	// The persisted roster still holds both agents (Restore + Add persisted it).
	agents, err := peers.LoadRoster(filepath.Join(roomDir, "agents.json"))
	if err != nil || len(agents) != 2 {
		t.Fatalf("roster after start = %v (%v), want both agents kept", agents, err)
	}
}
