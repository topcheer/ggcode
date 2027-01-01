package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/runfile"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/subagent"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/webui"
)

func TestOpenTUIMCPConversionAndActionHelpers(t *testing.T) {
	if got := openTUIMCPInfos(nil); got != nil {
		t.Fatalf("nil MCP manager should yield nil infos, got %+v", got)
	}
	if err := openTUIMCPAction(nil, "/tmp", "reconnect", "x"); err == nil {
		t.Fatal("expected error for nil MCP manager")
	}
	if err := openTUIMCPAction(nil, "/tmp", "bogus", "x"); err == nil {
		t.Fatal("expected error for unknown action")
	}
}

func TestOpenTUIIMInfosFromConfigAndActionValidation(t *testing.T) {
	cfg := &config.Config{}
	cfg.IM.Adapters = map[string]config.IMAdapterConfig{
		"telegram": {Enabled: true, Platform: "telegram"},
		"slack":    {Enabled: false, Platform: "slack"},
	}
	infos := openTUIIMInfos(cfg, nil, "", "")
	if len(infos) != 2 {
		t.Fatalf("IM infos = %+v", infos)
	}
	if infos[0].Name != "slack" || infos[0].Enabled || !infos[0].Disabled {
		t.Fatalf("slack info = %+v", infos[0])
	}
	if infos[1].Name != "telegram" || !infos[1].Enabled || infos[1].Disabled || infos[1].Platform != "telegram" {
		t.Fatalf("telegram info = %+v", infos[1])
	}
	if _, err := openTUIIMAction(cfg, nil, "bogus", "telegram", "/tmp"); err == nil {
		t.Fatal("expected error for unknown IM action")
	}
	if _, err := openTUIIMAction(cfg, nil, "mute", "telegram", "/tmp"); err == nil {
		t.Fatal("expected error for mute without IM runtime")
	}
}

func newTestIMManager(t *testing.T) *im.Manager {
	t.Helper()
	store, err := im.NewJSONFileBindingStore(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	mgr := im.NewManager()
	if err := mgr.SetBindingStore(store); err != nil {
		t.Fatal(err)
	}
	return mgr
}

// A session switch must point the IM runtime at the new session and start the
// adapters already bound to that workspace. Before this wiring every adapter
// stayed offline because StartUnstartedOwnedAdapters had no owner and no
// onRestart callback.
func TestBindOpenTUIIMSessionStartsOwnedAdapters(t *testing.T) {
	mgr := newTestIMManager(t)
	if err := mgr.BindAdapterToWorkspace("dummy", "/tmp/ws"); err != nil {
		t.Fatal(err)
	}
	started := map[string]bool{}
	mgr.SetOnRestart(func(name string) error {
		started[name] = true
		return nil
	})
	cfg := &config.Config{}
	cfg.IM.Adapters = map[string]config.IMAdapterConfig{
		"dummy": {Enabled: true, Platform: "dummy"},
	}

	bindOpenTUIIMSession(mgr, cfg, "session-1", "/tmp/ws")

	if !started["dummy"] {
		t.Fatal("binding the session did not start the workspace-owned adapter")
	}
}

// Enabling a disabled runtime binding must call EnableBinding (which starts
// the adapter through onRestart), not just flip the config flag.
func TestOpenTUIIMActionEnableStartsDisabledBinding(t *testing.T) {
	mgr := newTestIMManager(t)
	mgr.BindSession(im.SessionBinding{SessionID: "session-1", Workspace: "/tmp/ws"})
	if err := mgr.BindAdapterToWorkspace("dummy", "/tmp/ws"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.DisableBinding("dummy"); err != nil {
		t.Fatal(err)
	}
	started := map[string]bool{}
	mgr.SetOnRestart(func(name string) error {
		started[name] = true
		return nil
	})
	cfg := &config.Config{FirstRun: true, FilePath: filepath.Join(t.TempDir(), "config.yaml")}
	cfg.IM.Adapters = map[string]config.IMAdapterConfig{
		"dummy": {Enabled: false, Platform: "dummy"},
	}

	if _, err := openTUIIMAction(cfg, mgr, "toggle", "dummy", "/tmp/ws"); err != nil {
		t.Fatalf("toggle: %v", err)
	}
	if !started["dummy"] {
		t.Fatal("enabling a disabled binding did not start the adapter")
	}
	if !cfg.IM.Adapters["dummy"].Enabled {
		t.Fatal("adapter config was not enabled")
	}
}

func TestNewOpenTUITunnelHostUsesRuntimeHost(t *testing.T) {
	runtimeHost := agentruntime.NewTunnelHost()
	core := &agentruntime.InteractiveRuntimeCore{Tunnel: runtimeHost}
	if got := newOpenTUITunnelHost(core); got != runtimeHost {
		t.Fatal("tui2 must reuse the runtime-owned tunnel host")
	}
	fallback := newOpenTUITunnelHost(nil)
	if fallback == nil || fallback.ProjectionBroker() == nil {
		t.Fatal("fallback tunnel host has no projection broker; mobile pushes would be dropped")
	}
}

func TestBindOpenTUITunnelSessionRecordsStreamEvents(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	host := agentruntime.NewTunnelHost()
	ses := &session.Session{ID: "sess-tui2-mobile-push"}
	bindOpenTUITunnelSession(host, ses, nil, nil, nil, "")
	host.PushStreamEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "hello mobile"})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if events := host.TunnelEvents(); len(events) > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("stream event was not recorded for mobile replay")
}

