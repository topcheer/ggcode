package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/go-opentui/opentui"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/session"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// writeTestHome writes a minimal ggcode home (an openai-compatible ad-hoc
// vendor pointing at a dead local port) and returns its path.
func writeTestHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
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
	if err := os.WriteFile(filepath.Join(cfgDir, "ggcode.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	return home
}

// TestBuildPeerSeatRealRuntime builds a spawned agent through the real
// construction path (config of its workspace, provider, registry, session
// store, shell on the shared App) without talking to a model, then a Room
// host whose registry is stripped to the allowlist, and releases both.
func TestBuildPeerSeatRealRuntime(t *testing.T) {
	home := writeTestHome(t)
	t.Setenv("HOME", home)
	t.Setenv("GGCODE_CONFIG", filepath.Join(home, ".ggcode", "ggcode.yaml"))
	cfgFile := filepath.Join(home, ".ggcode", "ggcode.yaml")
	hostWs := t.TempDir()
	peerWs := t.TempDir()
	fleet := newTestFleet(t, hostWs)
	sim := newCmdSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	host := &peerHost{cfgFile: cfgFile, app: app, fleet: fleet}
	// The process's LAN chat hub: every member's registry carries the
	// lanchat tool (guarded - reads pass, sends are refused). Without the
	// seat registering it no member had lanchat at all, and a question about
	// the LAN went host -> two members -> "no lanchat tool" (owner report
	// 2026-12-30).
	t.Setenv("GGCODE_FLEET_LANCHAT", "")
	host.deps.lanchat = lanchat.NewHub("node-a", "tui", "http://127.0.0.1:1", "", lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{Workspace: hostWs})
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
	defer stop()

	// The process's own agent is the fleet's home (startFleet registers it
	// the same way before any spawn): the Room host comes with the second
	// agent, so without it nothing below would exercise the landing rule.
	homeAgent := &peers.Agent{Name: homeAgentName, Role: "main", Workspace: hostWs, Home: true, Status: peers.StatusIdle, Ring: peers.NewRing(peers.DefaultRingSize)}
	if err := fleet.Add(homeAgent, homeSeat{}); err != nil {
		t.Fatalf("home agent registration: %v", err)
	}
	// A worker in its own workspace, with its own model, spawned through the
	// UI's own launch path: the first worker makes the fleet build the Room
	// host, and a seat build hops to the UI thread - so nothing in that
	// path may run on the UI thread itself (the first /agent spawn used to
	// freeze there: afterSpawn built the host and waited for itself).
	ui.launchSpawn(peers.AgentSpec{Name: "reviewer", Role: "main", Workspace: peerWs, Model: "test-model", Charter: "review everything"})
	a := waitAgent(t, fleet, "reviewer")
	if a.Workspace != peerWs || a.Status != peers.StatusIdle {
		t.Fatalf("agent record: %+v", a)
	}
	seat := waitSeat(t, host, "reviewer")
	if seat.shell == nil {
		t.Fatal("the seat and its shell must exist")
	}
	// The Room is the landing screen and the UI thread is alive (the probe
	// has a deadline: a blocked UI thread fails here instead of hanging).
	uiProbe(t, app, func() {
		if !ui.IsLanding() || ui.screens.Current() != ui.roomFrame {
			t.Errorf("after the first spawn the Room must be the landing screen (landing=%v)", ui.IsLanding())
		}
	})
	// The seat's panel carries its own vendor usage probe and diagnostics:
	// /usage describes the seat's provider (only the home shell had one), and
	// /cost reports the seat's own session (a seat answered "Diagnostics are
	// unavailable in this session").
	uiProbe(t, app, func() {
		if seat.shell.UsageProbe() == nil {
			t.Error("the seat's shell must carry a usage probe for its own provider")
		}
		out, err := seat.shell.DiagnosticProbe("cost", "")
		if err != nil || !strings.Contains(out, "No token usage recorded yet for this session") {
			t.Errorf("the seat's /cost must describe its own session: %q, %v", out, err)
		}
	})
	// The panel's chrome is mounted under its own hidden frame - never under
	// the App root, where it would draw over every screen and no screen
	// switcher could hide it (the overlapping-panels bug after a spawn).
	uiProbe(t, app, func() {
		if seat.frame == nil || seat.shell.MountRoot() != seat.frame {
			t.Errorf("the seat's shell must mount on its own frame: frame=%v mount=%v", seat.frame, seat.shell.MountRoot())
		}
		if seat.frame != nil && seat.frame.ParentNode == app.Root() {
			t.Error("a spawned agent's panel must stay detached until it is shown")
		}
		if len(seat.frame.ChildNodes) == 0 {
			t.Error("the hidden frame must carry the panel's chrome")
		}
	})
	if seat.ag.WorkingDir() != peerWs {
		t.Fatalf("the agent must work in its own workspace, got %s", seat.ag.WorkingDir())
	}
	names := map[string]bool{}
	for _, tl := range seat.ag.ToolRegistry().List() {
		names[tl.Name()] = true
	}
	for _, want := range []string{"room_say", "room_history", "session_search", "agent_spawn", "edit_file", "lanchat"} {
		if !names[want] {
			t.Errorf("worker registry lacks %s", want)
		}
	}
	// The host-dependent builtin tools are wired on the seat too: its model
	// reads its own session/provider through `runtime` (it used to answer
	// "Runtime status provider is not configured" in every seat) and can
	// push a file to the phone through the fleet's broker.
	if tl, ok := seat.ag.ToolRegistry().Get("runtime"); !ok {
		t.Error("worker registry lacks runtime")
	} else if rt, ok := tl.(toolpkg.RuntimeTool); !ok || rt.Provider == nil {
		t.Error("the seat's runtime tool must carry its own status provider")
	} else if got := rt.Provider.RuntimeSessionID(); got != seat.backend.Session().ID {
		t.Errorf("the seat's runtime tool must report its own session, got %q", got)
	}
	if tl, ok := seat.ag.ToolRegistry().Get(toolpkg.MobileFileTool{}.Name()); ok {
		if mft, ok := tl.(toolpkg.MobileFileTool); !ok || mft.Sender == nil {
			t.Error("the seat's send_file_to_mobile must carry the broker sender")
		}
	}
	if seat.backend.Session() == nil || seat.backend.Session().ID == "" {
		t.Fatal("the seat must have a live session")
	}
	// The roster records the session so a restart resumes it.
	if a.SessionID == "" {
		t.Fatal("the roster must record the session id")
	}

	// The Room host comes with the first worker (EnsureHost, same builder,
	// tools stripped to the allowlist).
	room := waitAgent(t, fleet, peers.NameRoom)
	if room.Workspace != hostWs {
		t.Fatalf("the room host must live in the host workspace, got %s", room.Workspace)
	}
	roomSeat := waitSeat(t, host, peers.NameRoom)
	for _, tl := range roomSeat.ag.ToolRegistry().List() {
		if !roomToolAllowed(tl.Name()) {
			t.Errorf("room host must not have %s", tl.Name())
		}
	}
	// Both the worker and the host read the LAN through the guarded tool:
	// list passes, a DM leaves the guard and reaches recipient resolution
	// (an unknown nick is a resolution error, not a refusal), broadcasts
	// stay refused.
	for _, s := range []*peerSeat{seat, roomSeat} {
		lc, ok := s.ag.ToolRegistry().Get("lanchat")
		if !ok {
			t.Fatalf("%s registry lacks lanchat", s.spec.Name)
		}
		res, err := lc.Execute(context.Background(), json.RawMessage(`{"action":"list"}`))
		if err != nil || res.IsError {
			t.Fatalf("%s lanchat list: %+v %v", s.spec.Name, res, err)
		}
		res, err = lc.Execute(context.Background(), json.RawMessage(`{"action":"send","to":"nick","message":"x"}`))
		if err != nil || !res.IsError || strings.Contains(res.Content, "refused") {
			t.Fatalf("%s lanchat send must reach recipient resolution, not the guard: %+v %v", s.spec.Name, res, err)
		}
		res, err = lc.Execute(context.Background(), json.RawMessage(`{"action":"broadcast","message":"x"}`))
		if err != nil || !res.IsError || !strings.Contains(res.Content, "refused") {
			t.Fatalf("%s lanchat broadcast must be refused: %+v %v", s.spec.Name, res, err)
		}
	}
	if !strings.Contains(roomSeat.cfg.Model, "") && roomSeat.ag == nil {
		t.Fatal("unreachable")
	}

	// Closing the last worker prunes the Room host with it (no audience).
	if pending, err := fleet.Close("reviewer", "human", true); err != nil || pending {
		t.Fatalf("close reviewer: pending=%v err=%v", pending, err)
	}
	if _, ok := fleet.Agent(peers.NameRoom); ok {
		t.Fatal("the room host must be pruned with its last worker")
	}
	host.seatsMu.Lock()
	_, roomSeatLeft := host.seats[peers.NameRoom]
	host.seatsMu.Unlock()
	if roomSeatLeft {
		// The retirement is posted to the UI thread; give it a moment.
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) && roomSeatLeft {
			time.Sleep(10 * time.Millisecond)
			host.seatsMu.Lock()
			_, roomSeatLeft = host.seats[peers.NameRoom]
			host.seatsMu.Unlock()
		}
		if roomSeatLeft {
			t.Fatal("the room seat must be retired with the host")
		}
	}
	if n := fleet.Count(); n != 1 {
		t.Fatalf("fleet count after closes = %d, want 1 (the home agent)", n)
	}
}

// waitAgent polls the roster until name appears (a spawn runs in its own
// goroutine through the UI's launch path).
func waitAgent(t *testing.T, f *peers.Fleet, name string) *peers.Agent {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if a, ok := f.Agent(name); ok {
			return a
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("agent %s did not appear in the roster", name)
	return nil
}

// waitSeat polls the host's seats until name has one.
func waitSeat(t *testing.T, host *peerHost, name string) *peerSeat {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		host.seatsMu.Lock()
		s := host.seats[name]
		host.seatsMu.Unlock()
		if s != nil && s.shell != nil {
			return s
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("seat %s did not appear", name)
	return nil
}

// uiProbe runs fn on the UI thread under a deadline: a UI thread blocked
// on itself (a seat build that hops to the UI thread from the UI thread)
// fails the test here instead of hanging it.
func uiProbe(t *testing.T, app *opentui.App, fn func()) {
	t.Helper()
	done := make(chan struct{})
	app.Post(func() {
		fn()
		close(done)
	})
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("the UI thread did not run the probe: it is blocked")
	}
}
