package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/task"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/tunnel"
	"github.com/topcheer/ggcode/internal/version"
	"github.com/topcheer/go-opentui/opentui"
)

// A seat's panel must drive the seat's own runtime: the host callbacks a
// seat hands its shell are the home shell's (tui2_host_hooks.go) over the
// seat's store, backend and managers. Before the audit they were unset and
// /tasks, /cron, /tag, /pin, /mcp, /commit ... answered "unavailable in this
// session" while the seat's model used task_*, cron_* and the MCP tools.
func newWiringTestSeat(t *testing.T) (*peerSeat, *session.Session) {
	t.Helper()
	home := writeTestHome(t)
	t.Setenv("HOME", home)
	t.Setenv("GGCODE_CONFIG", filepath.Join(home, ".ggcode", "ggcode.yaml"))
	cfg := config.DefaultConfig()
	cfg.Vendor, cfg.Endpoint, cfg.Model = "adhoc", "adhoc", "test-model"
	wd := t.TempDir()
	policy := agentruntime.BuildInteractivePermissionPolicy(cfg, wd, false)
	registry := toolpkg.NewRegistry()
	ag := agent.NewAgent(nil, registry, "system", 10)
	backend := tui2.NewAgentBackend(ag, policy)
	store, err := session.NewJSONLStore(filepath.Join(home, ".ggcode", "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	ses := newOpenTUISession(cfg, wd)
	if err := store.Save(ses); err != nil {
		t.Fatal(err)
	}
	// A session with a user turn is persist-eligible: tags and pins append
	// meta to its transcript (an empty session is never persisted).
	if err := store.AppendMessageToDisk(ses, provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hello"}}}); err != nil {
		t.Fatal(err)
	}
	activateTUISession(ag, backend, store, ses, nil, nil, cfg, subagent.NewManager(cfg.SubAgents), nil)
	host := &peerHost{
		cfgFile: filepath.Join(home, ".ggcode", "ggcode.yaml"),
		fleet:   newTestFleet(t, wd),
		deps:    tui2RuntimeDeps{imMgr: im.NewManager()},
	}
	s := &peerSeat{
		host: host, spec: peers.AgentSpec{Name: "worker", Role: "main", Workspace: wd}, cfg: cfg, ag: ag, store: store,
		locks:   newTUI2SessionLocks(filepath.Join(home, ".ggcode", "sessions"), nil),
		backend: backend, taskMgr: task.NewManager(),
		cron:   agentruntime.NewSessionCronScheduler(ses.ID, wd, nil),
		subMgr: subagent.NewManager(cfg.SubAgents),
	}
	sim := newCmdSim(t, 80, 24)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	s.shell = tui2.New(tui2.Options{App: app, SessionName: "wiring", Backend: backend, OnSubmit: func(string) {}})
	startTUI2App(t, app)
	return s, ses
}

func TestWireSeatHostOptionsDrivesTheSeatsOwnRuntime(t *testing.T) {
	s, ses := newWiringTestSeat(t)
	var opts tui2.Options
	summaries := func(activeID, activeTitle string) []tui2.SessionSummary {
		return []tui2.SessionSummary{{ID: activeID, Title: activeTitle}}
	}
	s.wireSeatHostOptions(&opts, seatHostDeps{summaries: summaries})
	for name, set := range map[string]bool{
		"OnSessionTags": opts.OnSessionTags != nil, "OnSessionPin": opts.OnSessionPin != nil,
		"OnSessionBranch": opts.OnSessionBranch != nil, "OnSessionBranches": opts.OnSessionBranches != nil,
		"OnSessionDelete": opts.OnSessionDelete != nil, "OnTurnComplete": opts.OnTurnComplete != nil,
		"TaskProvider": opts.TaskProvider != nil, "OnTaskStatus": opts.OnTaskStatus != nil,
		"CronProvider": opts.CronProvider != nil, "OnCronAction": opts.OnCronAction != nil,
		"OnCronCreate": opts.OnCronCreate != nil, "OnCronUpdate": opts.OnCronUpdate != nil, "OnCronValidate": opts.OnCronValidate != nil,
		"MCPProvider": opts.MCPProvider != nil, "OnMCPAction": opts.OnMCPAction != nil, "MCPConfigProvider": opts.MCPConfigProvider != nil,
		"OnMCPSave": opts.OnMCPSave != nil, "OnMCPOAuthLogin": opts.OnMCPOAuthLogin != nil, "OnMCPOAuthReset": opts.OnMCPOAuthReset != nil,
		"OnMCPDelete": opts.OnMCPDelete != nil, "MCPOAuthProvider": opts.MCPOAuthProvider != nil,
		"CustomCommands": opts.CustomCommands != nil, "OnInitProject": opts.OnInitProject != nil,
		"OnCommitPrompt": opts.OnCommitPrompt != nil, "OnReviewPrompt": opts.OnReviewPrompt != nil,
		"OnReflect": opts.OnReflect != nil, "OnBugReport": opts.OnBugReport != nil, "OnGuidance": opts.OnGuidance != nil,
		"PluginProvider": opts.PluginProvider != nil, "OnLanChatReport": opts.OnLanChatReport != nil,
		"OnVendorLogin": opts.OnVendorLogin != nil, "OnVendorLogout": opts.OnVendorLogout != nil, "OnOpenURL": opts.OnOpenURL != nil,
		"OnTmuxCommand": opts.OnTmuxCommand != nil,
	} {
		if !set {
			t.Errorf("%s must be wired on a seat", name)
		}
	}
	// The task panel lists and updates the seat's own board.
	tk := s.taskMgr.Create("ship it", "do the thing", "", nil)
	list := opts.TaskProvider()
	if len(list) != 1 || list[0].ID != tk.ID {
		t.Fatalf("TaskProvider must read the seat's board, got %+v", list)
	}
	if err := opts.OnTaskStatus(tk.ID, "completed"); err != nil {
		t.Fatalf("OnTaskStatus: %v", err)
	}
	if got := s.taskMgr.List()[0].Status; got != task.StatusCompleted {
		t.Fatalf("OnTaskStatus must update the seat's board, got %s", got)
	}
	// The cron panel creates, lists and pauses jobs on the seat's scheduler.
	if _, err := opts.OnCronValidate("every day soon"); err == nil {
		t.Fatal("an invalid schedule must be refused")
	}
	if next, err := opts.OnCronValidate("0 9 * * *"); err != nil || next == "" {
		t.Fatalf("a valid schedule must report its next fire: %q %v", next, err)
	}
	if err := opts.OnCronCreate("0 9 * * *", "daily", true, false); err != nil {
		t.Fatal(err)
	}
	jobs := opts.CronProvider()
	if len(jobs) != 1 {
		t.Fatalf("CronProvider must list the seat's jobs, got %+v", jobs)
	}
	id := jobs[0].ID
	if err := opts.OnCronAction("pause", id); err != nil {
		t.Fatal(err)
	}
	if !opts.CronProvider()[0].Paused {
		t.Fatal("pause must reach the seat's scheduler")
	}
	// Tags and pins persist through the seat's store.
	tags, err := opts.OnSessionTags(ses.ID, []string{"review"}, nil)
	if err != nil || len(tags) != 1 || tags[0] != "review" {
		t.Fatalf("OnSessionTags: %v %v", tags, err)
	}
	if err := opts.OnSessionPin(ses.ID, true); err != nil {
		t.Fatal(err)
	}
	if loaded, _ := s.store.Load(ses.ID); loaded == nil || !loaded.Pinned {
		t.Fatalf("OnSessionPin must persist the pin: %+v", loaded)
	}
	// MCP providers are live even without a manager (the panel must not
	// answer "unavailable"); /bug describes the seat's session.
	// The providers answer without a manager too (the panel's "unavailable"
	// guard is on the hook, never on a nil manager's empty list).
	opts.MCPProvider()
	opts.MCPConfigProvider()
	opts.MCPOAuthProvider("x")
	if report := opts.OnBugReport(); !strings.Contains(report, "Session: "+ses.ID) || !strings.Contains(report, version.Display()) {
		t.Fatalf("OnBugReport must describe the seat's session: %q", report)
	}
	if opts.OnLanChatReport() == "" {
		t.Fatal("OnLanChatReport must answer")
	}
	if _, err := opts.OnVendorLogin("openai", nil); err == nil {
		t.Fatal("a key vendor takes no login")
	}
	if _, err := opts.OnInitProject(); err != nil {
		t.Fatalf("OnInitProject: %v", err)
	}
	if _, err := opts.OnReflect(); err != nil {
		t.Fatalf("OnReflect: %v", err)
	}
	if out := opts.OnGuidance(""); !strings.Contains(out, "Guidance stats") {
		t.Fatalf("OnGuidance: %q", out)
	}
	// A turn's end refreshes the seat's session list (title/preview) like
	// the home sidebar does.
	opts.OnTurnComplete()
	// Deleting a session that is not the active one keeps the seat where it
	// is and reloads the list.
	other := newOpenTUISession(s.cfg, s.spec.Workspace)
	if err := s.store.Save(other); err != nil {
		t.Fatal(err)
	}
	if err := opts.OnSessionDelete(other.ID); err != nil {
		t.Fatal(err)
	}
	if loaded, _ := s.store.Load(other.ID); loaded != nil {
		t.Fatal("OnSessionDelete must delete through the store")
	}
	if cur := s.backend.Session(); cur == nil || cur.ID != ses.ID {
		t.Fatal("deleting another session must not switch the seat")
	}
	// Deleting the active session starts and activates a fresh one (lock,
	// roster, IM binding), as /new does.
	if err := opts.OnSessionDelete(ses.ID); err != nil {
		t.Fatal(err)
	}
	cur := s.backend.Session()
	if cur == nil || cur.ID == ses.ID || cur.ID == "" {
		t.Fatalf("deleting the active session must activate a new one, got %+v", cur)
	}
	if loaded, _ := s.store.Load(cur.ID); loaded == nil {
		t.Fatal("the replacement session must be saved")
	}
	if loaded, _ := s.store.Load(ses.ID); loaded != nil {
		t.Fatal("the deleted active session must be gone")
	}
}

func TestWireSeatToolsConnectsTheHostDependentTools(t *testing.T) {
	s, ses := newWiringTestSeat(t)
	registry := toolpkg.NewRegistry()
	_ = registry.Register(toolpkg.IMTool{})
	_ = registry.Register(toolpkg.RuntimeTool{})
	_ = registry.Register(toolpkg.MobileFileTool{})
	policy := agentruntime.BuildInteractivePermissionPolicy(s.cfg, s.spec.Workspace, false)
	s.wireSeatTools(registry, policy, nil)
	imTool, ok := registry.Get("im")
	if !ok {
		t.Fatal("im tool missing")
	}
	imT, ok := imTool.(toolpkg.IMTool)
	if !ok || imT.Manager == nil {
		t.Fatal("the im tool must carry the process's IM manager")
	}
	rt, ok := registry.Get("runtime")
	if !ok {
		t.Fatal("runtime tool missing")
	}
	rtT, ok := rt.(toolpkg.RuntimeTool)
	if !ok || rtT.Provider == nil {
		t.Fatal("the runtime tool must carry the seat's status provider")
	}
	if got := rtT.Provider.RuntimeSessionID(); got != ses.ID {
		t.Fatalf("runtime tool must report the seat's session, got %q", got)
	}
	if rtT.Provider.RuntimeVendor() != s.cfg.Vendor {
		t.Fatalf("runtime tool must report the seat's vendor, got %q", rtT.Provider.RuntimeVendor())
	}
	if info := s.seatMobileInfo(); info.Connected {
		t.Fatal("no share is active in the test")
	}
	mft, ok := registry.Get(toolpkg.MobileFileTool{}.Name())
	if !ok {
		t.Fatal("send_file_to_mobile missing")
	}
	mftT, ok := mft.(toolpkg.MobileFileTool)
	if !ok || mftT.Sender == nil {
		t.Fatal("send_file_to_mobile must carry the fleet's broker sender")
	}
	if s.seatEtunnelInfo().Active {
		t.Fatal("no etunnel is active in the test")
	}
}

// `restart` is a process capability, not a home privilege (owner: in Room
// mode home is just the seat bound to the launching workspace): with a
// process restart the seat's registry carries the same requester as the home
// agent - watching the seat's own turn, naming the seat in the Room notice -
// and the exec fires once that turn is idle. Without one the tool stays hidden.
func TestWireSeatToolsGivesTheSeatTheProcessRestart(t *testing.T) {
	s, _ := newWiringTestSeat(t)
	registry := toolpkg.NewRegistry()
	_ = registry.Register(&toolpkg.RestartTool{})
	policy := agentruntime.BuildInteractivePermissionPolicy(s.cfg, s.spec.Workspace, false)

	s.wireSeatTools(registry, policy, &fakeRestartShell{})
	rt, ok := registry.Get("restart")
	if !ok {
		t.Fatal("restart tool missing")
	}
	rtt, ok := rt.(*toolpkg.RestartTool)
	if !ok || rtt.Available() {
		t.Fatal("without a process restart the seat's restart tool must stay hidden")
	}

	fired := make(chan struct{}, 1)
	s.host.deps.restartNow = func(bool) {
		select {
		case fired <- struct{}{}:
		default:
		}
	}
	s.wireSeatTools(registry, policy, &fakeRestartShell{})
	rt, _ = registry.Get("restart")
	rtt, ok = rt.(*toolpkg.RestartTool)
	if !ok || !rtt.Available() {
		t.Fatal("with a process restart the seat's restart tool must be available")
	}
	rq, ok := rtt.Requester.(*tui2RestartRequester)
	if !ok {
		t.Fatalf("requester type %T", rtt.Requester)
	}
	if rq.name != s.spec.Name {
		t.Fatalf("the Room notice must name the requesting seat, got %q want %q", rq.name, s.spec.Name)
	}
	rq.poll = time.Millisecond
	rq.RequestRestart("binary updated to fix #123", false)
	select {
	case <-fired:
	case <-time.After(3 * time.Second):
		t.Fatal("the seat's idle turn must fire the process restart")
	}
}

// /nick in a seat changes the seat's own LAN identity through the seat's
// wiring, never the process identity; the Room host has none of its own.
func TestWireSeatHostOptionsLetsTheSeatChangeItsOwnLANIdentity(t *testing.T) {
	s, _ := newWiringTestSeat(t)
	hub := lanchat.NewHub("node-me", "tui", "http://node-me", "test-key", lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(hub.Close)
	hub.SetHomeAgentName("home")
	hub.SetFleetRoster([]lanchat.AgentInfo{{Name: "worker", Role: "main"}})
	s.host.deps.lanchat = hub
	procNick, procRole := hub.HumanNick(), hub.Role()
	var opts tui2.Options
	s.wireSeatHostOptions(&opts, seatHostDeps{})
	if opts.OnNickChange == nil {
		t.Fatal("a seat must be able to change its own LAN identity")
	}
	out, err := opts.OnNickChange("")
	if err != nil || !strings.Contains(out, "Current: worker (role: main") {
		t.Fatalf("current: %q %v", out, err)
	}
	out, err = opts.OnNickChange("boss@reviewer")
	if err != nil || !strings.Contains(out, "Set: boss (role: reviewer") {
		t.Fatalf("set: %q %v", out, err)
	}
	if id, ok := hub.SeatIdentityOf("worker"); !ok || id.Nick != "boss" || id.Role != "reviewer" {
		t.Fatalf("the seat's identity: %+v %v", id, ok)
	}
	if hub.HumanNick() != procNick || hub.Role() != procRole {
		t.Fatalf("the process identity must not move for a seat: %q %q", hub.HumanNick(), hub.Role())
	}
	s.spec = peers.AgentSpec{Name: "room", Role: peers.RoleRoom}
	var roomOpts tui2.Options
	s.wireSeatHostOptions(&roomOpts, seatHostDeps{})
	if roomOpts.OnNickChange != nil {
		t.Fatal("the Room host has no identity of its own to change")
	}
}

// A seat's LAN identity is restored from the nick/role/team the session
// persisted under the lanchat base dir (what a standalone instance in that
// session restores) - until this every seat of a Room showed the Room's
// placeholder and the process team (owner report 2027-01-01: 30 old sessions
// lost their identities) - and from then on it is the SEAT's: the seat's
// /nick persists into that session's directory and seat-keyed, so a restart
// keeps it under whatever session the seat resumes (owner ruling 2027-01-02;
// before, the seat followed the session's files on every activation and a
// session switch dropped it to its default).
func TestSeatRestoresItsLanIdentityFromItsSession(t *testing.T) {
	s, ses := newWiringTestSeat(t)
	hub := lanchat.NewHub("node-me", "tui", "http://node-me", "test-key", lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(hub.Close)
	hub.SetHomeAgentName("home")
	s.spec = peers.AgentSpec{Name: "worker", Role: "main", Workspace: "/Volumes/new/ggai/ggcode"}
	hub.SetFleetRoster([]lanchat.AgentInfo{{Name: "home", Role: "main"}, {Name: "worker", Role: "main", Workspace: "/Volumes/new/ggai/ggcode"}})
	s.host.deps.lanchat = hub
	base := t.TempDir()
	s.identityDir = func() string { return base }
	dir := filepath.Join(base, "sessions", ses.ID)
	write := func(file, value string) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if id, ok := hub.SeatIdentityOf("worker"); !ok || id.Team != "ggcode" || id.Nick != "worker" {
		t.Fatalf("before the restore the seat is on its default: %+v %v", id, ok)
	}
	write("lanchat-nick", "alice_dev\n")
	write("lanchat-role", "dev")
	write("lanchat-team", "platform")
	write("lanchat-team-explicit", "1")
	s.restoreLANIdentity()
	if id, ok := hub.SeatIdentityOf("worker"); !ok || id != (lanchat.SeatIdentity{Nick: "alice", Role: "dev", Team: "platform"}) {
		t.Fatalf("the seat build restores the session's identity: %+v %v", id, ok)
	}

	// A later activation keeps the seat's identity even when the session's
	// files were rewritten by someone else (a standalone instance of that
	// session): the identity is the seat's now, not the session's.
	write("lanchat-nick", "bob_qa")
	write("lanchat-role", "qa")
	s.afterSeatActivate(ses)
	if id, _ := hub.SeatIdentityOf("worker"); id != (lanchat.SeatIdentity{Nick: "alice", Role: "dev", Team: "platform"}) {
		t.Fatalf("afterSeatActivate keeps the seat's identity: %+v", id)
	}

	// The seat's /nick persists into its session directory.
	var opts tui2.Options
	s.wireSeatHostOptions(&opts, seatHostDeps{})
	if _, err := opts.OnNickChange("carol@ops"); err != nil {
		t.Fatal(err)
	}
	if got, _ := lanchat.LoadNick(dir); got != "carol_ops" {
		t.Fatalf("persisted composite = %q", got)
	}
	if got, _ := lanchat.LoadTeam(dir); got != "platform" || !lanchat.LoadTeamExplicit(dir) {
		t.Fatalf("persisted team = %q", got)
	}
	// The set is the seat's: a fresh hub (a restart) reads it back under
	// another session id - the roster keeps the session the seat was built
	// with, and a held one forces a fresh one at the restart.
	fresh := lanchat.NewHub("node-me", "tui", "http://node-me", "test-key", lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(fresh.Close)
	fresh.SetHomeAgentName("home")
	fresh.SetFleetRoster([]lanchat.AgentInfo{{Name: "home", Role: "main"}, {Name: "worker", Role: "main", Workspace: "/Volumes/new/ggai/ggcode"}})
	if id, ok := fresh.RestoreSeatIdentity("worker", base, "another-session", "/Volumes/new/ggai/ggcode", "main"); !ok || id != (lanchat.SeatIdentity{Nick: "carol", Role: "ops", Team: "platform"}) {
		t.Fatalf("a restart under another session id keeps the identity: %+v %v", id, ok)
	}

	// The home agent (the process identity) and the Room host never restore
	// a seat identity.
	s.spec = peers.AgentSpec{Name: "home", Role: "main", Home: true}
	s.restoreLANIdentity()
	if _, ok := hub.SeatIdentityOf("home"); ok {
		t.Fatal("the home agent must not take a seat identity")
	}
}

// D4 on a seat: the seat hands wireOpenTUIRuntime the host's share-broker
// getter, so the sub-agent/teammate mirror installed on its own manager
// reaches the phone. Before the fix the seat's deps literal had no
// shareBroker, the projection's broker() was nil and every callback returned
// before pushing - a seat's sub-agents never showed on the phone while the
// home's did (tui2-tool-wiring audit, P3). The real seat is built through
// buildPeerSeat and driven through the manager's own notify path to a
// recording phone on the host's online broker.
func TestWireSeatRuntimeDepsCarryTheHostsShareBroker(t *testing.T) {
	lh := newLifecycleHost(t)
	online := tunnel.NewBroker(nil)
	t.Cleanup(online.Stop)
	phone := &recordingPhoneTransport{}
	online.SetP2PTransport(phone)
	lh.host.deps.shareBroker = func() *tunnel.Broker { return online }
	seat := lh.buildSeat(t, "")
	if lh.host.tunnelBroker() != online {
		t.Fatal("the host must resolve the wired share broker")
	}
	seat.subMgr.NotifyToolCall("sa-1", "tc-1", "read_file", "Read File", `{"path":"a.go"}`, "")
	msgs := phoneFramesOfType(waitPhoneFrameType(t, phone, tunnel.EventSubagentToolCall), tunnel.EventSubagentToolCall)
	if len(msgs) != 1 {
		t.Fatalf("one tool call must reach the phone once, got %d %s frames", len(msgs), tunnel.EventSubagentToolCall)
	}
	var call tunnel.SubagentToolCallData
	if err := json.Unmarshal(msgs[0].Data, &call); err != nil {
		t.Fatal(err)
	}
	if call.AgentID != "sa-1" || call.ToolID != "tc-1" || call.ToolName != "read_file" {
		t.Fatalf("the phone's tool call = %+v", call)
	}
}