func TestRegisterOpenTUILanChatTool(t *testing.T) {
	hub := lanchat.NewHub("node-a", "tui", "http://127.0.0.1:1", "", lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{Workspace: "/tmp/ws"})
	registry := toolpkg.NewRegistry()
	registerOpenTUILanChatTool(registry, hub, &config.Config{})
	if _, ok := registry.Get("lanchat"); !ok {
		t.Fatal("lanchat tool was not registered for the tui2 agent")
	}
	// Idempotent and nil-safe.
	registerOpenTUILanChatTool(registry, hub, nil)
	registerOpenTUILanChatTool(nil, hub, nil)
	registerOpenTUILanChatTool(registry, nil, nil)
}

func TestActivateTUISessionRestoresLanChatIdentity(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	base := filepath.Join(config.ConfigDir(), "lanchat")
	first := lanchat.NewHub("node-a", "tui", "http://127.0.0.1:1", "", lanchat.NewStore(base), lanchat.WorkspaceMeta{})
	first.SetSessionID(base, "sess-1")
	if err := first.SetNickRoleTeam("alice", "dev", "team"); err != nil {
		t.Fatalf("set identity: %v", err)
	}

	// Simulate a restart: a new hub over the same on-disk store must restore
	// the persisted nick/role/team when the session is activated.
	second := lanchat.NewHub("node-a", "tui", "http://127.0.0.1:1", "", lanchat.NewStore(base), lanchat.WorkspaceMeta{})
	ag := agent.NewAgent(nil, toolpkg.NewRegistry(), "", 0)
	ses := session.NewSession("vendor", "endpoint", "model")
	ses.ID = "sess-1"
	activateTUISession(ag, nil, nil, ses, nil, second, &config.Config{}, nil, nil)
	if second.HumanNick() != "alice_dev" || second.Role() != "dev" || second.Team() != "team" {
		t.Fatalf("identity = %q/%q/%q, want alice_dev/dev/team", second.HumanNick(), second.Role(), second.Team())
	}
}

// Workstream 5a: child usage must land in both ledgers exactly once - the
// session backend for accounting and the parent budget for winding down.
func TestOpenTUIRecordDelegatedUsageRollsIntoParentBudget(t *testing.T) {
	ag := agent.NewAgent(nil, toolpkg.NewRegistry(), "", 0)
	backend := tui2.NewAgentBackend(ag, nil)
	openTUIRecordDelegatedUsage(backend, ag, provider.TokenUsage{InputTokens: 120, OutputTokens: 30}, "subagent")
	if got := ag.DelegatedTokenUsage(); got != 150 {
		t.Fatalf("delegated usage = %d, want 150", got)
	}
	if got := ag.SessionTokenUsed(); got != 150 {
		t.Fatalf("session tokens = %d, want 150 (no double count)", got)
	}
	// Nil-safe: desktop/ACP may run without a backend or agent.
	openTUIRecordDelegatedUsage(nil, nil, provider.TokenUsage{InputTokens: 1, OutputTokens: 1}, "swarm")
}

// Workstream 5a: activating a session must scope the process-wide sub-agent
// manager to it, so a switch abandons the previous session's runs instead of
// leaving them listable/cancellable from the new one.
func TestActivateTUISessionScopesSubAgentManager(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	mgr := subagent.NewManager(config.SubAgentConfig{})
	defer mgr.Shutdown()
	mgr.SetSession("old-session")
	old := mgr.Spawn("worker", "old task", "old task", nil, context.Background())
	if subagent.IsSyntheticID(old) {
		t.Fatalf("seed spawn rejected: %s", old)
	}

	ag := agent.NewAgent(nil, toolpkg.NewRegistry(), "", 0)
	ses := session.NewSession("vendor", "endpoint", "model")
	ses.ID = "new-session"
	activateTUISession(ag, nil, nil, ses, nil, nil, &config.Config{}, mgr, nil)

	if got := mgr.SessionID(); got != "new-session" {
		t.Fatalf("manager session = %q, want new-session", got)
	}
	if _, ok := mgr.Get(old); ok {
		t.Fatal("old-session agent must not survive the session activation")
	}
}

