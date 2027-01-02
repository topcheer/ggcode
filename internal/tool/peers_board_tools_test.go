package tool

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/peers"
)

// --- FleetAPI additions for the fake (board, peer_ask, peer_context) ---------

type askCall struct {
	peer    string
	text    string
	timeout time.Duration
}

type replyCall struct {
	agent, text string
	inReplyTo   int64
}

func (f *fakeFleet) Board() *peers.Board { return f.board }

func (f *fakeFleet) BoardChanged() {
	f.mu.Lock()
	f.boardChanged++
	f.mu.Unlock()
}

func (f *fakeFleet) AgentInfo(name string) (peers.AgentInfo, bool) {
	for _, a := range f.agents {
		if a != nil && a.Name == name {
			return peers.AgentInfo{Name: a.Name, Role: a.Role, Status: a.Status, Model: a.Model,
				Workspace: a.Workspace, Charter: a.Charter, SpawnedBy: a.SpawnedBy}, true
		}
	}
	return peers.AgentInfo{}, false
}

func (f *fakeFleet) Transcript(agent string, limit int) ([]peers.TranscriptItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	items, ok := f.transcript[agent]
	if !ok {
		return nil, &peersNotFoundError{agent: agent}
	}
	return items, nil
}

type peersNotFoundError struct{ agent string }

func (e *peersNotFoundError) Error() string { return "peers: agent \"" + e.agent + "\" not found" }

func (f *fakeFleet) Ask(ctx context.Context, agent, peer, text string, timeout time.Duration) (peers.AskOutcome, error) {
	f.mu.Lock()
	f.askCalls = append(f.askCalls, askCall{peer: peer, text: text, timeout: timeout})
	out, err := f.askOut, f.askErr
	f.mu.Unlock()
	return out, err
}

func (f *fakeFleet) Reply(agent, text string, inReplyTo int64) (peers.Message, error) {
	f.mu.Lock()
	f.replies = append(f.replies, replyCall{agent: agent, text: text, inReplyTo: inReplyTo})
	f.mu.Unlock()
	return f.sayMsg, f.sayErr
}

// sayCardCall is one room_say with a card the fake recorded.
type sayCardCall struct {
	agent, text string
	card        *peers.RoomCard
	inReplyTo   int64
}

func (f *fakeFleet) SayCard(agent, text string, card *peers.RoomCard, inReplyTo int64) (peers.Message, error) {
	f.mu.Lock()
	f.sayCards = append(f.sayCards, sayCardCall{agent: agent, text: text, card: card, inReplyTo: inReplyTo})
	msg, err := f.sayMsg, f.sayErr
	f.mu.Unlock()
	return msg, err
}

// resolveCall is one room_say with close_card the fake recorded.
type resolveCall struct {
	agent string
	id    int64
}

func (f *fakeFleet) ResolveCard(agent string, id int64) error {
	f.mu.Lock()
	f.resolved = append(f.resolved, resolveCall{agent: agent, id: id})
	err := f.resolveErr
	f.mu.Unlock()
	return err
}

// --- Board tools -------------------------------------------------------------

