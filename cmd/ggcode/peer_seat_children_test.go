package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/go-opentui/opentui"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/swarm"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// A seat is working while its children run (owner request 2027-01-02): the
// fleet folds the live sub-agents / teammates of a seat's own managers into
// its displayed status (peers.SetChildActivity, childActivityOf), the Room's
// agents list and fleet_summary say what runs, and a mention still starts a
// normal turn. The peers package pins the status rules; these pin the host
// wiring: the managers' callbacks reach the fleet, and the real rendering.
//
// The fleet's agent fields are written and read on the UI thread (SetStatus
// comes from the shell's turn callbacks there, the Room's refresh reads them
// unlocked), so every write and read below runs there too (uiProbe): a
// -race run must see what production sees.

// seatState is an agent's displayed state, read on the UI thread.
type seatState struct {
	status string
	busy   bool
	child  peers.ChildActivity
	since  time.Time
}

func readSeat(t *testing.T, app *opentui.App, a *peers.Agent) seatState {
	t.Helper()
	var st seatState
	uiProbe(t, app, func() {
		st = seatState{status: a.Status, busy: a.Busy(), child: a.Child, since: a.WorkingSince}
	})
	return st
}

// waitSeatState polls the agent on the UI thread until cond holds.
func waitSeatState(t *testing.T, app *opentui.App, a *peers.Agent, what string, cond func(seatState) bool) seatState {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var st seatState
	for time.Now().Before(deadline) {
		st = readSeat(t, app, a)
		if cond(st) {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s: status %q busy %v child %+v since %v", what, st.status, st.busy, st.child, st.since)
	return st
}

// TestFleetUIAgentsListNamesASeatsChildren: the Room's agents list shows a
// seat as working with what runs ("subagent ×2") while its main turn is
// idle, fleet_summary does too, and a mention to it starts a new turn.
func TestFleetUIAgentsListNamesASeatsChildren(t *testing.T) {
	fleet, ui, _, sim := roomUI(t)
	devRun := &fakeRunner{}
	if err := fleet.Add(&peers.Agent{Name: "dev", Role: "developer", Workspace: fleet.HostWorkspace(), Status: peers.StatusIdle, Ring: peers.NewRing(10)}, devRun); err != nil {
		t.Fatal(err)
	}
	a, _ := fleet.Agent("dev")
	// The refresh builds the agents list on the UI thread (never from the test
	// goroutine: the app loop renders concurrently).
	ui.callOnUI(func() { ui.refresh() })
	waitScreen(t, ui.app, sim, "dev")
	uiProbe(t, ui.app, func() { fleet.SetChildActivity("dev", peers.ChildActivity{Subagents: 2}) })
	// The agents list row: working, and the tool line names the children
	// (the ring has no tool of a turn - the seat's own turn never ran).
	waitScreen(t, ui.app, sim, "subagent ×2")
	if st := readSeat(t, ui.app, a); st.status != peers.StatusWorking || st.busy {
		t.Fatalf("the seat shows working while its main turn is idle: %+v", st)
	}
	if text := fleet.Summary(""); !strings.Contains(text, " · subagent ×2") {
		t.Fatalf("fleet_summary must name the children:\n%s", text)
	}
	// Routing is unchanged: the mention reaches the idle runner as a turn.
	if _, err := fleet.HumanSay("@dev status of the review?"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		devRun.mu.Lock()
		got := append([]string(nil), devRun.texts...)
		devRun.mu.Unlock()
		if len(got) > 0 {
			if len(got) != 1 || !strings.Contains(got[0], "status of the review?") {
				t.Fatalf("the mention must start a turn on the idle seat, got %q", got)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the mention never reached the seat's runner")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The children end: the row goes back to idle (the tool line of the
	// children goes with it).
	uiProbe(t, ui.app, func() { fleet.SetChildActivity("dev", peers.ChildActivity{}) })
	if st := readSeat(t, ui.app, a); st.status != peers.StatusIdle {
		t.Fatalf("status = %q, want idle", st.status)
	}
	if text := fleet.Summary(""); strings.Contains(text, "subagent") {
		t.Fatalf("an idle seat names no children:\n%s", text)
	}
}

// childActivityVendor is an OpenAI-compatible vendor whose chat endpoint
// answers at once, or parks every request on a gate the test holds (so a
// teammate stays working for as long as the test looks at it) and signals
// entered when a request arrived.
type childActivityVendor struct {
	server *httptest.Server
	mu     sync.Mutex
	chats  int
	gate   chan struct{}
	enter  chan struct{}
}

func newChildActivityVendor(t *testing.T) *childActivityVendor {
	t.Helper()
	v := &childActivityVendor{}
	v.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/models"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "test-model"}}})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/chat/completions"):
			v.mu.Lock()
			v.chats++
			gate, enter := v.gate, v.enter
			v.mu.Unlock()
			if enter != nil {
				select {
				case enter <- struct{}{}:
				default:
				}
			}
			if gate != nil {
				<-gate
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fl := w.(http.Flusher)
			fmt.Fprintf(w, "data: %s\n\n", `{"id":"1","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"content":"done"},"finish_reason":null}]}`)
			fmt.Fprintf(w, "data: %s\n\n", `{"id":"1","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
			fmt.Fprint(w, "data: [DONE]\n\n")
			fl.Flush()
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	t.Cleanup(v.server.Close)
	return v
}

func (v *childActivityVendor) chatCount() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.chats
}

// block parks the chat requests from now on until release; the returned
// channel gets a token per request that arrived.
func (v *childActivityVendor) block() <-chan struct{} {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.gate = make(chan struct{})
	v.enter = make(chan struct{}, 8)
	return v.enter
}

// release lets every parked request answer; idempotent.
func (v *childActivityVendor) release() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.gate != nil {
		close(v.gate)
		v.gate, v.enter = nil, nil
	}
}

// writeChildActivityHome is writeTestHome with the ad-hoc vendor pointing at
// the test's own model server.
func writeChildActivityHome(t *testing.T, baseURL string) string {
	t.Helper()
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	yaml := fmt.Sprintf(`vendor: adhoc
endpoint: adhoc
model: test-model
vendors:
  adhoc:
    display_name: Ad-hoc
    api_key: test-key
    endpoints:
      adhoc:
        display_name: Ad-hoc (openai)
        protocol: openai
        base_url: %s/v1
        selected_model: test-model
        models: [test-model]
`, baseURL)
	if err := os.WriteFile(filepath.Join(cfgDir, "ggcode.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	return home
}

// TestSeatStatusFollowsItsSubagentsAndTeammates: the real path. A seat built
// through buildPeerSeat (its shell on the UI thread, like production) owns a
// sub-agent manager and a swarm manager; a run that starts in the first and a
// teammate that goes working in the second flip the seat's displayed status
// through the managers' own callbacks - the Room's agents list says what runs
// - while a mention to the seat still starts a turn of its own.
func TestSeatStatusFollowsItsSubagentsAndTeammates(t *testing.T) {
	v := newChildActivityVendor(t)
	home := writeChildActivityHome(t, v.server.URL)
	t.Setenv("HOME", home)
	t.Setenv("GGCODE_CONFIG", filepath.Join(home, ".ggcode", "ggcode.yaml"))
	cfgFile := filepath.Join(home, ".ggcode", "ggcode.yaml")
	hostWs := t.TempDir()
	peerWs := t.TempDir()
	fleet := newTestFleet(t, hostWs)
	sim := newCmdSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	host := &peerHost{cfgFile: cfgFile, app: app, fleet: fleet}
	t.Setenv("GGCODE_FLEET_LANCHAT", "")
	store, err := session.NewJSONLStore(filepath.Join(home, ".ggcode", "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	host.registerPeersTools = func(reg *toolpkg.Registry, f *peers.Fleet, agentName string) error {
		return registerPeersToolsFor(reg, f, agentName, store)
	}
	host.store = store
	fleet.Build = host.build
	fleet.ResolveSpec = host.resolveSpec
	ui := newFleetUI(app, fleet, host, config.DefaultConfig())
	host.ui = ui
	stop := runCmdApp(t, app, sim, 120, 30)
	t.Cleanup(stop)
	if err := fleet.Add(&peers.Agent{Name: homeAgentName, Role: "main", Workspace: hostWs, Home: true, Status: peers.StatusIdle, Ring: peers.NewRing(peers.DefaultRingSize)}, homeSeat{}); err != nil {
		t.Fatal(err)
	}
	ui.launchSpawn(peers.AgentSpec{Name: "worker", Role: "main", Workspace: peerWs, Model: "test-model"})
	a := waitAgent(t, fleet, "worker")
	seat := waitSeat(t, host, "worker")
	// Release the seat on the UI thread (the app loop is still running: the
	// stop below is registered earlier, so it runs after this). Close takes
	// the panel's frame out of the shared node tree; off the UI thread that
	// races the loop's render - the pre-existing pattern of the tests that
	// defer seat.Close().
	t.Cleanup(func() {
		uiProbe(t, app, func() {
			_ = seat.Close()
			// The team's loop goroutines end with the manager (the seat's
			// Close leaves persistent teams to their own teardown).
			seat.swarmMgr.Shutdown()
		})
	})
	// The idle wakes are the shell's own business (a finished child wakes an
	// idle parent with a digest turn): off here, so the status below is the
	// children's alone.
	seat.shell.StopSubagentIdleWake()
	seat.shell.StopLeaderInboxIdleWake()
	if st := readSeat(t, app, a); st.status != peers.StatusIdle {
		t.Fatalf("fixture: the seat starts idle, got %+v", st)
	}

	// A sub-agent run starts in the seat's own manager while its main turn
	// is idle: the manager's callback reaches the fleet and the seat shows
	// working, with the run named.
	id := seat.subMgr.Spawn("code-reviewer", "review the diff", "review the diff", nil, context.Background())
	if !seat.subMgr.SetCancel(id, func() {}) { // the run's goroutine started: Running
		t.Fatal("the run did not start")
	}
	st := waitSeatState(t, app, a, "a running sub-agent must make the seat working", func(st seatState) bool { return st.status == peers.StatusWorking })
	if st.busy || st.since.IsZero() {
		t.Fatalf("working on a child alone: main turn idle, clock started: %+v", st)
	}
	if got := st.child.Label(); got != "subagent code-reviewer" {
		t.Fatalf("label = %q, want the run named", got)
	}
	// The Room's agents list says what runs.
	waitScreen(t, app, sim, "subagent code-reviewer")
	if text := fleet.Summary(""); !strings.Contains(text, " · subagent code-reviewer") {
		t.Fatalf("fleet_summary must name the run:\n%s", text)
	}

	// Routing is unchanged: a mention to the seat starts a turn of its own
	// (the seat's agent asks the model), and when that turn ends the seat
	// stays working - the run is still going.
	before := v.chatCount()
	if _, err := fleet.HumanSay("@worker status of the review?"); err != nil {
		t.Fatal(err)
	}
	if n := waitChats(t, v, before+1); n <= before {
		t.Fatalf("the mention must start a turn (a model request), chats = %d want > %d", n, before)
	}
	st = waitSeatState(t, app, a, "the turn ended with the run still going", func(st seatState) bool { return !st.busy })
	if st.status != peers.StatusWorking || st.child.Subagents != 1 {
		t.Fatalf("the turn ended with the run still going: %+v", st)
	}

	// The run ends: idle again.
	seat.subMgr.Complete(id, "reviewed", nil)
	st = waitSeatState(t, app, a, "the last child ending leaves the seat idle", func(st seatState) bool {
		return st.status == peers.StatusIdle && !st.busy && !st.child.Active()
	})
	if !st.since.IsZero() {
		t.Fatalf("the clock stops with the last child: %+v", st)
	}

	// A teammate of the seat's swarm team goes working: the same, through
	// the swarm manager's callback, named as a teammate. The vendor parks the
	// teammate's model request so it is working while the test looks.
	team := seat.swarmMgr.CreateTeam("review", "worker")
	tm, err := seat.swarmMgr.SpawnTeammate(team.ID, "reviewer", "", nil)
	if err != nil {
		t.Fatalf("spawn teammate: %v", err)
	}
	t.Cleanup(v.release)
	entered := v.block()
	if err := seat.swarmMgr.SendToTeammate(team.ID, tm.ID, swarm.MailMessage{Content: "review the diff"}); err != nil {
		t.Fatalf("send to teammate: %v", err)
	}
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the teammate never asked the model")
	}
	st = waitSeatState(t, app, a, "a working teammate must make the seat working", func(st seatState) bool { return st.status == peers.StatusWorking })
	if st.busy {
		t.Fatalf("working on a teammate alone: main turn idle: %+v", st)
	}
	if got := st.child.Label(); got != "teammate reviewer" {
		t.Fatalf("label = %q, want the teammate named", got)
	}
	waitScreen(t, app, sim, "teammate reviewer")
	// The teammate finishes: idle again.
	v.release()
	waitSeatState(t, app, a, "the teammate finishing leaves the seat idle", func(st seatState) bool {
		return st.status == peers.StatusIdle && !st.busy && !st.child.Active()
	})
}

func waitChats(t *testing.T, v *childActivityVendor, want int) int {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if n := v.chatCount(); n >= want {
			return n
		}
		time.Sleep(20 * time.Millisecond)
	}
	return v.chatCount()
}

// TestChildActivityOfCountsRunningSubagents: the report a seat's hook takes
// from its managers - live runs only (a pending run queued for a slot is not
// working), one run named, several counted, nothing once they completed.
func TestChildActivityOfCountsRunningSubagents(t *testing.T) {
	mgr := subagent.NewManager(config.SubAgentConfig{})
	t.Cleanup(mgr.Shutdown)
	if act := childActivityOf(mgr, nil); act.Active() {
		t.Fatalf("an empty manager reports no children, got %+v", act)
	}
	ctx := context.Background()
	one := mgr.Spawn("code-reviewer", "review the diff", "review the diff", nil, ctx)
	two := mgr.Spawn("worker", "build", "build", nil, ctx)
	if act := childActivityOf(mgr, nil); act.Active() {
		t.Fatalf("a pending run is not working yet, got %+v", act)
	}
	if !mgr.SetCancel(one, func() {}) {
		t.Fatal("run one did not start")
	}
	if act := childActivityOf(mgr, nil); act.Subagents != 1 || act.SubagentName != "code-reviewer" || act.Label() != "subagent code-reviewer" {
		t.Fatalf("one live run, named: %+v", act)
	}
	if !mgr.SetCancel(two, func() {}) {
		t.Fatal("run two did not start")
	}
	if act := childActivityOf(mgr, nil); act.Subagents != 2 || act.SubagentName != "" || act.Label() != "subagent ×2" {
		t.Fatalf("two live runs, counted: %+v", act)
	}
	mgr.Complete(one, "reviewed", nil)
	if act := childActivityOf(mgr, nil); act.Subagents != 1 || act.SubagentName != "worker" {
		t.Fatalf("the finished run no longer counts: %+v", act)
	}
	mgr.Complete(two, "built", nil)
	if act := childActivityOf(mgr, nil); act.Active() {
		t.Fatalf("no child runs once both completed, got %+v", act)
	}
}
