package main

import (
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
	if err := openTUIIMAction(cfg, nil, "bogus", "telegram", "/tmp"); err == nil {
		t.Fatal("expected error for unknown IM action")
	}
	if err := openTUIIMAction(cfg, nil, "mute", "telegram", "/tmp"); err == nil {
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

	if err := openTUIIMAction(cfg, mgr, "toggle", "dummy", "/tmp/ws"); err != nil {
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
	activateTUISession(ag, nil, nil, ses, nil, second, &config.Config{})
	if second.HumanNick() != "alice_dev" || second.Role() != "dev" || second.Team() != "team" {
		t.Fatalf("identity = %q/%q/%q, want alice_dev/dev/team", second.HumanNick(), second.Role(), second.Team())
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
