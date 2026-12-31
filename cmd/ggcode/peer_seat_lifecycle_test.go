package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/go-opentui/opentui"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/runfile"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/task"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
)

// Seat lifecycle parity pins (closure audit of tui2 Room seats, 2026-12-31,
// G1 / G2 / G12; the fix lives in peer_seat_lifecycle.go and the call sites
// it names). Every test here fails on the pre-fix code where the behaviour
// is observable; the real-seat test drives the panel's own session switch
// and /new through the shell (Shell.RequestSessionSwitch / Shell.NewSession),
// the others drive the seat's host callbacks from wireSeatHostOptions over
// the wiring harness.

// ---- harness ----

// lifecycleHost is a Room host with a running UI and a worker workspace that
// is a git work tree (the resume reconciliation needs a real fingerprint),
// built like TestBuildPeerSeatRealRuntime so buildPeerSeat runs for real.
type lifecycleHost struct {
	host  *peerHost
	store *session.JSONLStore
	cfg   *config.Config
	ws    string
}

func newLifecycleHost(t *testing.T) *lifecycleHost {
	t.Helper()
	if err := exec.Command("git", "--version").Run(); err != nil {
		t.Skip("git not available")
	}
	home := writeTestHome(t)
	t.Setenv("HOME", home)
	t.Setenv("GGCODE_CONFIG", filepath.Join(home, ".ggcode", "ggcode.yaml"))
	cfgFile := filepath.Join(home, ".ggcode", "ggcode.yaml")
	hostWs := t.TempDir()
	ws := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "-b", "main", ws).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	if out, err := exec.Command("git", "-C", ws, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init").CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v: %s", err, out)
	}
	fleet := newTestFleet(t, hostWs)
	sim := newCmdSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	host := &peerHost{cfgFile: cfgFile, app: app, fleet: fleet}
	t.Setenv("GGCODE_FLEET_LANCHAT", "")
	// The seat's own store is the default dir under this HOME: the sessions
	// the test saves here are the ones it resumes, switches to and snapshots.
	store, err := session.NewJSONLStore(filepath.Join(home, ".ggcode", "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	host.store = store
	host.ui = newFleetUI(app, fleet, host, config.DefaultConfig())
	stop := runCmdApp(t, app, sim, 120, 30)
	t.Cleanup(stop)
	cfg, err := config.LoadWithInstance(cfgFile, ws)
	if err != nil {
		t.Fatal(err)
	}
	return &lifecycleHost{host: host, store: store, cfg: cfg, ws: ws}
}

func (lh *lifecycleHost) buildSeat(t *testing.T, resumeID string) *peerSeat {
	t.Helper()
	seat, err := lh.host.buildPeerSeat(peers.AgentSpec{Name: "worker", Role: "main", Workspace: lh.ws, Model: "test-model", SessionID: resumeID})
	if err != nil {
		t.Fatalf("buildPeerSeat: %v", err)
	}
	t.Cleanup(func() { _ = seat.Close() })
	return seat
}

// saveSession stores a session with one user turn (persist-eligible: the
// sidebar lists it and the store keeps it) and the given board / fingerprint.
func saveSession(t *testing.T, store *session.JSONLStore, ses *session.Session, taskSubject, staleBranch string) {
	t.Helper()
	board := task.NewManager()
	if taskSubject != "" {
		board.Create(taskSubject, "", "", nil)
	}
	data, err := board.SnapshotJSON()
	if err != nil {
		t.Fatal(err)
	}
	ses.TasksJSON = data
	if staleBranch != "" {
		fp := task.CaptureEnvFingerprint(ses.Workspace)
		if fp == nil || fp.Branch != "main" {
			t.Fatalf("workspace fingerprint = %+v, want branch main", fp)
		}
		stale := *fp
		stale.Branch = staleBranch
		ses.TasksEnvJSON = task.EncodeEnvFingerprint(&stale)
	}
	// Save only creates the file, and the meta record (workspace, board
	// snapshot) is written for sessions with a user turn on disk only - so the
	// turn lands first, then the meta, as the live paths persist them.
	if err := store.Save(ses); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendMessageToDisk(ses, provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hello"}}}); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendMetaToDisk(ses); err != nil {
		t.Fatal(err)
	}
}

func boardHas(data []byte, subject string) bool {
	var snap struct {
		Tasks []struct {
			Subject string `json:"subject"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(data, &snap); err != nil {
		return false
	}
	for _, tk := range snap.Tasks {
		if tk.Subject == subject {
			return true
		}
	}
	return false
}

func subjects(list []task.Task) string {
	out := make([]string, 0, len(list))
	for _, tk := range list {
		out = append(out, tk.Subject)
	}
	return strings.Join(out, ",")
}

func lifecycleSummaries(activeID, activeTitle string) []tui2.SessionSummary {
	return []tui2.SessionSummary{{ID: activeID, Title: activeTitle}}
}

// ---- G1: the real seat, through the panel's own switch and /new ----

// A seat built through the real construction path (buildPeerSeat) resumes a
// session whose board snapshot saw another branch: the startup resume note is
// shown like the home shell's (it used to be computed and discarded); a
// sidebar switch and /new then end in the activation chain - /tasks shows the
// entered session's board, the old session's snapshot is intact and the next
// snapshot never writes the stale board into the new session, the swarm
// manager's namespace follows and the agents panel is rebuilt.
func TestSeatLifecycleSwitchAndNewFollowTheEnteredSession(t *testing.T) {
	lh := newLifecycleHost(t)
	a := newOpenTUISession(lh.cfg, lh.ws)
	a.Title = "session a"
	saveSession(t, lh.store, a, "task-a", "stale-branch")
	b := newOpenTUISession(lh.cfg, lh.ws)
	b.Title = "session b"
	saveSession(t, lh.store, b, "task-b", "")
	seat := lh.buildSeat(t, a.ID)
	if cur := seat.backend.Session(); cur == nil || cur.ID != a.ID {
		t.Fatalf("the seat must resume session a, got %+v", cur)
	}

	// The startup resume note is in the transcript (G1): the stored board saw
	// another branch.
	if md := seat.shell.TranscriptMarkdownSync(); !strings.Contains(md, "stale-branch") {
		t.Fatalf("the startup resume note must be shown in the seat transcript, got %q", md)
	}

	// A sub-agent of session a is on the panel; the switch must drop it.
	seat.shell.HandleAgentUpdate(tui2.AgentUpdate{ID: "agent-a", Kind: "subagent", Status: "working"})
	if n := len(seat.shell.AgentSnapshotSync()); n != 1 {
		t.Fatalf("precondition: one tracked agent, got %d", n)
	}
	if err := seat.shell.RequestSessionSwitch(b.ID); err != nil {
		t.Fatalf("switch to session b: %v", err)
	}
	cur := seat.backend.Session()
	if cur == nil || cur.ID != b.ID {
		t.Fatalf("the seat must run session b after the switch, got %+v", cur)
	}
	// /tasks and the task_* tools act on the entered session's board.
	if list := seat.taskMgr.List(); len(list) != 1 || list[0].Subject != "task-b" {
		t.Fatalf("after the switch the board must be session b's (task-b), got %q", subjects(list))
	}
	// The session left keeps its own snapshot.
	if got, _ := lh.store.Load(a.ID); got == nil || !boardHas(got.TasksJSON, "task-a") || boardHas(got.TasksJSON, "task-b") {
		t.Fatalf("session a's snapshot must stay intact, got %s", got.TasksJSON)
	}
	// The swarm namespace follows (team_create / team_restore persist under
	// the session the seat runs).
	if seat.swarmMgr == nil {
		t.Fatal("the seat must have a swarm manager")
	}
	if ns := seat.swarmMgr.SessionNamespace(); ns != b.ID {
		t.Fatalf("swarm namespace after the switch = %q, want %q", ns, b.ID)
	}
	// The agents panel no longer shows session a's run.
	if n := len(seat.shell.AgentSnapshotSync()); n != 0 {
		t.Fatalf("the agents panel must be rebuilt for the entered session, got %d agent(s)", n)
	}

	// /new: a fresh session with an empty board, like the home shell.
	seat.shell.HandleAgentUpdate(tui2.AgentUpdate{ID: "agent-b", Kind: "subagent", Status: "working"})
	if n := len(seat.shell.AgentSnapshotSync()); n != 1 {
		t.Fatalf("precondition: one tracked agent on session b, got %d", n)
	}
	done := make(chan struct{})
	seat.host.app.Post(func() { seat.shell.NewSession(); close(done) })
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("NewSession did not run on the UI thread")
	}
	cur = seat.backend.Session()
	if cur == nil || cur.ID == "" || cur.ID == a.ID || cur.ID == b.ID {
		t.Fatalf("/new must activate a fresh session, got %+v", cur)
	}
	if list := seat.taskMgr.List(); len(list) != 0 {
		t.Fatalf("a fresh session has an empty board, got %q", subjects(list))
	}
	if n := len(seat.shell.AgentSnapshotSync()); n != 0 {
		t.Fatalf("the agents panel must be rebuilt after /new, got %d agent(s)", n)
	}
	if ns := seat.swarmMgr.SessionNamespace(); ns != cur.ID {
		t.Fatalf("swarm namespace after /new = %q, want %q", ns, cur.ID)
	}
	// The next snapshot writes the live (empty) board into the new session,
	// never the stale one; session b's snapshot carries b's own board.
	snapshotOpenTUITaskBoard(seat.backend, seat.taskMgr, lh.ws)
	if c, ip, p, _ := task.BoardStats(seat.backend.Session().TasksJSON); c+ip+p != 0 {
		t.Fatalf("the stale board must not be written into the new session (completed=%d in_progress=%d pending=%d): %s", c, ip, p, seat.backend.Session().TasksJSON)
	}
	if got, _ := lh.store.Load(b.ID); got == nil || !boardHas(got.TasksJSON, "task-b") || boardHas(got.TasksJSON, "task-a") {
		t.Fatalf("session b's snapshot must carry its own board (task-b), got %s", got.TasksJSON)
	}
}

// ---- G1: the delete-active replacement through the seat's host callback ----

// Deleting the active session starts a fresh one: its board is empty (the
// deleted session's board used to stay live, so /tasks kept listing it and the
// next snapshot wrote it into the replacement) and the agents panel is reset
// (the callback used to skip it).
func TestSeatLifecycleDeleteActiveStartsClean(t *testing.T) {
	s, ses := newWiringTestSeat(t)
	stale := s.taskMgr.Create("stale", "", "", nil)
	s.shell.HandleAgentUpdate(tui2.AgentUpdate{ID: "agent-old", Kind: "subagent", Status: "working"})
	if n := len(s.shell.AgentSnapshotSync()); n != 1 {
		t.Fatalf("precondition: one tracked agent, got %d", n)
	}
	var opts tui2.Options
	s.wireSeatHostOptions(&opts, seatHostDeps{summaries: lifecycleSummaries})
	if err := opts.OnSessionDelete(ses.ID); err != nil {
		t.Fatal(err)
	}
	cur := s.backend.Session()
	if cur == nil || cur.ID == ses.ID || cur.ID == "" {
		t.Fatalf("deleting the active session must activate a new one, got %+v", cur)
	}
	if list := opts.TaskProvider(); len(list) != 0 {
		t.Fatalf("/tasks after the replacement must be empty, got %d task(s) starting with %q", len(list), list[0].Subject)
	}
	if n := len(s.shell.AgentSnapshotSync()); n != 0 {
		t.Fatalf("the agents panel must be rebuilt for the replacement, got %d agent(s)", n)
	}
	snapshotOpenTUITaskBoard(s.backend, s.taskMgr, s.spec.Workspace)
	if c, ip, p, _ := task.BoardStats(s.backend.Session().TasksJSON); c+ip+p != 0 {
		t.Fatalf("the deleted session's task %s must not be written into the replacement (completed=%d in_progress=%d pending=%d)", stale.ID, c, ip, p)
	}
}

// ---- G2: /branch in a seat leaves the process IM/LAN globals alone ----

// The seat's /branch used to hand the process IM manager and LAN hub to
// openTUIBranchSession while every other seat activation passed nil: the
// branch re-pointed the PROCESS IM active session at the seat's branch (and
// would migrate the workspace's binding ownership to it) and re-pointed LAN
// persistence to the branch's directory. The seat rebinds its own bridge.
func TestSeatLifecycleBranchLeavesProcessIMAndLANAlone(t *testing.T) {
	s, ses := newWiringTestSeat(t)
	// The branch needs a transcript: activate the stored copy.
	loaded, err := s.store.Load(ses.ID)
	if err != nil || loaded == nil {
		t.Fatalf("load session: %v", err)
	}
	activateTUISession(s.ag, s.backend, s.store, loaded, nil, nil, s.cfg, s.subMgr, nil)
	// The home shell's bindings: the process IM active session and the LAN
	// hub's session, both on the home session.
	const home = "home-sess"
	imMgr := im.NewManager()
	imMgr.BindSession(im.SessionBinding{SessionID: home, Workspace: s.spec.Workspace})
	base := filepath.Join(config.ConfigDir(), "lanchat")
	hub := lanchat.NewHub("node-home", "tui", "http://127.0.0.1:1", "", lanchat.NewStore(base), lanchat.WorkspaceMeta{})
	t.Cleanup(hub.Close)
	hub.SetSessionID(base, home)
	if _, err := os.Stat(filepath.Join(base, "sessions", home)); err != nil {
		t.Fatalf("precondition: the hub persists under the home session: %v", err)
	}
	s.host.deps.imMgr, s.host.deps.lanchat = imMgr, hub
	var opts tui2.Options
	s.wireSeatHostOptions(&opts, seatHostDeps{summaries: lifecycleSummaries})

	res, err := opts.OnSessionBranch(0, false)
	if err != nil {
		t.Fatalf("branch: %v", err)
	}
	if res.Summary.ID == "" || res.Summary.ID == ses.ID {
		t.Fatalf("the branch must be a new session, got %+v", res.Summary)
	}
	if cur := s.backend.Session(); cur == nil || cur.ID != res.Summary.ID {
		t.Fatalf("the seat must run the branch, got %+v", cur)
	}
	if got := imMgr.CurrentSessionID(); got != home {
		t.Fatalf("a seat /branch must not move the process IM active session: %q, want %q", got, home)
	}
	if _, err := os.Stat(filepath.Join(base, "sessions", res.Summary.ID)); !os.IsNotExist(err) {
		t.Fatalf("a seat /branch must not re-point LAN persistence to the branch dir (stat err = %v)", err)
	}
}

// ---- G12: a seat activation is not the process's ----

// The persistent-teams prompt surface filters by the process-level owner
// session that the HOME activation binds; a seat activation used to move it,
// so home's next prompt rebuild listed the seat's teams. The home form
// (activateTUIHomeSession) still binds - home behaviour is unchanged.
func TestSeatLifecycleActivationKeepsTheProcessOwnerSession(t *testing.T) {
	newWiringTestSeat(t) // HOME and the config dir
	manifest := func(sessionID, teamID, name string) {
		t.Helper()
		dir := filepath.Join(config.ConfigDir(), "swarm", "teams", sessionID, teamID)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(map[string]any{
			"teamID": teamID, "name": name, "leaderID": "leader-1",
			"createdAt": time.Now().UTC().Format(time.RFC3339), "updatedAt": time.Now().UTC().Format(time.RFC3339),
			"teammates": []map[string]any{{"id": "tm-1", "name": "alice", "role": "reviewer"}},
		})
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	manifest("home-sess", "team-home", "Home team")
	manifest("seat-sess", "team-seat", "Seat team")
	t.Cleanup(func() { swarm.SetProcessOwnerSession("") })
	swarm.SetProcessOwnerSession("home-sess")

	ag := agent.NewAgent(nil, toolpkg.NewRegistry(), "", 0)
	seatSes := session.NewSession("v1", "e1", "m1")
	seatSes.ID = "seat-sess"
	activateTUISession(ag, nil, nil, seatSes, nil, nil, &config.Config{}, nil, nil)
	if teams := swarm.SummarizePersistedTeams(); len(teams) != 1 || teams[0].Name != "Home team" {
		t.Fatalf("a seat activation must not move the process owner session, surface = %+v", teams)
	}
	// The home form binds, exactly as before (TestActivateTUISessionBindsTheSwarmProcessOwnerSession).
	activateTUIHomeSession(ag, nil, nil, seatSes, nil, nil, &config.Config{}, nil, nil)
	if teams := swarm.SummarizePersistedTeams(); len(teams) != 1 || teams[0].Name != "Seat team" {
		t.Fatalf("the home activation must bind the owner session, surface = %+v", teams)
	}
}

// Only the home activation maintains the WebUI port file. Each seat
// activation used to write ~/.ggcode/run/<seatSession>.json carrying the HOME
// workspace and flip the tracked session, so removeTUI2PortFile removed the
// seat's file and left home's stale behind.
func TestSeatLifecycleActivationWritesNoPortFile(t *testing.T) {
	s, _ := newWiringTestSeat(t)
	tui2RunfileState.Lock()
	tui2RunfileState.addr, tui2RunfileState.token, tui2RunfileState.mode = "", "", ""
	tui2RunfileState.workspace, tui2RunfileState.sessionID = "", ""
	tui2RunfileState.Unlock()
	t.Cleanup(func() {
		removeTUI2PortFile()
		tui2RunfileState.Lock()
		tui2RunfileState.addr, tui2RunfileState.token, tui2RunfileState.mode = "", "", ""
		tui2RunfileState.workspace, tui2RunfileState.sessionID = "", ""
		tui2RunfileState.Unlock()
	})
	setTUI2WebUIRunfile("127.0.0.1:1234", "tok", "supervised", "/home/ws")
	writeTUI2PortFile("home-sess")

	seatSes := session.NewSession("v1", "e1", "m1")
	seatSes.ID = "seat-sess"
	activateTUISession(s.ag, s.backend, s.store, seatSes, nil, nil, s.cfg, s.subMgr, nil)
	if _, err := runfile.Read("seat-sess"); err == nil {
		t.Fatal("a seat activation must not write a port file")
	}
	pf, err := runfile.Read("home-sess")
	if err != nil || pf.SessionID != "home-sess" {
		t.Fatalf("home's port file must stay: %+v %v", pf, err)
	}
	// The tracked session is still home's: cleanup removes home's file, and
	// leaves no seat file behind.
	removeTUI2PortFile()
	if _, err := runfile.Read("home-sess"); err == nil {
		t.Fatal("home's port file must be removed on cleanup")
	}
	if _, err := runfile.Read("seat-sess"); err == nil {
		t.Fatal("no seat port file may be left behind")
	}
}
