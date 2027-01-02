package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
)

// fakeFleet records every FleetAPI call and replays canned answers.
type fakeFleet struct {
	mu sync.Mutex

	said        []sayCall
	histCalls   []historyCall
	subs        []peers.Subscription
	spawnSpecs  []peers.AgentSpec
	spawnModels []string
	closes      []closeCall
	sumFor      []string

	sayMsg       peers.Message
	sayErr       error
	histMsgs     []peers.Message
	histNext     int64
	histErr      error
	subErr       error
	agents       []*peers.Agent
	spawned      *peers.Agent
	spawnErr     error
	closePending bool
	closeErr     error
	summary      string
	// ids are the fake's seat ids (roster name -> the id every surface shows);
	// nil: names are their own ids (SeatID / ResolveSeat below).
	ids map[string]string

	board        *peers.Board
	boardChanged int
	askCalls     []askCall
	askOut       peers.AskOutcome
	askErr       error
	replies      []replyCall
	sayCards     []sayCardCall
	resolved     []resolveCall
	resolveErr   error
	transcript   map[string][]peers.TranscriptItem
	// translate, when set, stands in for the host's catalog: every key the
	// tools pass through Tr / Trf is recorded (trKeys), so a test can tell a
	// row that went through the translator from a hardcoded literal.
	translate func(string) string
	trKeys    []string
}

type sayCall struct{ agent, text string }

type historyCall struct {
	agent string
	since int64
	limit int
}

type closeCall struct {
	name, by string
	force    bool
}

// Tr is the identity, or the test's translator.
func (f *fakeFleet) Tr(text string) string {
	if f.translate == nil {
		return text
	}
	return f.translate(text)
}

func (f *fakeFleet) Trf(format string, args ...any) string {
	f.mu.Lock()
	f.trKeys = append(f.trKeys, format)
	f.mu.Unlock()
	return fmt.Sprintf(f.Tr(format), args...)
}

func (f *fakeFleet) Say(agent, text string) (peers.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.said = append(f.said, sayCall{agent, text})
	return f.sayMsg, f.sayErr
}

func (f *fakeFleet) History(agent string, since int64, limit int) ([]peers.Message, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.histCalls = append(f.histCalls, historyCall{agent, since, limit})
	return append([]peers.Message(nil), f.histMsgs...), f.histNext, f.histErr
}

func (f *fakeFleet) Subscribe(agent string, mode peers.Subscription) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subs = append(f.subs, mode)
	return f.subErr
}

func (f *fakeFleet) Agents() []*peers.Agent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*peers.Agent(nil), f.agents...)
}

func (f *fakeFleet) SpawnBuilt(spec peers.AgentSpec, model string) (*peers.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.spawnSpecs = append(f.spawnSpecs, spec)
	f.spawnModels = append(f.spawnModels, model)
	if f.spawnErr != nil {
		return nil, f.spawnErr
	}
	if f.spawned != nil {
		return f.spawned, nil
	}
	return &peers.Agent{Name: spec.Name, Role: spec.Role, Workspace: spec.Workspace}, nil
}

func (f *fakeFleet) Close(name, by string, force bool) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closes = append(f.closes, closeCall{name, by, force})
	return f.closePending, f.closeErr
}

func (f *fakeFleet) Summary(forAgent string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sumFor = append(f.sumFor, forAgent)
	return f.summary
}

// The fake has no seat ids of its own: a test that needs them sets ids (a
// roster name -> the id every surface shows, the seat's LAN agent nick) and
// the fake resolves the way the fleet does (seat_id.go): the roster name, the
// id, or the nick_role composite (the id without its _agent tail). Without
// ids a name is its own id and an unknown id resolves to nothing.
func (f *fakeFleet) SeatID(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id, ok := f.ids[name]; ok {
		return id
	}
	return name
}

func (f *fakeFleet) ResolveSeat(id string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for name, seat := range f.ids {
		if strings.EqualFold(name, id) || strings.EqualFold(seat, id) || strings.EqualFold(strings.TrimSuffix(seat, "_agent"), id) {
			return name, true
		}
	}
	return "", false
}

func (f *fakeFleet) Addressed(msg peers.Message, member string) bool {
	mentions := msg.Mentions
	if mentions == nil {
		mentions = peers.ParseMentions(msg.Text)
	}
	for _, n := range mentions {
		if strings.EqualFold(n, member) || strings.EqualFold(n, peers.AllMention) {
			return true
		}
		if name, ok := f.ResolveSeat(n); ok && name == member {
			return true
		}
	}
	return false
}

// fakeSessions is a SessionLister with canned answers; hitsByQuery, when set,
// answers a specific query (an unknown query has no transcript hit).
type fakeSessions struct {
	list        []*session.Session
	listErr     error
	hits        []session.SearchResult
	hitsByQuery map[string][]session.SearchResult
	searchErr   error
	recent      map[string][]session.RecentMessage
	queries     []string
}