// boardRegistries builds a fake fleet with a real Board and one registry per
// agent (each agent has its own tools, as in production).
func boardRegistries(t *testing.T, names ...string) (*fakeFleet, map[string]*Registry) {
	t.Helper()
	board, err := peers.OpenBoard(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeFleet{board: board}
	for _, n := range names {
		f.agents = append(f.agents, &peers.Agent{Name: n, Role: "main", Status: peers.StatusIdle})
	}
	regs := map[string]*Registry{}
	for _, n := range names {
		regs[n] = newPeersRegistry(t, f, n, nil)
	}
	return f, regs
}

func decodeMap(t *testing.T, res Result) map[string]any {
	t.Helper()
	if res.IsError {
		t.Fatalf("unexpected error result: %s", res.Content)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(res.Content), &m); err != nil {
		t.Fatalf("result is not a JSON object (%s): %v", res.Content, err)
	}
	return m
}

func num(t *testing.T, m map[string]any, key string) float64 {
	t.Helper()
	v, ok := m[key].(float64)
	if !ok {
		t.Fatalf("%s is missing or not a number: %v", key, m[key])
	}
	return v
}

// TestBoardToolsPlanLifecycle walks a plan through the tools as three agents
// would: create, list, assign (wake), take, start, progress, done, accept -
// with the dependency block and the acceptance refusals on the way.
func TestBoardToolsPlanLifecycle(t *testing.T) {
	f, regs := boardRegistries(t, "alpha", "beta", "gamma")
	alpha, beta, gamma := regs["alpha"], regs["beta"], regs["gamma"]

	created := decodeMap(t, runPeersTool(t, alpha, "plan_create", `{"subject":"ship login","goal":"users can log in","coordinator":"alpha","tasks":[{"title":"write the form"},{"title":"wire the API","depends_on":["t-1"]}]}`))
	planID, _ := created["plan_id"].(string)
	if planID == "" || num(t, created, "rev") != 1 {
		t.Fatalf("plan_create = %v", created)
	}
	if _, isCoordinator := created["tasks"]; !isCoordinator {
		t.Logf("plan_create result: %v", created)
	}

	// plan_list shows the plan with blocked_by on the dependent task and the
	// caller's own task marked.
	listed := runPeersTool(t, alpha, "plan_list", `{}`)
	if !strings.Contains(listed.Content, planID) || !strings.Contains(listed.Content, `"blocked_by":["t-1"]`) {
		t.Fatalf("plan_list must show the plan and the dependency:\n%s", listed.Content)
	}

	// task_assign hands t-1 to beta and wakes it with a mention.
	assigned := decodeMap(t, runPeersTool(t, alpha, "task_assign", `{"plan_id":"`+planID+`","task_id":"t-1","owner":"beta"}`))
	rev := int(num(t, assigned, "rev"))
	if rev != 2 {
		t.Fatalf("assign rev = %d, want 2 (%v)", rev, assigned)
	}
	f.mu.Lock()
	woke := ""
	for _, c := range f.said {
		if strings.Contains(c.text, "@beta") && strings.Contains(c.text, "write the form") {
			woke = c.text
		}
	}
	f.mu.Unlock()
	if woke == "" {
		t.Fatal("task_assign must post a Room mention that wakes the owner")
	}

	// beta takes and starts t-1; the dependent t-2 is blocked until t-1 is
	// accepted (the Board's wording surfaces verbatim).
	runPeersTool(t, beta, "task_take", `{"plan_id":"`+planID+`","task_id":"t-1"}`)
	if res := runPeersTool(t, beta, "task_start", `{"plan_id":"`+planID+`","task_id":"t-2"}`); !res.IsError || !strings.Contains(res.Content, "t-1") {
		t.Fatalf("starting a blocked task must fail naming the dependency: %s", res.Content)
	}
	started := decodeMap(t, runPeersTool(t, beta, "task_start", `{"plan_id":"`+planID+`","task_id":"t-1"}`))
	progress := decodeMap(t, runPeersTool(t, beta, "task_progress", `{"plan_id":"`+planID+`","task_id":"t-1","progress":"50%","note":"form done, wiring next"}`))
	_ = progress
	// Only the owner records progress.
	if res := runPeersTool(t, gamma, "task_progress", `{"plan_id":"`+planID+`","task_id":"t-1","progress":"99%"}`); !res.IsError {
		t.Fatalf("a foreign agent must not record progress: %s", res.Content)
	}
	done := decodeMap(t, runPeersTool(t, beta, "task_done", `{"plan_id":"`+planID+`","task_id":"t-1","summary":"form shipped","evidence":"login.go, go test ./..."}`))
	_ = done
	plan, _ := f.board.Plan(planID)
	if plan.Tasks[0].State != "delivered" || !strings.Contains(plan.Tasks[0].Evidence, "login.go") {
		t.Fatalf("t-1 must be delivered with evidence: %+v", plan.Tasks[0])
	}

	// Acceptance is human by default: neither the owner nor the coordinator
	// may accept through the tool.
	for name, reg := range map[string]*Registry{"beta": beta, "alpha": alpha} {
		if res := runPeersTool(t, reg, "task_accept", `{"plan_id":"`+planID+`","task_id":"t-1"}`); !res.IsError || !strings.Contains(res.Content, "human") {
			t.Fatalf("%s must be refused accepting a human-accepted task: %s", name, res.Content)
		}
	}
	// Delegated acceptance: the coordinator accepts, others still cannot.
	if _, err := f.board.SetAcceptance(planID, plan.Rev, "coordinator"); err != nil {
		t.Fatal(err)
	}
	if res := runPeersTool(t, beta, "task_accept", `{"plan_id":"`+planID+`","task_id":"t-1"}`); !res.IsError {
		t.Fatalf("the owner is not the coordinator: %s", res.Content)
	}
	runPeersTool(t, alpha, "task_accept", `{"plan_id":"`+planID+`","task_id":"t-1"}`)
	plan, _ = f.board.Plan(planID)
	if plan.Tasks[0].State != "accepted" {
		t.Fatalf("the coordinator must accept when delegated: %s", plan.Tasks[0].State)
	}
	// Now the dependency is satisfied: t-2 can start.
	runPeersTool(t, alpha, "task_assign", `{"plan_id":"`+planID+`","task_id":"t-2","owner":"gamma"}`)
	runPeersTool(t, gamma, "task_decline", `{"plan_id":"`+planID+`","task_id":"t-2","reason":"no API access"}`)
	plan, _ = f.board.Plan(planID)
	if plan.Tasks[1].State != "unassigned" || plan.Tasks[1].DeclineReason != "no API access" {
		t.Fatalf("decline must reset the task with its reason: %+v", plan.Tasks[1])
	}
	f.mu.Lock()
	declinePosted := false
	for _, c := range f.said {
		if strings.Contains(c.text, "no API access") {
			declinePosted = true
		}
	}
	changes := f.boardChanged
	f.mu.Unlock()
	if !declinePosted {
		t.Fatal("task_decline must post the reason in the Room")
	}
	if changes == 0 {
		t.Fatal("every mutation must announce board_update (BoardChanged)")
	}
	_ = started
}

// TestBoardRoomRowsGoThroughTheTranslator (owner directive 2027-01-01: a
// Room row without i18n gets i18n): the rows plan_create, task_assign and
// task_decline post are rendered through the fleet's translator in the host's
// language - the assigned and declined rows used to be hardcoded Chinese and
// showed that way in every language.
func TestBoardRoomRowsGoThroughTheTranslator(t *testing.T) {
	f, regs := boardRegistries(t, "alpha", "beta")
	f.translate = func(key string) string { return "«zh» " + key }
	m := decodeMap(t, runPeersTool(t, regs["alpha"], "plan_create",
		`{"subject":"login","tasks":[{"title":"write the form","owner":"beta"},{"title":"ship it","owner":"beta"}]}`))
	planID, _ := m["plan_id"].(string)
	runPeersTool(t, regs["alpha"], "task_assign", `{"plan_id":"`+planID+`","title":"review","owner":"beta"}`)
	runPeersTool(t, regs["beta"], "task_decline", `{"plan_id":"`+planID+`","task_id":"t-1","reason":"no API access"}`)
	f.mu.Lock()
	said := append([]sayCall(nil), f.said...)
	keys := append([]string(nil), f.trKeys...)
	f.mu.Unlock()
	joined := ""
	for _, c := range said {
		joined += "\n" + c.text
	}
	for _, want := range []string{
		// plan_create: one row per owned task, joined with "; ".
		"«zh» @beta task write the form assigned (plan login); «zh» @beta task ship it assigned (plan login)",
		"«zh» @beta task review assigned (plan login)",
		// task_decline names the coordinator (alpha, not the decliner) and goes through the catalog.
		"@alpha «zh» task write the form declined (plan login): no API access",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("the Room must carry the translated row %q, got:%s", want, joined)
		}
	}
	for _, literal := range []string{"已分配", "已拒绝", "；"} {
		if strings.Contains(joined, literal) {
			t.Fatalf("a hardcoded Chinese row must not reach the Room regardless of language, got %q in:%s", literal, joined)
		}
	}
	for _, key := range []string{"@%s task %s assigned (plan %s)", "task %s declined (plan %s): %s"} {
		found := false
		for _, k := range keys {
			found = found || k == key
		}
		if !found {
			t.Fatalf("the tools must ask the catalog for %q, asked %v", key, keys)
		}
	}
}

