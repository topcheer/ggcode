package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/go-opentui/opentui"

	"github.com/topcheer/ggcode/internal/config"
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

	// A worker in its own workspace, with its own model.
	a, err := fleet.SpawnBuilt(peers.AgentSpec{Name: "reviewer", Role: "main", Workspace: peerWs, Model: "test-model", Charter: "review everything"}, "test-model")
	if err != nil {
		t.Fatalf("SpawnBuilt: %v", err)
	}
	if a.Workspace != peerWs || a.Status != peers.StatusIdle {
		t.Fatalf("agent record: %+v", a)
	}
	host.seatsMu.Lock()
	seat := host.seats["reviewer"]
	host.seatsMu.Unlock()
	if seat == nil || seat.shell == nil {
		t.Fatal("the seat and its shell must exist")
	}
	// The panel's chrome is mounted under its own hidden frame - never under
	// the App root, where it would draw over every screen and no screen
	// switcher could hide it (the overlapping-panels bug after a spawn).
	host.onUI(func() {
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
	for _, want := range []string{"room_say", "room_history", "session_search", "agent_spawn", "edit_file"} {
		if !names[want] {
			t.Errorf("worker registry lacks %s", want)
		}
	}
	if seat.backend.Session() == nil || seat.backend.Session().ID == "" {
		t.Fatal("the seat must have a live session")
	}
	// The roster records the session so a restart resumes it.
	if a.SessionID == "" {
		t.Fatal("the roster must record the session id")
	}

	// The Room host: same builder, tools stripped to the allowlist.
	room, err := fleet.SpawnBuilt(peers.AgentSpec{Name: peers.NameRoom, Role: peers.RoleRoom}, "")
	if err != nil {
		t.Fatalf("room host: %v", err)
	}
	if room.Workspace != hostWs {
		t.Fatalf("the room host must live in the host workspace, got %s", room.Workspace)
	}
	host.seatsMu.Lock()
	roomSeat := host.seats[peers.NameRoom]
	host.seatsMu.Unlock()
	if roomSeat == nil {
		t.Fatal("the room seat must exist")
	}
	for _, tl := range roomSeat.ag.ToolRegistry().List() {
		if !roomToolAllowed(tl.Name()) {
			t.Errorf("room host must not have %s", tl.Name())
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
	if n := fleet.Count(); n != 0 {
		t.Fatalf("fleet count after closes = %d, want 0", n)
	}
}