func (s *fakeSessions) List() ([]*session.Session, error) { return s.list, s.listErr }

func (s *fakeSessions) SearchSessions(query string, maxResults int) ([]session.SearchResult, error) {
	s.queries = append(s.queries, query)
	if s.hitsByQuery != nil {
		return s.hitsByQuery[query], s.searchErr
	}
	return s.hits, s.searchErr
}

func (s *fakeSessions) RecentMessages(id string, n int) []session.RecentMessage {
	return s.recent[id]
}

// peersToolNames lists every Room / fleet / Board tool in the registry's
// (sorted) order; peersToolNamesNoSessions is the set without a session store.
var peersToolNames = []string{
	"agent_close", "agent_spawn", "fleet_summary", "peer_ask", "peer_context",
	"plan_create", "plan_list", "room_history", "room_say", "room_subscribe",
	"session_search", "task_accept", "task_assign", "task_decline", "task_done",
	"task_progress", "task_start", "task_take",
}

var peersToolNamesNoSessions = withoutToolName(peersToolNames, "session_search")

func withoutToolName(names []string, drop string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		if n != drop {
			out = append(out, n)
		}
	}
	return out
}

func newPeersRegistry(t *testing.T, fleet peers.FleetAPI, agent string, sessions SessionLister) *Registry {
	t.Helper()
	reg := NewRegistry()
	if err := RegisterPeersTools(reg, fleet, agent, sessions); err != nil {
		t.Fatalf("RegisterPeersTools: %v", err)
	}
	return reg
}

func mustPeersTool(t *testing.T, reg *Registry, name string) Tool {
	t.Helper()
	tl, ok := reg.Get(name)
	if !ok {
		t.Fatalf("tool %q not registered", name)
	}
	return tl
}

func runPeersTool(t *testing.T, reg *Registry, name, input string) Result {
	t.Helper()
	res, err := mustPeersTool(t, reg, name).Execute(context.Background(), json.RawMessage(input))
	if err != nil {
		t.Fatalf("%s.Execute returned a Go error: %v", name, err)
	}
	return res
}

func decodePeersOK[T any](t *testing.T, res Result, v *T) {
	t.Helper()
	if res.IsError {
		t.Fatalf("unexpected error result: %s", res.Content)
	}
	if err := json.Unmarshal([]byte(res.Content), v); err != nil {
		t.Fatalf("result is not JSON (%s): %v", res.Content, err)
	}
}

func wantErrResult(t *testing.T, res Result, contains string) {
	t.Helper()
	if !res.IsError {
		t.Fatalf("expected an error result, got %q", res.Content)
	}
	if !strings.Contains(res.Content, contains) {
		t.Fatalf("error result %q does not contain %q", res.Content, contains)
	}
}

func schemaMap(t *testing.T, reg *Registry, name string) map[string]any {
	t.Helper()
	var schema map[string]any
	if err := json.Unmarshal(mustPeersTool(t, reg, name).Parameters(), &schema); err != nil {
		t.Fatalf("%s.Parameters is not JSON: %v", name, err)
	}
	if schema["type"] != "object" {
		t.Fatalf("%s schema type = %v, want object", name, schema["type"])
	}
	return schema
}

func rowIDs(rows []sessionRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.SessionID
	}
	return out
}

func toStrings(v []any) []string {
	out := make([]string, len(v))
	for i, s := range v {
		out[i], _ = s.(string)
	}
	return out
}

func TestPeersToolsRegisterAllOrNothing(t *testing.T) {
	fleet := &fakeFleet{}
	reg := newPeersRegistry(t, fleet, "alice", nil)
	want := peersToolNamesNoSessions
	if got := strings.Join(reg.ToolNames(), ","); got != strings.Join(want, ",") {
		t.Fatalf("tools without a session store = %v, want %v", got, want)
	}
	for _, name := range want {
		if b, ok := mustPeersTool(t, reg, name).(SubAgentBlockedTool); !ok || !b.SubAgentBlocked() {
			t.Errorf("%s does not carry the SubAgentBlocked marker", name)
		}
		schemaMap(t, reg, name)
	}
	// With a session store the seventh tool joins.
	if got := strings.Join(newPeersRegistry(t, fleet, "alice", &fakeSessions{}).ToolNames(), ","); got != strings.Join(peersToolNames, ",") {
		t.Fatalf("tools with a session store = %v, want %v", got, peersToolNames)
	}

	// Beside the builtins of a real session registry: no name collision.
	full := NewRegistry()
	if err := RegisterBuiltinTools(full, nil, t.TempDir(), nil, nil); err != nil {
		t.Fatalf("register builtins: %v", err)
	}
	if err := RegisterPeersTools(full, fleet, "alice", &fakeSessions{}); err != nil {
		t.Fatalf("RegisterPeersTools beside the builtins: %v", err)
	}
	for _, name := range peersToolNames {
		mustPeersTool(t, full, name)
	}

	// Registering twice fails and leaves the first set intact.
	if err := RegisterPeersTools(reg, fleet, "alice", nil); err == nil {
		t.Fatal("registering over existing names must fail")
	}
	if got := strings.Join(reg.ToolNames(), ","); got != strings.Join(want, ",") {
		t.Fatalf("registry changed after a failed registration: %v", got)
	}

	// A name taken before the call: nothing of this call stays behind.
	reg3 := NewRegistry()
	if err := reg3.Register(boundaryStubTool{name: "fleet_summary"}); err != nil {
		t.Fatal(err)
	}
	if err := RegisterPeersTools(reg3, fleet, "alice", nil); err == nil {
		t.Fatal("expected a name collision error")
	}
	if names := reg3.ToolNames(); len(names) != 1 || names[0] != "fleet_summary" {
		t.Fatalf("partial registration left behind: %v", names)
	}

	// A nil fleet / registry or an empty agent name is refused outright.
	if err := RegisterPeersTools(NewRegistry(), nil, "alice", nil); err == nil {
		t.Error("nil fleet must be refused")
	}
	if err := RegisterPeersTools(nil, fleet, "alice", nil); err == nil {
		t.Error("nil registry must be refused")
	}
	if err := RegisterPeersTools(NewRegistry(), fleet, "  ", nil); err == nil {
		t.Error("empty agent name must be refused")
	}
}