// TestPeerAskOutcomes pins peer_ask's four outcomes and the rate limit; the
// reply is wrapped as Room data.
func TestPeerAskOutcomes(t *testing.T) {
	f, regs := boardRegistries(t, "alpha", "beta")
	alpha := regs["alpha"]
	tool := mustPeersTool(t, alpha, "peer_ask").(*PeerAskTool)
	now := time.Now()
	tool.clock = func() time.Time { return now }

	// In time: the reply comes back wrapped as data.
	f.askOut = peers.AskOutcome{Question: peers.Message{ID: 7, From: "alpha"}, Reply: &peers.Message{ID: 8, From: "beta", Text: "use the sync path"}, Waited: 1500 * time.Millisecond}
	res := decodeMap(t, runPeersTool(t, alpha, "peer_ask", `{"agent":"beta","text":"which path?","timeout_sec":5}`))
	if res["ok"] != true || !strings.Contains(res["reply"].(string), roomDataNote) || !strings.Contains(res["reply"].(string), "use the sync path") || res["reply_from"] != "beta" || num(t, res, "waited_ms") != 1500 {
		t.Fatalf("in-time ask = %v", res)
	}
	f.mu.Lock()
	calls := append([]askCall(nil), f.askCalls...)
	f.mu.Unlock()
	if len(calls) != 1 || calls[0].peer != "beta" || calls[0].timeout != 5*time.Second {
		t.Fatalf("Ask calls = %+v", calls)
	}
	// Timeout: late, with the note, not an error result.
	f.askOut = peers.AskOutcome{Question: peers.Message{ID: 9, From: "alpha"}, Waited: 5 * time.Second}
	res = decodeMap(t, runPeersTool(t, alpha, "peer_ask", `{"agent":"beta","text":"and now?"}`))
	if res["ok"] == true || res["late"] != true || !strings.Contains(res["error"].(string), "no reply within 120s") || res["note"] == "" {
		t.Fatalf("timeout = %v", res)
	}
	// An ack-only reply is refused as ack.
	f.askOut = peers.AskOutcome{Question: peers.Message{ID: 10, From: "alpha"}, Reply: &peers.Message{ID: 11, From: "beta", Text: "@alpha ok"}, Waited: time.Second}
	res = decodeMap(t, runPeersTool(t, alpha, "peer_ask", `{"agent":"beta","text":"please elaborate"}`))
	if res["ack"] != true || res["ok"] == true {
		t.Fatalf("ack = %v", res)
	}
	// The guard refusal (a Go error) is returned verbatim.
	f.askErr = errors.New("room_say: conversation guard tripped - human input needed (/continue)")
	if res := runPeersTool(t, alpha, "peer_ask", `{"agent":"beta","text":"fourth"}`); !res.IsError || !strings.Contains(res.Content, "guard tripped") {
		t.Fatalf("guard refusal = %s", res.Content)
	}
	f.askErr = nil
	// Rate limit: 6 per rolling minute (4 used above), the 7th is refused
	// with the retry hint; a minute later the budget is back.
	// (4 used so far: in-time, timeout, ack, guard - the limiter counts every call.)
	runPeersTool(t, alpha, "peer_ask", `{"agent":"beta","text":"fifth"}`)
	runPeersTool(t, alpha, "peer_ask", `{"agent":"beta","text":"sixth"}`)
	if res := runPeersTool(t, alpha, "peer_ask", `{"agent":"beta","text":"seventh"}`); !res.IsError || !strings.Contains(res.Content, "rate limit") {
		t.Fatalf("rate limit = %s", res.Content)
	}
	now = now.Add(61 * time.Second)
	f.askOut = peers.AskOutcome{Question: peers.Message{ID: 12, From: "alpha"}, Reply: &peers.Message{ID: 13, From: "beta", Text: "back in budget"}, Waited: time.Second}
	if res := runPeersTool(t, alpha, "peer_ask", `{"agent":"beta","text":"eighth"}`); res.IsError {
		t.Fatalf("budget must reset after a minute: %s", res.Content)
	}
	// Asking yourself or an unknown agent is refused before the Room is touched.
	for _, in := range []string{`{"agent":"alpha","text":"self?"}`, `{"agent":"ghost","text":"anyone?"}`} {
		if res := runPeersTool(t, alpha, "peer_ask", in); !res.IsError {
			t.Fatalf("%s must be refused: %s", in, res.Content)
		}
	}
}

