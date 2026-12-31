package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/go-opentui/opentui"
)

// writeRoomIMTestHome is writeTestHome whose HOME is not a t.TempDir: the
// seat's session store under it keeps writing briefly after the test (a
// closed agent's last persist), and TempDir's cleanup raced it in the full
// suite. Removal here is best effort.
// scratchDir is a workspace directory whose removal tolerates a writer
// that is still finishing: a seat closed at the end of the test may have a
// goroutine landing its last file under <ws>/.ggcode (experience store,
// trajectory learnings), and t.TempDir's single RemoveAll then fails the
// test with "directory not empty". Removal is retried and never fails.
func scratchDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ggcode-room-im-ws-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for i := 0; i < 40 && os.RemoveAll(dir) != nil; i++ {
			time.Sleep(50 * time.Millisecond)
		}
		_ = os.RemoveAll(dir)
	})
	return dir
}

func writeRoomIMTestHome(t *testing.T) string {
	t.Helper()
	h, err := os.MkdirTemp("", "ggcode-room-im-home-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(h) })
	if err := os.MkdirAll(filepath.Join(h, ".ggcode"), 0o755); err != nil {
		t.Fatal(err)
	}
	yaml := `vendor: adhoc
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
        base_url: http://127.0.0.1:1/v1
        selected_model: test-model
        models: [test-model]
`
	if err := os.WriteFile(filepath.Join(h, ".ggcode", "ggcode.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	return h
}

// chatSink is the manager's adapter sink for a chat (the adapter itself is
// not needed: the test drives Manager.HandleInbound).
type chatSink struct{ name string }

func (s *chatSink) Name() string { return s.name }

func (s *chatSink) Send(context.Context, im.ChannelBinding, im.OutboundEvent) error { return nil }

// userText says whether the agent's history holds a user message with text.
func userText(msgs []provider.Message, text string) bool {
	for _, m := range msgs {
		if m.Role != "user" {
			continue
		}
		for _, b := range m.Content {
			if strings.Contains(b.Text, text) {
				return true
			}
		}
	}
	return false
}

// countingRoomBridge counts the human posts that reach the Room through the
// relay (a private chat must add none).
type countingRoomBridge struct {
	fleetRoomBridgeForCmd
	posts int
}

func (b *countingRoomBridge) HumanSay(text string) (int64, error) {
	b.posts++
	return b.fleetRoomBridgeForCmd.HumanSay(text)
}

// A loaded agent's chat keeps working in the Room (owner report 2026-12-29,
// "加载的所有main agent原来绑定的IM应该还是要工作的"): with the seat built,
// the chat bound to its session is loaded and unmuted by the process's
// manager, its messages reach the agent's own shell (never a Room post), the
// home's chat still goes to the Room, mute/unmute on it are the human's to do
// without losing the agent as owner, and when the agent is closed the chat is
// released. Before: the manager knew one session, the binding was "owned by
// another live session" - muted, dropped, impossible to unmute.
func TestRoomAgentChatReachesTheAgentNotTheRoom(t *testing.T) {
	home := writeRoomIMTestHome(t)
	t.Setenv("HOME", home)
	t.Setenv("GGCODE_CONFIG", filepath.Join(home, ".ggcode", "ggcode.yaml"))
	cfgFile := filepath.Join(home, ".ggcode", "ggcode.yaml")
	hostWs, peerWs := scratchDir(t), scratchDir(t)
	fleet := newTestFleet(t, hostWs)
	sim := newCmdSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})

	// The process's IM manager as root.go builds it: the global bindings
	// store under HOME, bound to the home session.
	mgr := im.NewManager()
	bindings, err := im.NewJSONFileBindingStore(filepath.Join(home, ".ggcode", "im-bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.SetBindingStore(bindings); err != nil {
		t.Fatal(err)
	}
	mgr.BindSession(im.SessionBinding{SessionID: "home-s", Workspace: hostWs})
	// The home chat's bridge, as openTUI installs it: the Room relay takes
	// its messages before the home prompt path.
	mgr.SetBridge(&tui2IMBridge{shell: func() *tui2.Shell { return nil }, emitter: im.NewIMEmitter(mgr, "en", hostWs), lang: "en"})
	homeSink := &chatSink{name: "home-dummy"}
	mgr.RegisterSink(homeSink)
	mgr.RegisterSink(&chatSink{name: "peer-dummy"})
	if _, err := mgr.BindChannel(im.ChannelBinding{Workspace: hostWs, Platform: im.PlatformQQ, Adapter: "home-dummy", ChannelID: "ch-home"}); err != nil {
		t.Fatal(err)
	}
	// The agent's chat: bound in the agent's workspace; its owner is set
	// to the seat's session below (BindChannel would give it to the home).
	if _, err := mgr.BindChannel(im.ChannelBinding{Workspace: peerWs, Platform: im.PlatformQQ, Adapter: "peer-dummy", ChannelID: "ch-peer"}); err != nil {
		t.Fatal(err)
	}
	mgr.BindSession(im.SessionBinding{SessionID: "home-s", Workspace: hostWs})
	// Before the agent is loaded its workspace's chat is nobody's here: the
	// manager never loaded it, so a message on it went nowhere.
	if err := mgr.HandleInbound(context.Background(), im.InboundMessage{Text: "dead", Envelope: im.Envelope{Adapter: "peer-dummy", ChannelID: "ch-peer", MessageID: "m0", Platform: im.PlatformQQ}}); err == nil {
		t.Fatal("before the agent joins, its chat must not be answered by this process")
	}

	host := &peerHost{cfgFile: cfgFile, app: app, fleet: fleet}
	host.deps.imMgr = mgr
	store, err := session.NewJSONLStore(filepath.Join(home, ".ggcode", "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	host.store = store
	host.registerPeersTools = func(reg *toolpkg.Registry, f *peers.Fleet, agentName string) error {
		return registerPeersToolsFor(reg, f, agentName, store)
	}
	fleet.Build = host.build
	fleet.ResolveSpec = host.resolveSpec
	ui := newFleetUI(app, fleet, host, config.DefaultConfig())
	host.ui = ui
	stop := runCmdApp(t, app, sim, 120, 30)
	defer stop()
	homeAgent := &peers.Agent{Name: homeAgentName, Role: "main", Workspace: hostWs, Home: true, Status: peers.StatusIdle, Ring: peers.NewRing(peers.DefaultRingSize)}
	if err := fleet.Add(homeAgent, homeSeat{}); err != nil {
		t.Fatalf("home agent registration: %v", err)
	}

	ui.launchSpawn(peers.AgentSpec{Name: "reviewer", Role: "main", Workspace: peerWs, Model: "test-model"})
	seat := waitSeat(t, host, "reviewer")
	// The seat registered its (fresh) session; the chat's owner in the store
	// is that session - what "add agents from old sessions" produces.
	agentSession := seat.ag.SessionID()
	if err := bindings.UpdateSessionID(peerWs, "peer-dummy", agentSession); err != nil {
		t.Fatal(err)
	}

	// Loaded and owned: the chat is unmuted, its session runs here.
	mgr.BindSession(im.SessionBinding{SessionID: "home-s", Workspace: hostWs}) // the watcher's reload, as on any rebind
	if !mgr.SessionRunHere(agentSession) || mgr.IsMuted("peer-dummy") || !mgr.SessionHasActiveBinding(agentSession) {
		t.Fatalf("with the agent loaded its chat must be owned and unmuted here (run=%v muted=%v)", mgr.SessionRunHere(agentSession), mgr.IsMuted("peer-dummy"))
	}
	roomBridge := &countingRoomBridge{fleetRoomBridgeForCmd: fleetRoomBridgeForCmd{f: fleet}}
	mgr.SetRoom(im.NewRoomRelay(roomBridge, &fleetIMSink{}, im.ToolLangEn))

	// The agent's chat reaches the agent's shell, not the Room.
	if err := mgr.HandleInbound(context.Background(), im.InboundMessage{Text: "hello from the agent's chat", Envelope: im.Envelope{Adapter: "peer-dummy", ChannelID: "ch-peer", MessageID: "m1", Platform: im.PlatformQQ}}); err != nil {
		t.Fatalf("agent chat inbound: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !userText(seat.ag.Messages(), "hello from the agent's chat") {
		time.Sleep(20 * time.Millisecond)
	}
	if !userText(seat.ag.Messages(), "hello from the agent's chat") {
		t.Fatalf("the agent's chat must reach the agent's session; messages: %d", len(seat.ag.Messages()))
	}
	if roomBridge.posts != 0 {
		t.Fatalf("a private chat must not become a Room post, got %d", roomBridge.posts)
	}
	// The home's chat is the Room's, as before.
	if err := mgr.HandleInbound(context.Background(), im.InboundMessage{Text: "hello room", Envelope: im.Envelope{Adapter: "home-dummy", ChannelID: "ch-home", MessageID: "m2", Platform: im.PlatformQQ}}); err != nil {
		t.Fatalf("home chat inbound: %v", err)
	}
	if roomBridge.posts != 1 {
		t.Fatalf("the home's chat must reach the Room, got %d posts", roomBridge.posts)
	}

	// The panel's mute and unmute act on the process's manager, and unmute
	// keeps the agent as the owner.
	if err := mgr.MuteBinding("peer-dummy"); err != nil {
		t.Fatalf("mute the agent's chat: %v", err)
	}
	if err := mgr.HandleInbound(context.Background(), im.InboundMessage{Text: "muted", Envelope: im.Envelope{Adapter: "peer-dummy", ChannelID: "ch-peer", MessageID: "m3", Platform: im.PlatformQQ}}); err != nil {
		t.Fatalf("muted inbound: %v", err)
	}
	if err := mgr.UnmuteBinding("peer-dummy"); err != nil {
		t.Fatalf("unmute the agent's chat from the Room: %v", err)
	}
	for _, b := range mgr.CurrentBindings() {
		if b.Adapter == "peer-dummy" && b.LastSessionID != agentSession {
			t.Fatalf("unmute must keep the agent as the chat's owner, got %q", b.LastSessionID)
		}
	}

	// The agent is closed (x): its chat leaves with it.
	ui.callOnUI(func() { ui.closeAgent("reviewer", true) })
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && mgr.SessionRunHere(agentSession) {
		time.Sleep(20 * time.Millisecond)
	}
	if mgr.SessionRunHere(agentSession) {
		t.Fatal("after the agent is closed its session no longer runs here")
	}
	if mgr.IsMuted("peer-dummy") {
		t.Fatal("a released chat is not this process's to mute anymore")
	}
}