func TestPeersRoomSayRequiresText(t *testing.T) {
	fleet := &fakeFleet{}
	reg := newPeersRegistry(t, fleet, "alice", nil)
	// Nothing is required by the schema: text is required by the tool
	// unless close_card is given (closing a card posts nothing).
	schema := schemaMap(t, reg, "room_say")
	if req, _ := schema["required"].([]any); len(req) != 0 {
		t.Fatalf("room_say required = %v, want none", schema["required"])
	}
	for _, input := range []string{`{}`, `{"text":"   "}`, `{"mentions":["bob"]}`} {
		wantErrResult(t, runPeersTool(t, reg, "room_say", input), "missing required parameter: text")
	}
	if len(fleet.said) != 0 {
		t.Fatalf("nothing must be posted without text, got %v", fleet.said)
	}
	wantErrResult(t, runPeersTool(t, reg, "room_say", `{not json`), "invalid input")
}

func TestPeersRoomSayPassesTextAndMentions(t *testing.T) {
	at := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	fleet := &fakeFleet{
		sayMsg: peers.Message{ID: 7, At: at, From: "alice", Kind: peers.KindPost},
		agents: []*peers.Agent{{Name: "alice"}, {Name: "bob"}},
	}
	reg := newPeersRegistry(t, fleet, "alice", nil)

	res := runPeersTool(t, reg, "room_say", `{"text":"  please review  ","mentions":["bob","carol"]}`)
	var out roomSayResult
	decodePeersOK(t, res, &out)
	if !out.OK || out.ID != 7 || !out.At.Equal(at) {
		t.Fatalf("room_say result = %+v, want ok id 7 at %s", out, at)
	}
	if len(out.UnknownMentions) != 1 || out.UnknownMentions[0] != "carol" {
		t.Fatalf("unknown_mentions = %v, want [carol]", out.UnknownMentions)
	}
	want := []sayCall{{"alice", "please review @bob @carol"}}
	if len(fleet.said) != 1 || fleet.said[0] != want[0] {
		t.Fatalf("Say calls = %v, want %v", fleet.said, want)
	}

	// A mention the text already carries is not repeated; "@bob" is tolerated.
	out = roomSayResult{}
	decodePeersOK(t, runPeersTool(t, reg, "room_say", `{"text":"hi @bob, look","mentions":["@bob","carol"]}`), &out)
	if got := fleet.said[1].text; got != "hi @bob, look @carol" {
		t.Fatalf("text = %q, want %q", got, "hi @bob, look @carol")
	}
	// bob is known (tolerated "@bob" is not repeated, not warned); carol is not.
	if len(out.UnknownMentions) != 1 || out.UnknownMentions[0] != "carol" {
		t.Fatalf("unknown_mentions = %v, want [carol]", out.UnknownMentions)
	}
	// @all is a Room-wide token, not an unknown agent.
	out = roomSayResult{}
	decodePeersOK(t, runPeersTool(t, reg, "room_say", `{"text":"standup?","mentions":["all"]}`), &out)
	if got := fleet.said[2].text; got != "standup? @all" || len(out.UnknownMentions) != 0 {
		t.Fatalf("text = %q unknown = %v", got, out.UnknownMentions)
	}
}