// TestPeerContextShape pins peer_context: the roster row, the transcript
// items and the board entries, prefixed as Room data.
func TestPeerContextShape(t *testing.T) {
	f, regs := boardRegistries(t, "alpha", "beta")
	f.agents[1].Model, f.agents[1].Workspace, f.agents[1].Charter = "glm-5.3", "/ws/beta", "review PRs"
	f.mu.Lock()
	f.transcript = map[string][]peers.TranscriptItem{"beta": {
		{Seq: 1, At: time.Now(), AgentTextData: peers.AgentTextData{Kind: peers.TextKindText, Text: "reading the PR"}},
		{Seq: 2, At: time.Now(), AgentTextData: peers.AgentTextData{Kind: peers.TextKindToolCall, Tool: "edit_file", Text: `{"path":"review.md"}`}},
	}}
	f.mu.Unlock()
	if _, err := f.board.CreatePlan("review", "", "alpha", []peers.TaskSpec{{Title: "review #1", Owner: "beta"}}); err != nil {
		t.Fatal(err)
	}
	res := runPeersTool(t, regs["alpha"], "peer_context", `{"agent":"beta"}`)
	out := res.Content
	for _, want := range []string{roomDataNote, "review PRs", "/ws/beta", "glm-5.3", "reading the PR", "edit_file", "review #1", "assigned"} {
		if !strings.Contains(out, want) {
			t.Errorf("peer_context must contain %q:\n%s", want, out)
		}
	}
	if res := runPeersTool(t, regs["alpha"], "peer_context", `{"agent":"ghost"}`); !res.IsError {
		t.Fatalf("unknown agent must be refused: %s", res.Content)
	}
}