func TestOpenTUIProjectMemoryNotice(t *testing.T) {
	empty := t.TempDir()
	if got := openTUIProjectMemoryNotice(empty); got != "" {
		t.Fatalf("empty workspace notice = %q, want empty", got)
	}
	withFile := t.TempDir()
	if err := os.WriteFile(filepath.Join(withFile, "main.go"), []byte("package main"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := openTUIProjectMemoryNotice(withFile); !strings.Contains(got, "/init") {
		t.Fatalf("project workspace notice = %q, want /init reminder", got)
	}
	withAgents := t.TempDir()
	if err := os.WriteFile(filepath.Join(withAgents, "AGENTS.md"), []byte("# rules"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(withAgents, "main.go"), []byte("package main"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := openTUIProjectMemoryNotice(withAgents); got != "" {
		t.Fatalf("existing AGENTS.md notice = %q, want empty", got)
	}
}

func TestTUI2PortFileFollowsActiveSession(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	tui2RunfileState.Lock()
	tui2RunfileState.addr, tui2RunfileState.token = "", ""
	tui2RunfileState.mode, tui2RunfileState.workspace, tui2RunfileState.sessionID = "", "", ""
	tui2RunfileState.Unlock()

	setTUI2WebUIRunfile("127.0.0.1:1234", "tok", "supervised", "/tmp/ws")
	writeTUI2PortFile("sess-1")
	pf, err := runfile.Read("sess-1")
	if err != nil {
		t.Fatalf("read port file: %v", err)
	}
	if pf.Addr != "127.0.0.1:1234" || pf.Token != "tok" || pf.SessionID != "sess-1" {
		t.Fatalf("port file = %+v", pf)
	}
	removeTUI2PortFile()
	if _, err := runfile.Read("sess-1"); err == nil {
		t.Fatal("port file still present after cleanup")
	}
}

func TestOpenTUISubagentHelpers(t *testing.T) {
	cfg := &config.Config{Vendor: "v", Endpoint: "e", Vendors: map[string]config.VendorConfig{
		"v": {Endpoints: map[string]config.EndpointConfig{"e": {Models: []string{"m1", "m2"}}}},
	}}
	if got := openTUIAvailableModels(cfg)(); len(got) != 2 || got[0] != "m1" {
		t.Fatalf("available models = %v", got)
	}
	if got := openTUIAvailableModels(nil)(); got != nil {
		t.Fatalf("nil config returned %v", got)
	}
	if got := openTUISpawnAgentModelResolver(nil)(); got != "" {
		t.Fatalf("nil agent model = %q", got)
	}
	feed := openTUISubagentCompletionFeed(subagent.NewManager(config.SubAgentConfig{}))
	if got := feed(); len(got) != 0 {
		t.Fatalf("empty manager returned completions: %v", got)
	}
}

func TestWireOpenTUIExternalToolsConnectsBuiltins(t *testing.T) {
	registry := toolpkg.NewRegistry()
	for _, tl := range []toolpkg.Tool{
		toolpkg.IMTool{},
		toolpkg.StartShareTool{},
		toolpkg.StopShareTool{},
		toolpkg.MobileFileTool{},
	} {
		if err := registry.Register(tl); err != nil {
			t.Fatal(err)
		}
	}
	hub := lanchat.NewHub("node-a", "tui", "http://127.0.0.1:1", "", lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{Workspace: "/tmp/ws"})
	wireOpenTUIExternalTools(registry, nil, tui2RuntimeDeps{imMgr: newTestIMManager(t), lanchat: hub}, &config.Config{}, nil)

	if toolVal, ok := registry.Get("im"); !ok {
		t.Fatal("im tool missing")
	} else if it, ok := toolVal.(toolpkg.IMTool); !ok || it.Manager == nil {
		t.Fatal("im tool manager was not wired")
	}
	if toolVal, ok := registry.Get(toolpkg.StartShareTool{}.Name()); !ok {
		t.Fatal("start_share tool missing")
	} else if st, ok := toolVal.(toolpkg.StartShareTool); !ok || st.Controller == nil {
		t.Fatal("start_share controller was not wired")
	}
	if toolVal, ok := registry.Get(toolpkg.StopShareTool{}.Name()); !ok {
		t.Fatal("stop_share tool missing")
	} else if st, ok := toolVal.(toolpkg.StopShareTool); !ok || st.Controller == nil {
		t.Fatal("stop_share controller was not wired")
	}
	if toolVal, ok := registry.Get(toolpkg.MobileFileTool{}.Name()); !ok {
		t.Fatal("send_file_to_mobile tool missing")
	} else if mft, ok := toolVal.(toolpkg.MobileFileTool); !ok || mft.Sender == nil {
		t.Fatal("send_file_to_mobile sender was not wired")
	}
	if _, ok := registry.Get("lanchat"); !ok {
		t.Fatal("lanchat tool missing")
	}
	// An unwired share tool is hidden from the model's tool list
	// (tool.AvailabilityChecker, tui2-tool-wiring audit P2), so the home -
	// wired here before the first call - must still advertise both.
	advertised := map[string]bool{}
	for _, d := range registry.ToDefinitions() {
		advertised[d.Name] = true
	}
	if !advertised["start_share"] || !advertised["stop_share"] {
		t.Fatalf("the home must advertise start_share and stop_share once wired, got %v", advertised)
	}
}

type fakeWebUIAgent struct{}

func (fakeWebUIAgent) Messages() []provider.Message { return nil }

type fakeWebUIShell struct{}

func (fakeWebUIShell) SubmitExternal(string) {}
func (fakeWebUIShell) SubmitExternalContent(string, string, []provider.ContentBlock) string {
	return ""
}
func (fakeWebUIShell) RequestSessionSwitch(string) error                          { return nil }
func (fakeWebUIShell) Restart()                                                   {}
func (fakeWebUIShell) BackendInfo() tui2.SessionInfo                              { return tui2.SessionInfo{WorkingDir: "/tmp"} }
func (fakeWebUIShell) Running() bool                                              { return false }
func (fakeWebUIShell) Workspace() string                                          { return "/tmp" }
func (fakeWebUIShell) ResolveApprovalByID(string, permission.Decision, bool) bool { return true }
func (fakeWebUIShell) PendingAskUser() (string, toolpkg.AskUserRequest, bool) {
	return "", toolpkg.AskUserRequest{}, false
}
func (fakeWebUIShell) ResolveAskUserRemote(string, toolpkg.AskUserResponse) bool { return false }
func (fakeWebUIShell) SetAgentEventSink(func(provider.StreamEvent))              {}
func (fakeWebUIShell) AgentSnapshotSync() []tui2.AgentState                      { return nil }
func (fakeWebUIShell) SetQueueEventSink(func(event, text string, count int))     {}
func (fakeWebUIShell) QueueSnapshot() []string                                   { return nil }

func TestWireOpenTUIWebUIEnablesChatWebSocket(t *testing.T) {
	srv := webui.NewServer(&config.Config{})
	bridge := wireOpenTUIWebUI(srv, fakeWebUIShell{}, fakeWebUIAgent{}, tui2RuntimeDeps{}, &config.Config{}, nil, nil)
	if bridge == nil {
		t.Fatal("WebUI chat bridge was not installed")
	}
	addr, err := srv.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ws, _, err := websocket.DefaultDialer.Dial("ws://"+addr+"/api/chat/ws?token="+srv.Token(), nil)
	if err != nil {
		t.Fatalf("WebUI chat websocket handshake failed: %v", err)
	}
	_ = ws.Close()
}

// The /im snapshot lists channels bound in other workspaces too, with the
// owning workspace and session, and says whether that session is still live.
func TestOpenTUIIMInfosReportsOtherWorkspaceBindingsWithOwnerState(t *testing.T) {
	mgr := newTestIMManager(t)
	// A channel bound by session s-1 in another workspace...
	otherWS := t.TempDir()
	goneWS := t.TempDir()
	ws := t.TempDir()
	mgr.BindSession(im.SessionBinding{SessionID: "s-1", Workspace: otherWS})
	if _, err := mgr.BindChannel(im.ChannelBinding{Adapter: "other-slack", ChannelID: "C1", Platform: "slack"}); err != nil {
		t.Fatalf("bind other-slack: %v", err)
	}
	// ...and one whose owning session is long gone.
	mgr.BindSession(im.SessionBinding{SessionID: "s-0", Workspace: goneWS})
	if _, err := mgr.BindChannel(im.ChannelBinding{Adapter: "gone-lark", ChannelID: "L1", Platform: "lark"}); err != nil {
		t.Fatalf("bind gone-lark: %v", err)
	}
	// Now serving /tmp/ws with a channel of our own.
	mgr.BindSession(im.SessionBinding{SessionID: "s-2", Workspace: ws})
	if _, err := mgr.BindChannel(im.ChannelBinding{Adapter: "here-tg", ChannelID: "T1", Platform: "telegram"}); err != nil {
		t.Fatalf("bind here-tg: %v", err)
	}

	storeDir := t.TempDir()
	lock, err := session.TryAcquireSessionLock(storeDir, "s-1")
	if err != nil || !lock.Acquired() {
		t.Fatalf("lock s-1: %v", err)
	}
	t.Cleanup(lock.Release)
	// A stale lock file whose holder is dead must read as idle.
	stale := session.LockFilePath(storeDir, "s-0")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte("999999999\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	byName := func() map[string]tui2.IMAdapterInfo {
		out := map[string]tui2.IMAdapterInfo{}
		for _, info := range openTUIIMInfos(&config.Config{}, mgr, ws, storeDir) {
			out[info.Name] = info
		}
		return out
	}
	infos := byName()
	here := infos["here-tg"]
	if !here.Bound || here.OwnerSession != "s-2" || here.OwnerActive {
		t.Fatalf("own adapter = %+v, want bound here with s-2 as owner and no live lock", here)
	}
	other := infos["other-slack"]
	if other.Bound || !sameIMWorkspace(other.Workspace, otherWS) || other.OwnerSession != "s-1" || !other.OwnerActive {
		t.Fatalf("foreign adapter = %+v, want %s owned by live session s-1", other, otherWS)
	}
	gone := infos["gone-lark"]
	if !sameIMWorkspace(gone.Workspace, goneWS) || gone.OwnerSession != "s-0" || gone.OwnerActive {
		t.Fatalf("foreign adapter = %+v, want idle owner s-0", gone)
	}

	// Once the owner exits, the adapter reads as idle.
	lock.Release()
	if other := byName()["other-slack"]; other.OwnerActive {
		t.Fatalf("adapter still reports a live owner after its lock was released: %+v", other)
	}
}

// FR-001: every local TUI2 child factory snapshots the parent permission
// policy. The child must not get the parent's approval handler; that handler
// belongs to the parent's interactive turn and a child Ask has to fail closed.
func TestOpenTUIChildFactoriesInheritParentPolicy(t *testing.T) {
	parent := agent.NewAgent(nil, nil, "parent", 0)
	parent.SetWorkingDir(t.TempDir())
	parentPolicy := permission.NewConfigPolicyWithMode(map[string]permission.Decision{
		"write_file": permission.Ask,
	}, []string{parent.WorkingDir()}, permission.SupervisedMode)
	parent.SetPermissionPolicy(parentPolicy)

	registry := toolpkg.NewRegistry()
	subFactory := openTUISubagentFactory(parent, registry)
	swarmFactory := openTUISwarmAgentFactory(parent, registry)

	tests := []struct {
		name    string
		factory func() *agent.Agent
	}{
		{
			name: "subagent factory",
			factory: func() *agent.Agent {
				return subFactory(nil, nil, "child", 3).(*agent.Agent)
			},
		},
		{
			name: "swarm factory",
			factory: func() *agent.Agent {
				return swarmFactory(nil, nil, "child", 3).(*agent.Agent)
			},
		},
	}
	for _, tt := range tests {
		child := tt.factory()
		if child == nil {
			t.Fatalf("%s: nil child", tt.name)
		}
		if got := child.PermissionPolicy(); got != parentPolicy {
			t.Fatalf("%s: child policy = %#v, want the parent snapshot %#v", tt.name, got, parentPolicy)
		}
		if child.ApprovalHandler() != nil {
			t.Fatalf("%s: child must not inherit an approval handler", tt.name)
		}
		if got, want := child.WorkingDir(), parent.WorkingDir(); got != want {
			t.Fatalf("%s: child working dir = %q, want %q", tt.name, got, want)
		}
	}
}

// A parent without a policy leaves the child ungated in the current wiring;
// this pins the documented TUI2 invariant that the parent always installs one
// before any spawn happens (a nil parent must not panic the factory).
func TestOpenTUIChildFactoryNilParentDoesNotPanic(t *testing.T) {
	factory := openTUISubagentFactory(nil, toolpkg.NewRegistry())
	child := factory(nil, nil, "child", 1).(*agent.Agent)
	if child.PermissionPolicy() != nil {
		t.Fatal("nil parent must not invent a policy")
	}
	if child.ApprovalHandler() != nil {
		t.Fatal("nil parent child must not have an approval handler")
	}
}

// FR-001/T009: skill forks and trial forks are registered before the TUI2
// runtime exists, with a factory that has no parent. rebindOpenTUIChildFactories
// must retarget them at the policy-inheriting factory without losing their
// other wiring.
func TestRebindOpenTUIChildFactoriesRetargetsSkillAndTrialFork(t *testing.T) {
	parent := agent.NewAgent(nil, nil, "parent", 0)
	parentPolicy := permission.NewConfigPolicyWithMode(nil, nil, permission.SupervisedMode)
	parent.SetPermissionPolicy(parentPolicy)

	registry := toolpkg.NewRegistry()
	oldFactory := func(provider.Provider, interface{}, string, int) subagent.AgentRunner { return nil }
	if err := registry.Register(toolpkg.SkillTool{AgentFactory: oldFactory, Tools: registry, WorkingDir: "old"}); err != nil {
		t.Fatalf("register skill: %v", err)
	}
	if err := registry.Register(&toolpkg.TrialForkTool{AgentFactory: oldFactory, Tools: registry, WorkingDir: "old"}); err != nil {
		t.Fatalf("register trial_fork: %v", err)
	}

	usageSink := &usageSinkRecorder{}
	rebindOpenTUIChildFactories(registry, openTUISubagentFactory(parent, registry), "/new/workdir", usageSink.cb)

	skillTool, ok := registry.Get("skill")
	if !ok {
		t.Fatal("skill disappeared after rebind")
	}
	skill := skillTool.(toolpkg.SkillTool)
	if skill.WorkingDir != "/new/workdir" {
		t.Fatalf("skill working dir = %q, want /new/workdir", skill.WorkingDir)
	}
	skillChild := skill.AgentFactory(nil, registry, "child", 1).(*agent.Agent)
	if got := skillChild.PermissionPolicy(); got != parentPolicy {
		t.Fatal("rebound skill fork factory did not inherit the parent policy")
	}
	if skill.OnUsage == nil {
		t.Fatal("rebind dropped the skill usage sink: skill forks would be free in /cost")
	}

	trialTool, ok := registry.Get("trial_fork")
	if !ok {
		t.Fatal("trial_fork disappeared after rebind")
	}
	trial := trialTool.(*toolpkg.TrialForkTool)
	if trial.WorkingDir != "/new/workdir" {
		t.Fatalf("trial_fork working dir = %q, want /new/workdir", trial.WorkingDir)
	}
	trialChild := trial.AgentFactory(nil, registry, "child", 1).(*agent.Agent)
	if got := trialChild.PermissionPolicy(); got != parentPolicy {
		t.Fatal("rebound trial fork factory did not inherit the parent policy")
	}
	if trial.OnUsage == nil {
		t.Fatal("rebind dropped the trial_fork usage sink: forked trials would be free in /cost")
	}
	trial.OnUsage(provider.TokenUsage{InputTokens: 1})
	if len(usageSink.got) != 1 || usageSink.got[0].InputTokens != 1 {
		t.Errorf("trial_fork OnUsage forwarded %v, want one report with input 1", usageSink.got)
	}
}

// usageSinkRecorder records what a usage sink receives.
type usageSinkRecorder struct {
	got []provider.TokenUsage
}

func (r *usageSinkRecorder) cb(u provider.TokenUsage) { r.got = append(r.got, u) }

// #6292 review note (f): TrialForkTool.OnUsage existed but no front-end set
// it, so every forked trial's model calls were free in /cost. The TUI's
// trial_fork comes from root.go's shared registry (registered before the
// session backend exists), so rebindOpenTUIChildFactories is where the sink
// is attached - the same openTUIRecordDelegatedUsage sink spawn gets. Pinned:
// a nil-sink tool gains the sink and it forwards every field; a nil onUsage
// leaves the field nil (nil in -> nil out); a pre-existing sink survives a
// nil rebind (the function preserves the tool's own callbacks); and
// Registry.Clone (the scoped registries sub-agents run with) carries it.
func TestRebindOpenTUIChildFactoriesWiresTrialForkUsage(t *testing.T) {
	factory := func(provider.Provider, interface{}, string, int) subagent.AgentRunner { return nil }
	full := provider.TokenUsage{InputTokens: 17, OutputTokens: 6, CacheRead: 2, CacheWrite: 1, PromptTokensTotal: 19}

	registry := toolpkg.NewRegistry()
	if err := registry.Register(&toolpkg.TrialForkTool{AgentFactory: factory, Tools: registry, WorkingDir: "old"}); err != nil {
		t.Fatalf("register trial_fork: %v", err)
	}
	sink := &usageSinkRecorder{}
	rebindOpenTUIChildFactories(registry, factory, "/new/workdir", sink.cb)
	trial, ok := registry.Get("trial_fork")
	if !ok {
		t.Fatal("trial_fork disappeared after rebind")
	}
	tf, ok := trial.(*toolpkg.TrialForkTool)
	if !ok {
		t.Fatalf("trial_fork registered as %T, want *toolpkg.TrialForkTool", trial)
	}
	if tf.OnUsage == nil {
		t.Fatal("rebind with a usage sink left trial_fork.OnUsage nil")
	}
	tf.OnUsage(full)
	if len(sink.got) != 1 || sink.got[0] != full {
		t.Errorf("sink got %v, want [%v] (every field, once)", sink.got, full)
	}

	// A scoped registry hands out clones; the Cloner must carry the sink.
	cloned, ok := registry.Clone().Get("trial_fork")
	if !ok {
		t.Fatal("trial_fork missing from the cloned registry")
	}
	ctf, ok := cloned.(*toolpkg.TrialForkTool)
	if !ok || ctf.OnUsage == nil {
		t.Fatalf("Registry.Clone dropped trial_fork's OnUsage (registered as %T)", cloned)
	}
	ctf.OnUsage(provider.TokenUsage{InputTokens: 2})
	if len(sink.got) != 2 || sink.got[1].InputTokens != 2 {
		t.Errorf("cloned trial_fork forwarded %v, want a second report with input 2", sink.got)
	}

	// nil in -> nil out.
	plain := toolpkg.NewRegistry()
	if err := plain.Register(&toolpkg.TrialForkTool{AgentFactory: factory, Tools: plain, WorkingDir: "old"}); err != nil {
		t.Fatalf("register trial_fork: %v", err)
	}
	rebindOpenTUIChildFactories(plain, factory, "/new/workdir", nil)
	if raw, ok := plain.Get("trial_fork"); !ok {
		t.Fatal("trial_fork disappeared after a nil-sink rebind")
	} else if ptf, ok := raw.(*toolpkg.TrialForkTool); !ok || ptf.OnUsage != nil {
		t.Errorf("a nil onUsage must leave trial_fork.OnUsage nil, got %+v", raw)
	}

	// The tool's own callbacks are preserved when the caller passes none.
	kept := &usageSinkRecorder{}
	plain2 := toolpkg.NewRegistry()
	if err := plain2.Register(&toolpkg.TrialForkTool{AgentFactory: factory, Tools: plain2, WorkingDir: "old", OnUsage: kept.cb}); err != nil {
		t.Fatalf("register trial_fork: %v", err)
	}
	rebindOpenTUIChildFactories(plain2, factory, "/new/workdir", nil)
	raw, ok := plain2.Get("trial_fork")
	if !ok {
		t.Fatal("trial_fork disappeared after a nil-sink rebind")
	}
	ktf, ok := raw.(*toolpkg.TrialForkTool)
	if !ok {
		t.Fatalf("trial_fork registered as %T, want *toolpkg.TrialForkTool", raw)
	}
	if ktf.OnUsage == nil {
		t.Fatal("a nil-sink rebind dropped the tool's pre-existing OnUsage")
	}
	ktf.OnUsage(provider.TokenUsage{InputTokens: 3})
	if len(kept.got) != 1 || kept.got[0].InputTokens != 3 {
		t.Errorf("pre-existing sink got %v, want one report with input 3", kept.got)
	}
}

// #6300 finding 1: root.go declared skillUsageHandler and read it inside the
// skill tool's OnUsage closure, but never assigned it, so in the TUI every
// skill fork's model calls were free in /cost while ACP and the desktop host
// pass real sinks. SkillTool hands OnUsage straight to subagent.RunnerConfig
// like trial_fork (subagent.Run installs it on the child with SetUsageHandler,
// which replaces and never chains), so OnUsage is the only exit - and the
// TUI's skill tool comes from root.go's shared registry before the session
// backend exists, so rebindOpenTUIChildFactories is where the sink is
// attached, the same openTUIRecordDelegatedUsage sink trial_fork gets. Pinned:
// a nil-sink tool gains the sink and forwards every field while the factory
// and working dir are still refreshed; a nil onUsage leaves the field nil
// (nil in -> nil out); a pre-existing sink survives a nil rebind (the function
// preserves the tool's own callbacks); and Registry.Clone (the scoped
// registries sub-agents run with) carries it.
func TestRebindOpenTUIChildFactoriesWiresSkillUsage(t *testing.T) {
	full := provider.TokenUsage{InputTokens: 17, OutputTokens: 6, CacheRead: 2, CacheWrite: 1, PromptTokensTotal: 19}
	factory := func(provider.Provider, interface{}, string, int) subagent.AgentRunner { return nil }

	parent := agent.NewAgent(nil, nil, "parent", 0)
	parentPolicy := permission.NewConfigPolicyWithMode(nil, nil, permission.SupervisedMode)
	parent.SetPermissionPolicy(parentPolicy)
	registry := toolpkg.NewRegistry()
	if err := registry.Register(toolpkg.SkillTool{AgentFactory: factory, Tools: registry, WorkingDir: "old"}); err != nil {
		t.Fatalf("register skill: %v", err)
	}
	sink := &usageSinkRecorder{}
	rebindOpenTUIChildFactories(registry, openTUISubagentFactory(parent, registry), "/new/workdir", sink.cb)
	raw, ok := registry.Get("skill")
	if !ok {
		t.Fatal("skill disappeared after rebind")
	}
	st, ok := raw.(toolpkg.SkillTool)
	if !ok {
		t.Fatalf("skill registered as %T, want toolpkg.SkillTool", raw)
	}
	if st.OnUsage == nil {
		t.Fatal("rebind with a usage sink left skill.OnUsage nil: skill forks would be free in /cost")
	}
	st.OnUsage(full)
	if len(sink.got) != 1 || sink.got[0] != full {
		t.Errorf("sink got %v, want [%v] (every field, once)", sink.got, full)
	}
	// The sink is additive: the rebind still retargets the factory and the
	// working dir.
	if st.WorkingDir != "/new/workdir" {
		t.Errorf("skill working dir = %q, want /new/workdir", st.WorkingDir)
	}
	if got := st.AgentFactory(nil, registry, "child", 1).(*agent.Agent).PermissionPolicy(); got != parentPolicy {
		t.Fatal("rebound skill fork factory did not inherit the parent policy")
	}

	// A scoped registry hands out clones (sub-agents run with those); the
	// value-type Cloner must carry the sink.
	cloned, ok := registry.Clone().Get("skill")
	if !ok {
		t.Fatal("skill missing from the cloned registry")
	}
	cst, ok := cloned.(toolpkg.SkillTool)
	if !ok || cst.OnUsage == nil {
		t.Fatalf("Registry.Clone dropped skill's OnUsage (registered as %T)", cloned)
	}
	cst.OnUsage(provider.TokenUsage{InputTokens: 2})
	if len(sink.got) != 2 || sink.got[1].InputTokens != 2 {
		t.Errorf("cloned skill forwarded %v, want a second report with input 2", sink.got)
	}

	// nil in -> nil out.
	plain := toolpkg.NewRegistry()
	if err := plain.Register(toolpkg.SkillTool{AgentFactory: factory, Tools: plain, WorkingDir: "old"}); err != nil {
		t.Fatalf("register skill: %v", err)
	}
	rebindOpenTUIChildFactories(plain, factory, "/new/workdir", nil)
	if raw, ok := plain.Get("skill"); !ok {
		t.Fatal("skill disappeared after a nil-sink rebind")
	} else if pst, ok := raw.(toolpkg.SkillTool); !ok || pst.OnUsage != nil {
		t.Errorf("a nil onUsage must leave skill.OnUsage nil, got %+v", raw)
	}

	// The tool's own callbacks are preserved when the caller passes none.
	kept := &usageSinkRecorder{}
	plain2 := toolpkg.NewRegistry()
	if err := plain2.Register(toolpkg.SkillTool{AgentFactory: factory, Tools: plain2, WorkingDir: "old", OnUsage: kept.cb}); err != nil {
		t.Fatalf("register skill: %v", err)
	}
	rebindOpenTUIChildFactories(plain2, factory, "/new/workdir", nil)
	raw, ok = plain2.Get("skill")
	if !ok {
		t.Fatal("skill disappeared after a nil-sink rebind")
	}
	kst, ok := raw.(toolpkg.SkillTool)
	if !ok {
		t.Fatalf("skill registered as %T, want toolpkg.SkillTool", raw)
	}
	if kst.OnUsage == nil {
		t.Fatal("a nil-sink rebind dropped the skill tool's pre-existing OnUsage")
	}
	kst.OnUsage(provider.TokenUsage{InputTokens: 3})
	if len(kept.got) != 1 || kept.got[0].InputTokens != 3 {
		t.Errorf("pre-existing sink got %v, want one report with input 3", kept.got)
	}
}

// FR-011: AutoRestoreSessionTeams must run after every swarm setter, or a
// restored teammate is constructed without policy/refusal/usage/prompt
// (#5464 regression).
func TestOpenTUIRestoreRunsAfterSwarmSetters(t *testing.T) {
	src, err := os.ReadFile("tui2_open.go")
	if err != nil {
		t.Fatalf("read tui2_open.go: %v", err)
	}
	restore := strings.Index(string(src), "AutoRestoreSessionTeams()")
	if restore < 0 {
		t.Fatal("AutoRestoreSessionTeams call not found")
	}
	for _, setter := range []string{
		"SetPermissionPolicyGetter(",
		"SetRefusalRuleGetter(",
		"SetUsageHandler(",
		"SetSystemPromptBuilder(",
	} {
		idx := strings.Index(string(src), setter)
		if idx < 0 {
			t.Fatalf("swarm setter %s not found", setter)
		}
		if idx > restore {
			t.Fatalf("swarm setter %s is registered after AutoRestoreSessionTeams", setter)
		}
	}
}