func TestPeersRoomSayGuardRefusalIsVerbatim(t *testing.T) {
	refusal := "guard: human input needed - the agents have been talking without doing anything for 6 messages; post in the Room or /continue"
	fleet := &fakeFleet{sayErr: errors.New(refusal)}
	reg := newPeersRegistry(t, fleet, "alice", nil)
	res := runPeersTool(t, reg, "room_say", `{"text":"ping @bob"}`)
	if !res.IsError {
		t.Fatalf("guard refusal must be an error result, got %q", res.Content)
	}
	if res.Content != refusal {
		t.Fatalf("refusal = %q, want it verbatim %q", res.Content, refusal)
	}
}

func TestPeersRoomHistoryLinesAndCursor(t *testing.T) {
	msgs := []peers.Message{
		{ID: 1, From: peers.Human, Kind: peers.KindPost, Text: "hello"},
		{ID: 2, From: peers.SystemFrom, Kind: peers.KindNotice, Text: "bob 加入"},
		{ID: 3, From: "carol", Kind: peers.KindAssignment, Task: "t1", Text: "do it"},
		{ID: 4, From: "dan", Kind: peers.KindPost, Text: "fyi @alice"},
	}
	fleet := &fakeFleet{histMsgs: msgs, histNext: 4}
	reg := newPeersRegistry(t, fleet, "alice", nil)

	res := runPeersTool(t, reg, "room_history", `{}`)
	var out roomHistoryResult
	decodePeersOK(t, res, &out)
	if out.NextCursor != 4 || out.Count != 4 {
		t.Fatalf("room_history = %+v, want next_cursor 4 count 4", out)
	}
	wantText := roomDataNote + "\n" +
		"> dan: fyi @alice\n" + // addressed to alice first
		"> human: hello\n" +
		"[room] bob 加入\n" +
		"> carol -> alice (task t1): do it"
	if out.Text != wantText {
		t.Fatalf("text =\n%s\nwant\n%s", out.Text, wantText)
	}
	if len(fleet.histCalls) != 1 || fleet.histCalls[0] != (historyCall{"alice", 0, 40}) {
		t.Fatalf("History calls = %v, want [{alice 0 40}]", fleet.histCalls)
	}

	// since passes through; the limit is clamped to 200; a negative since is 0.
	runPeersTool(t, reg, "room_history", `{"since":7,"limit":500}`)
	runPeersTool(t, reg, "room_history", `{"since":-3,"limit":0}`)
	if fleet.histCalls[1] != (historyCall{"alice", 7, 200}) || fleet.histCalls[2] != (historyCall{"alice", 0, 40}) {
		t.Fatalf("History calls = %v", fleet.histCalls)
	}

	// Nothing new: an empty page with the cursor to continue from.
	fleet.histMsgs, fleet.histNext = nil, 9
	decodePeersOK(t, runPeersTool(t, reg, "room_history", `{"since":9}`), &out)
	if out.Count != 0 || out.NextCursor != 9 || !strings.Contains(out.Text, "(no new messages)") {
		t.Fatalf("empty page = %+v", out)
	}

	// Fleet errors are verbatim.
	fleet.histErr = errors.New(`peers: agent "alice" not found`)
	wantErrResult(t, runPeersTool(t, reg, "room_history", `{}`), `peers: agent "alice" not found`)
}

func TestPeersRoomSubscribeValidatesMode(t *testing.T) {
	fleet := &fakeFleet{}
	reg := newPeersRegistry(t, fleet, "alice", nil)
	wantErrResult(t, runPeersTool(t, reg, "room_subscribe", `{"mode":"sometimes"}`), `invalid mode "sometimes"`)
	wantErrResult(t, runPeersTool(t, reg, "room_subscribe", `{}`), "missing required parameter: mode")
	if len(fleet.subs) != 0 {
		t.Fatalf("an invalid mode must not reach the fleet: %v", fleet.subs)
	}

	var out roomSubscribeResult
	decodePeersOK(t, runPeersTool(t, reg, "room_subscribe", `{"mode":" all "}`), &out)
	if !out.OK || out.Mode != peers.SubAll || len(fleet.subs) != 1 || fleet.subs[0] != peers.SubAll {
		t.Fatalf("subscribe = %+v calls %v", out, fleet.subs)
	}
	decodePeersOK(t, runPeersTool(t, reg, "room_subscribe", `{"mode":"none"}`), &out)
	if out.Mode != peers.SubNone {
		t.Fatalf("mode = %q, want none", out.Mode)
	}

	fleet.subErr = errors.New(`peers: agent "alice" not found`)
	wantErrResult(t, runPeersTool(t, reg, "room_subscribe", `{"mode":"mentions"}`), "not found")
}