// TestRoomSayReplyTo pins room_say's reply_to: it reaches the waiting Ask
// through FleetAPI.Reply.
func TestRoomSayReplyTo(t *testing.T) {
	f, regs := boardRegistries(t, "alpha", "beta")
	f.sayMsg = peers.Message{ID: 20, From: "beta"}
	runPeersTool(t, regs["beta"], "room_say", `{"text":"@alpha here is the answer","reply_to":19}`)
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.replies) != 1 || f.replies[0].inReplyTo != 19 || f.replies[0].agent != "beta" {
		t.Fatalf("Reply calls = %+v", f.replies)
	}
}

// TestTaskDoneWakesTheCoordinator pins P3 of the Room coordination loop
// (Room audit 2027-01-01): a delivery used to change the Board silently, so
// the coordinator - the Room host, or whoever coordinates the plan - never
// learned that a task was delivered: a human-accepted one never reached the
// human over IM, a coordinator-accepted one was never accepted. task_done
// posts a Room row as the owner that mentions the coordinator (it is woken)
// and names the acceptance mode, so the coordinator knows whether to accept
// or to present it. A guard refusal keeps the delivery and travels in the
// result like task_assign's.
func TestTaskDoneWakesTheCoordinator(t *testing.T) {
	f, regs := boardRegistries(t, "room", "beta")
	room, beta := regs["room"], regs["beta"]
	created := decodeMap(t, runPeersTool(t, room, "plan_create", `{"subject":"ship login","coordinator":"room","tasks":[{"title":"write the form","owner":"beta"}]}`))
	planID, _ := created["plan_id"].(string)
	runPeersTool(t, beta, "task_start", `{"plan_id":"`+planID+`","task_id":"t-1"}`)
	done := decodeMap(t, runPeersTool(t, beta, "task_done", `{"plan_id":"`+planID+`","task_id":"t-1","summary":"form shipped","evidence":"login.go"}`))
	if done["posted"] != true || done["state"] != "delivered" {
		t.Fatalf("task_done = %v, want delivered with the row posted", done)
	}
	f.mu.Lock()
	said := append([]sayCall(nil), f.said...)
	f.mu.Unlock()
	if len(said) != 2 || said[0].agent != "room" || said[1].agent != "beta" {
		t.Fatalf("Say calls = %+v, want plan_create's row then the owner's delivery row", said)
	}
	want := "@room task t-1 delivered (plan ship login, acceptance human): form shipped"
	if said[1].text != want {
		t.Fatalf("delivery row = %q, want %q", said[1].text, want)
	}
	// Delegated acceptance: the row says so - the coordinator accepts.
	created = decodeMap(t, runPeersTool(t, room, "plan_create", `{"subject":"ship logout","coordinator":"room","acceptance":"coordinator","tasks":[{"title":"wire the API","owner":"beta"}]}`))
	planID, _ = created["plan_id"].(string)
	runPeersTool(t, beta, "task_start", `{"plan_id":"`+planID+`","task_id":"t-1"}`)
	done = decodeMap(t, runPeersTool(t, beta, "task_done", `{"plan_id":"`+planID+`","task_id":"t-1","summary":"API wired"}`))
	if done["posted"] != true {
		t.Fatalf("task_done = %v", done)
	}
	f.mu.Lock()
	said = append([]sayCall(nil), f.said...)
	f.mu.Unlock()
	if got := said[len(said)-1]; got.agent != "beta" || got.text != "@room task t-1 delivered (plan ship logout, acceptance coordinator): API wired" {
		t.Fatalf("delivery row = %+v", got)
	}
	// The owner coordinating its own plan: the row is the record, the mention
	// of itself wakes nobody (the routing skips the speaker).
	created = decodeMap(t, runPeersTool(t, beta, "plan_create", `{"subject":"solo","tasks":[{"title":"polish","owner":"beta"}]}`))
	planID, _ = created["plan_id"].(string)
	decodeMap(t, runPeersTool(t, beta, "task_done", `{"plan_id":"`+planID+`","task_id":"t-1","summary":"polished"}`))
	f.mu.Lock()
	said = append([]sayCall(nil), f.said...)
	f.mu.Unlock()
	if got := said[len(said)-1]; got.text != "@beta task t-1 delivered (plan solo, acceptance human): polished" {
		t.Fatalf("own-plan delivery row = %+v", got)
	}
	// The guard refuses the row: the delivery stands, the refusal travels.
	created = decodeMap(t, runPeersTool(t, beta, "plan_create", `{"subject":"guarded","tasks":[{"title":"under guard","owner":"beta"}]}`))
	planID, _ = created["plan_id"].(string)
	runPeersTool(t, beta, "task_start", `{"plan_id":"`+planID+`","task_id":"t-1"}`)
	f.sayErr = errors.New("guard: human input needed")
	done = decodeMap(t, runPeersTool(t, beta, "task_done", `{"plan_id":"`+planID+`","task_id":"t-1","summary":"shipped anyway"}`))
	// posted is omitempty: an absent field is "the row did not go out".
	if done["state"] != "delivered" || done["posted"] != nil {
		t.Fatalf("a refused row must not fail the delivery: %v", done)
	}
	if wakeErr, _ := done["wake_error"].(string); !strings.Contains(wakeErr, "guard") {
		t.Fatalf("the refusal must travel in the result: %v", done)
	}
	plan, _ := f.board.Plan(planID)
	if plan.Tasks[0].State != "delivered" {
		t.Fatalf("the Board must hold the delivery, got %s", plan.Tasks[0].State)
	}
}