func TestPeersAgentSpawnBuildsSpecForCaller(t *testing.T) {
	fleet := &fakeFleet{spawned: &peers.Agent{Name: "reviewer", Workspace: "/abs/reviewer"}}
	reg := newPeersRegistry(t, fleet, "alice", nil)
	schema := schemaMap(t, reg, "agent_spawn")
	req, _ := schema["required"].([]any)
	if len(req) != 2 || strings.Join(toStrings(req), ",") != "role,charter" {
		t.Fatalf("agent_spawn required = %v, want [role charter]", schema["required"])
	}

	res := runPeersTool(t, reg, "agent_spawn",
		`{"role":"reviewer","charter":"  Review code  ","workspace":"../reviews","model":"glm-5","session_id":"s-1"}`)
	var out agentSpawnResult
	decodePeersOK(t, res, &out)
	if !out.OK || out.Name != "reviewer" || out.Workspace != "/abs/reviewer" {
		t.Fatalf("agent_spawn result = %+v", out)
	}
	wantSpec := peers.AgentSpec{Name: "reviewer", Role: "reviewer", Workspace: "../reviews", Model: "glm-5",
		SessionID: "s-1", Charter: "Review code", SpawnedBy: "alice"}
	if len(fleet.spawnSpecs) != 1 || fleet.spawnSpecs[0] != wantSpec || fleet.spawnModels[0] != "glm-5" {
		t.Fatalf("spec = %+v model %v, want %+v glm-5", fleet.spawnSpecs, fleet.spawnModels, wantSpec)
	}

	// An explicit name wins over the role default; omitted fields stay empty.
	decodePeersOK(t, runPeersTool(t, reg, "agent_spawn", `{"role":"dev","charter":"c","name":"bob_2"}`), &out)
	if got := fleet.spawnSpecs[1]; got.Name != "bob_2" || got.Role != "dev" || got.Workspace != "" || got.Model != "" ||
		got.SessionID != "" || got.SpawnedBy != "alice" || fleet.spawnModels[1] != "" {
		t.Fatalf("spec = %+v", got)
	}

	// Validation before the fleet is touched.
	wantErrResult(t, runPeersTool(t, reg, "agent_spawn", `{"role":"Reviewer!","charter":"c"}`), "invalid role")
	wantErrResult(t, runPeersTool(t, reg, "agent_spawn", `{"role":"dev"}`), "missing required parameter: charter")
	wantErrResult(t, runPeersTool(t, reg, "agent_spawn", `{"charter":"c"}`), "missing required parameter: role")
	if len(fleet.spawnSpecs) != 2 {
		t.Fatalf("invalid input must not spawn: %v", fleet.spawnSpecs)
	}

	// Fleet errors (invalid name, duplicate, build failure) are verbatim.
	fleet.spawnErr = errors.New(`peers: agent "dev" already exists`)
	res = runPeersTool(t, reg, "agent_spawn", `{"role":"dev","charter":"c"}`)
	if !res.IsError || res.Content != fleet.spawnErr.Error() {
		t.Fatalf("spawn error = %q, want verbatim %q", res.Content, fleet.spawnErr.Error())
	}
}

func TestPeersAgentCloseForceAndPending(t *testing.T) {
	fleet := &fakeFleet{}
	reg := newPeersRegistry(t, fleet, "alice", nil)
	wantErrResult(t, runPeersTool(t, reg, "agent_close", `{}`), "missing required parameter: agent")
	wantErrResult(t, runPeersTool(t, reg, "agent_close", `{"agent":" "}`), "missing required parameter: agent")
	if len(fleet.closes) != 0 {
		t.Fatalf("nothing closed without a target: %v", fleet.closes)
	}

	var out agentCloseResult
	decodePeersOK(t, runPeersTool(t, reg, "agent_close", `{"agent":"bob","force":true}`), &out)
	if !out.OK || out.Pending || out.Note != "" {
		t.Fatalf("close result = %+v, want ok", out)
	}
	decodePeersOK(t, runPeersTool(t, reg, "agent_close", `{"agent":"bob"}`), &out)
	want := []closeCall{{"bob", "alice", true}, {"bob", "alice", false}}
	if len(fleet.closes) != 2 || fleet.closes[0] != want[0] || fleet.closes[1] != want[1] {
		t.Fatalf("Close calls = %v, want %v", fleet.closes, want)
	}

	// A working agent the caller did not spawn: asked in the Room, pending
	// (a fresh struct: the pending body carries no "ok").
	fleet.closePending = true
	res := runPeersTool(t, reg, "agent_close", `{"agent":"carol"}`)
	out = agentCloseResult{}
	decodePeersOK(t, res, &out)
	if !out.Pending || out.Note != "asked in the Room" || out.OK {
		t.Fatalf("pending close = %+v", out)
	}
	if !strings.Contains(res.Content, `"pending":true`) || strings.Contains(res.Content, `"ok"`) {
		t.Fatalf("pending close content = %s", res.Content)
	}

	fleet.closePending, fleet.closeErr = false, errors.New(`peers: agent "bob" not found`)
	res = runPeersTool(t, reg, "agent_close", `{"agent":"bob"}`)
	if !res.IsError || res.Content != fleet.closeErr.Error() {
		t.Fatalf("close error = %q, want verbatim", res.Content)
	}
}

func TestPeersFleetSummaryReturnsTextForCaller(t *testing.T) {
	summary := "Fleet: 2 agent(s) · you are alice\n- alice · dev · idle · /host/ws\n  charter: build\n- bob · tester · idle · model glm-5\nGuard: streak 0 of 6\nBoard: 0 plan(s)\n"
	fleet := &fakeFleet{summary: summary}
	reg := newPeersRegistry(t, fleet, "alice", nil)
	schemaMap(t, reg, "fleet_summary")
	var out fleetSummaryResult
	decodePeersOK(t, runPeersTool(t, reg, "fleet_summary", `{}`), &out)
	if want := roomDataNote + "\n" + summary; out.Text != want {
		t.Fatalf("text = %q, want %q", out.Text, want)
	}
	if len(fleet.sumFor) != 1 || fleet.sumFor[0] != "alice" {
		t.Fatalf("Summary calls = %v, want [alice]", fleet.sumFor)
	}
}

func TestPeersSessionSearchListsAndRanks(t *testing.T) {
	base := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	long := strings.Repeat("长", 200)
	wantLong := string([]rune(long)[:160]) + "..."
	sessions := &fakeSessions{
		list: []*session.Session{
			{ID: "a1", Title: "Login bug", Workspace: "/ws/alpha", UpdatedAt: base.Add(-1 * time.Hour)},
			{ID: "b1", Title: "Refactor parser", Workspace: "/ws/beta", UpdatedAt: base},
			{ID: "c1", Title: "Login tests", Workspace: "/ws/alpha", UpdatedAt: base.Add(-2 * time.Hour)},
			// Children: hidden whatever the index says.
			{ID: "child", Title: "Login branch", Workspace: "/ws/alpha", UpdatedAt: base.Add(-3 * time.Hour), ParentSessionID: "a1"},
			{ID: "sa-7", Title: "Login sub run", Workspace: "/ws/alpha", UpdatedAt: base.Add(-4 * time.Hour)},
			{ID: "20260101-aaaa-tm-bob", Title: "Login tm", Workspace: "/ws/alpha", UpdatedAt: base.Add(-5 * time.Hour)},
		},
		hitsByQuery: map[string][]session.SearchResult{
			"login": {
				{SessionID: "b1", Title: "Refactor parser", Snippet: "... login ...", Timestamp: base},
				{SessionID: "child", Title: "Login branch", Timestamp: base},
				{SessionID: "sa-7", Title: "Login sub run", Timestamp: base},
			},
		},
		recent: map[string][]session.RecentMessage{
			"a1": {{Role: "assistant", Content: "on it"}, {Role: "user", Content: "Please fix\n  the login page"}},
			"b1": {{Role: "user", Content: long}},
		},
	}
	reg := newPeersRegistry(t, &fakeFleet{}, "alice", sessions)
	schemaMap(t, reg, "session_search")

	var out sessionSearchResult
	decodePeersOK(t, runPeersTool(t, reg, "session_search", `{"query":"login"}`), &out)
	if out.Count != 3 || len(out.Sessions) != 3 {
		t.Fatalf("count = %d, want 3 (children hidden): %+v", out.Count, out)
	}
	// Title hits first (newest first), then the transcript hit.
	if ids := rowIDs(out.Sessions); strings.Join(ids, ",") != "a1,c1,b1" {
		t.Fatalf("order = %v, want [a1 c1 b1]", ids)
	}
	a1 := out.Sessions[0]
	if a1.Workspace != "/ws/alpha" || a1.Snippet != "Please fix the login page" || !a1.Updated.Equal(base.Add(-time.Hour)) {
		t.Fatalf("a1 row = %+v", a1)
	}
	if snip := out.Sessions[2].Snippet; snip != wantLong {
		t.Fatalf("b1 snippet = %q (%d runes), want 160 runes + ...", snip, len([]rune(snip)))
	}
	if sessions.queries[len(sessions.queries)-1] != "login" {
		t.Fatalf("SearchSessions queries = %v", sessions.queries)
	}

	// ANDed keywords on titles: only the bug.
	decodePeersOK(t, runPeersTool(t, reg, "session_search", `{"query":"login BUG"}`), &out)
	if ids := rowIDs(out.Sessions); strings.Join(ids, ",") != "a1" {
		t.Fatalf("order = %v, want [a1]", ids)
	}

	// Workspace filter is a case-insensitive substring.
	decodePeersOK(t, runPeersTool(t, reg, "session_search", `{"query":"login","workspace":"/WS/ALPHA"}`), &out)
	if ids := rowIDs(out.Sessions); strings.Join(ids, ",") != "a1,c1" {
		t.Fatalf("order = %v, want [a1 c1]", ids)
	}

	// No query: the most recently updated sessions; the limit bounds the page.
	decodePeersOK(t, runPeersTool(t, reg, "session_search", `{}`), &out)
	if ids := rowIDs(out.Sessions); strings.Join(ids, ",") != "b1,a1,c1" {
		t.Fatalf("recent order = %v, want [b1 a1 c1]", ids)
	}
	decodePeersOK(t, runPeersTool(t, reg, "session_search", `{"limit":2}`), &out)
	if ids := rowIDs(out.Sessions); out.Count != 2 || strings.Join(ids, ",") != "b1,a1" {
		t.Fatalf("limited page = %d %v, want 2 [b1 a1]", out.Count, ids)
	}
	decodePeersOK(t, runPeersTool(t, reg, "session_search", `{"workspace":"/ws/gamma"}`), &out)
	if out.Count != 0 || out.Sessions == nil {
		t.Fatalf("no match = %+v, want an empty list", out)
	}

	// Store errors surface as error results.
	sessions.searchErr = errors.New("index unreadable")
	wantErrResult(t, runPeersTool(t, reg, "session_search", `{"query":"login"}`), "index unreadable")
	sessions.listErr = errors.New("store offline")
	wantErrResult(t, runPeersTool(t, reg, "session_search", `{}`), "store offline")
}

// Sub-agents and teammates never hold the Room / fleet tools: the marker is
// honoured by BlockSubAgentTools, TeammateRegistry drops them by name, the
// parent registry stays intact, and no name is classified child-safe.
func TestPeersToolsBlockedForSubAgents(t *testing.T) {
	reg := newPeersRegistry(t, &fakeFleet{}, "alice", &fakeSessions{})
	clone := reg.Clone()
	BlockSubAgentTools(clone)
	teammate := TeammateRegistry(reg, nil)
	blocked := map[string]bool{}
	for _, name := range subAgentBlockedNames(reg) {
		blocked[name] = true
	}
	denied := teammateDeniedSet()
	for _, name := range peersToolNames {
		if _, ok := clone.Get(name); ok {
			t.Errorf("%q survived BlockSubAgentTools", name)
		}
		if _, ok := reg.Get(name); !ok {
			t.Errorf("BlockSubAgentTools dropped %q from the parent registry", name)
		}
		if !blocked[name] {
			t.Errorf("%q is missing from subAgentBlockedNames", name)
		}
		if !denied[name] {
			t.Errorf("%q is missing from TeammateDeniedTools", name)
		}
		if _, ok := teammate.Get(name); ok {
			t.Errorf("%q reached the teammate registry", name)
		}
		if childAllowedToolNames[name] || teammateExtraAllowedTools[name] {
			t.Errorf("%q is listed as child- or teammate-allowed", name)
		}
	}
}

// stubRunner is a peers.Runner that only records.
type stubRunner struct {
	submitted []string
	busy      bool
	cancelled bool
	closed    bool
}

func (r *stubRunner) Submit(text string) error {
	r.submitted = append(r.submitted, text)
	r.busy = true
	return nil
}
func (r *stubRunner) Busy() bool    { return r.busy }
func (r *stubRunner) Cancel() error { r.cancelled = true; r.busy = false; return nil }
func (r *stubRunner) Close() error  { r.closed = true; return nil }

// The facade against the real Fleet: History pages and marks read, SpawnBuilt
// builds through the injected builder, Summary renders the read model, and
// the guard refusal reaches Say.
func TestPeersFleetAPIOnRealFleet(t *testing.T) {
	var built []peers.AgentSpec
	runners := map[string]*stubRunner{}
	build := func(spec peers.AgentSpec) (peers.Runner, error) {
		built = append(built, spec)
		r := &stubRunner{}
		runners[spec.Name] = r
		return r, nil
	}
	f, err := peers.NewFleet(peers.FleetConfig{HostWorkspace: "/host/ws", RoomDir: t.TempDir(), Build: build, TalkGuard: 6})
	if err != nil {
		t.Fatal(err)
	}
	var api peers.FleetAPI = f
	_ = api
	if err := f.Add(&peers.Agent{Name: "alice", Role: "dev", Workspace: "/host/ws", Charter: "build things", Home: true}, &stubRunner{}); err != nil {
		t.Fatal(err)
	}

	// History: the unread page (ids 1 and 2), then nothing, and an explicit
	// older cursor (after id 1) that never moves the read cursor back.
	for _, text := range []string{"hello team", "second"} {
		if _, err := f.HumanSay(text); err != nil {
			t.Fatal(err)
		}
	}
	msgs, next, err := f.History("alice", 0, 0)
	if err != nil || len(msgs) != 2 || msgs[1].Text != "second" || next != 2 {
		t.Fatalf("History = %+v %d %v", msgs, next, err)
	}
	msgs, next2, _ := f.History("alice", 0, 40)
	if len(msgs) != 0 || next2 != next {
		t.Fatalf("second History = %+v %d, want empty at %d", msgs, next2, next)
	}
	msgs, _, _ = f.History("alice", 1, 40)
	if len(msgs) != 1 || msgs[0].ID != 2 {
		t.Fatalf("re-read older page = %+v", msgs)
	}
	if msgs, _, _ = f.History("alice", 0, 40); len(msgs) != 0 {
		t.Fatalf("re-reading an older page made messages unread again: %+v", msgs)
	}
	if _, _, err := f.History("nobody", 0, 40); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("unknown agent History err = %v", err)
	}

	// SpawnBuilt builds through the builder and registers.
	spec := peers.AgentSpec{Name: "bob", Role: "tester", Workspace: "/host/ws", Charter: "test things", SpawnedBy: "alice"}
	bob, err := f.SpawnBuilt(spec, "glm-5")
	if err != nil {
		t.Fatal(err)
	}
	if bob.Status != peers.StatusIdle || bob.Model != "glm-5" || len(built) != 1 || built[0] != spec {
		t.Fatalf("bob = %+v built = %+v", bob, built)
	}
	if _, err := f.SpawnBuilt(peers.AgentSpec{Name: "bad name", Role: "x"}, ""); err == nil || len(built) != 1 {
		t.Fatalf("invalid spec must fail before building: err=%v built=%v", err, built)
	}
	// The host's resolver settles the spec before the builder runs; a
	// resolution failure surfaces and builds nothing.
	f.ResolveSpec = func(spec peers.AgentSpec) (peers.AgentSpec, error) {
		if spec.Name == "broken" {
			return spec, errors.New("worktree creation failed")
		}
		if spec.Workspace == "" {
			spec.Workspace = "/host/.ggcode/worktrees/" + spec.Name
		}
		return spec, nil
	}
	carol, err := f.SpawnBuilt(peers.AgentSpec{Name: "carol", Role: "writer", Charter: "write docs"}, "glm-5-air")
	if err != nil || carol.Workspace != "/host/.ggcode/worktrees/carol" || built[1].Workspace != carol.Workspace {
		t.Fatalf("resolved spawn: carol=%+v err=%v built=%+v", carol, err, built)
	}
	if _, err := f.SpawnBuilt(peers.AgentSpec{Name: "broken", Role: "x"}, ""); err == nil || !strings.Contains(err.Error(), "worktree creation failed") || len(built) != 2 {
		t.Fatalf("resolution failure: err=%v built=%v", err, built)
	}
	f.ResolveSpec = nil

	// Summary: roster, the current tool of a working agent, guard and board.
	f.SetStatus("bob", true)
	if bob.Ring == nil {
		t.Fatal("spawned agent has no ring")
	}
	bob.Ring.Add(provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{Name: "read_file"}})
	sum := f.Summary("alice")
	for _, want := range []string{"you are alice", "alice · dev · idle", "bob · tester · working", "model glm-5", "/host/ws",
		"tool read_file", "charter: test things", "spawned by alice", "Guard: streak 0 of 6", "Board: 0 plan(s)"} {
		if !strings.Contains(sum, want) {
			t.Errorf("Summary lacks %q:\n%s", want, sum)
		}
	}
	bob.Ring.Add(provider.StreamEvent{Type: provider.StreamEventToolResult})
	sum = f.Summary("")
	if strings.Contains(sum, "tool read_file") || strings.Contains(sum, "you are") {
		t.Errorf("a finished tool is not current, and no agent means no 'you are':\n%s", sum)
	}

	// Subscribe reaches the Room.
	if err := f.Subscribe("alice", peers.SubAll); err != nil || f.Room().Subscription("alice") != peers.SubAll {
		t.Fatalf("Subscribe err = %v, rule = %q", err, f.Room().Subscription("alice"))
	}

	// The guard: six agent posts pass, the seventh is refused with "human
	// input needed", the summary shows it tripped, a human post resets it.
	for i := 0; i < 6; i++ {
		if _, err := f.Say("alice", "ping"); err != nil {
			t.Fatalf("post %d refused: %v", i+1, err)
		}
	}
	if _, err := f.Say("alice", "ping"); err == nil || !strings.Contains(err.Error(), "human input needed") {
		t.Fatalf("guard refusal = %v", err)
	}
	sum = f.Summary("alice")
	if !strings.Contains(sum, "Guard: tripped - human input needed") {
		t.Errorf("Summary should show the tripped guard:\n%s", sum)
	}
	if _, err := f.HumanSay("stop"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Say("alice", "thanks"); err != nil {
		t.Fatalf("Say after a human post: %v", err)
	}

	// Close: a working agent the caller did not spawn is asked in the Room
	// (pending); its spawner closes it (the run is cancelled).
	runners["bob"].busy = true
	pending, err := f.Close("bob", "carol", false)
	if err != nil || !pending {
		t.Fatalf("Close by a peer = pending %v err %v", pending, err)
	}
	pending, err = f.Close("bob", "alice", false)
	if err != nil || pending {
		t.Fatalf("Close by the spawner = pending %v err %v", pending, err)
	}
	if _, ok := f.Agent("bob"); ok || !runners["bob"].cancelled || !runners["bob"].closed {
		t.Fatal("bob still registered or its runner not cancelled/closed")
	}
}
