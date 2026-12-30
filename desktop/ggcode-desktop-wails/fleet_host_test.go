package main

// Tests of the desktop fleet host (peer-agents review P0-1 / P0-2 / P1-4 /
// P1-5): the home runtime's registry carries the Room/fleet tools on every
// (re)init (a Room post wakes home and its room_say answer lands in the Room),
// the home wake starts its turn off the fleet's path, wakes are mirrored into
// the ring, the replay on demand opens with fleet_reset, and the capabilities
// say up front that nothing can be spawned.

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/desktop/wailskit"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/session"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// goFuncBody returns the source of the function that starts with header in
// src, up to the next top-level func.
func goFuncBody(src, header string) string {
	start := strings.Index(src, header)
	if start < 0 {
		return ""
	}
	end := strings.Index(src[start:], "\nfunc ")
	if end < 0 {
		return src[start:]
	}
	return src[start : start+end]
}

// P0-1: the Room was one-way - home was woken into a registry without
// room_say. startFleet hooks the registry the runtime builds; the tools are
// on it, and room_say really posts to the Room as home.
func TestStartFleetRegistersPeersToolsOnTheHomeRegistry(t *testing.T) {
	hostWs := t.TempDir()
	prevStore := openSessionStore
	openSessionStore = func() (*session.JSONLStore, error) { return session.NewJSONLStore(t.TempDir()) }
	t.Cleanup(func() { openSessionStore = prevStore })

	chat, err := wailskit.NewChatBridge()
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	t.Cleanup(chat.Close)
	if reg := chat.Registry(); reg != nil {
		t.Fatalf("registry before InitAgent = %v, want nil (startFleet must hook the build)", reg)
	}
	app := NewApp()
	app.startFleet(hostWs, chat)
	if !app.fleet.Attached() {
		t.Fatalf("fleet not attached")
	}
	if chat.OnRegistryBuilt == nil {
		t.Fatalf("startFleet must install OnRegistryBuilt: the first registry only exists after InitAgent")
	}

	// What InitAgent does at its end: the hook receives the registry it built.
	reg := toolpkg.NewRegistry()
	chat.OnRegistryBuilt(reg)
	for _, name := range []string{"room_say", "room_history", "fleet_summary", "peer_ask", "agent_spawn", toolpkg.ClaimFilesName} {
		if _, ok := reg.Get(name); !ok {
			t.Errorf("home registry lacks %q after startFleet", name)
		}
	}
	if _, ok := reg.Get("session_search"); !ok {
		t.Errorf("session_search must be registered when the session store exists")
	}

	// The reply path the Room prompt promises: room_say posts as home.
	say, ok := reg.Get("room_say")
	if !ok {
		t.Fatalf("room_say missing")
	}
	res, err := say.Execute(context.Background(), json.RawMessage(`{"text":"the login fix is ready"}`))
	if err != nil || res.IsError {
		t.Fatalf("room_say: %+v %v", res, err)
	}
	msgs := app.fleet.Source().Room().Messages()
	if len(msgs) == 0 || msgs[len(msgs)-1].From != homeAgentName || msgs[len(msgs)-1].Text != "the login fix is ready" {
		t.Fatalf("room_say must post to the Room as %s, got %+v", homeAgentName, msgs)
	}

	// A /clear or a session switch rebuilds the registry: the tools follow.
	reg2 := toolpkg.NewRegistry()
	chat.OnRegistryBuilt(reg2)
	if _, ok := reg2.Get("room_say"); !ok {
		t.Fatalf("a rebuilt registry must carry room_say again")
	}
	if _, ok := reg.Get("room_say"); !ok {
		t.Fatalf("the previous registry keeps its tools")
	}
}

// P0-1: home wakes like the TUI - the wake text is mirrored into the woken
// agent's ring as a prompt item (the human's words: the panel and the clients
// show it as such, never as the agent's own text).
func TestFleetWakeIsMirroredIntoTheRing(t *testing.T) {
	hostWs := t.TempDir()
	rig := newRig(t, hostWs)
	rig.addHome(hostWs)
	alice := rig.spawn("alice", "dev", t.TempDir())
	rig.fleet.OnWake = fleetWakeMirror(rig.fleet)
	rig.attach()

	if _, err := rig.fleet.HumanSay("@alice please review"); err != nil {
		t.Fatalf("human say: %v", err)
	}
	got := alice.got()
	if len(got) != 1 || !strings.Contains(got[0], "please review") {
		t.Fatalf("alice was not woken with the Room digest: %v", got)
	}
	texts := rig.sink.of(peers.EventAgentText)
	if len(texts) != 1 || texts[0]["agent"] != "alice" {
		t.Fatalf("the wake must be mirrored into alice's ring as one item, agent_text frames = %v", texts)
	}
	wake := texts[0]
	if frameStr(wake, "kind") != peers.TextKindPrompt || frameStr(wake, "text") != got[0] {
		t.Errorf("wake item = %v, want the digest as a prompt item (the human's words)", wake)
	}
	// The panel's transcript page shows the same item.
	items, err := rig.app.FleetAgentTranscript("alice", 10)
	if err != nil || len(items) != 1 || items[0].Kind != peers.TextKindPrompt || items[0].Text != got[0] {
		t.Fatalf("alice transcript = %+v (%v), want the mirrored wake as a prompt", items, err)
	}
	// A replay of the fleet (a client that mounts later) sees it as a prompt too.
	rig.sink.clear()
	rig.app.FleetReplay()
	texts = rig.sink.of(peers.EventAgentText)
	if len(texts) != 1 || frameStr(texts[0], "kind") != peers.TextKindPrompt {
		t.Fatalf("replayed agent_text frames = %v, want the wake as a prompt item", texts)
	}
}

// P0-1: the home runner starts the turn off the fleet's path - SendNonUIMessage
// returns when the turn ends, and the fleet calls Submit on the way of the
// human's post, so the post (and its frames) must not wait for the answer. A
// runtime that is not there refuses the wake before anything starts. (The turn
// itself needs a provider; the goroutine is pinned on the source.)
func TestChatRunnerSubmitRunsTheWakeOffTheFleetPath(t *testing.T) {
	if err := (chatRunner{}).Submit("hi"); err == nil {
		t.Fatalf("a runner without a runtime must refuse the wake")
	}
	src, err := os.ReadFile("fleet_host.go")
	if err != nil {
		t.Fatalf("read fleet_host.go: %v", err)
	}
	submit := goFuncBody(string(src), "func (r chatRunner) Submit(")
	if !strings.Contains(submit, "safego.Go(") || !strings.Contains(submit, `SendNonUIMessage(text, "room", "")`) {
		t.Fatalf("chatRunner.Submit must run the Room turn on its own goroutine through the home chat:\n%s", submit)
	}
}

// P0-2 / P1-5: the replay on demand (the frontend's mount) opens with
// fleet_reset, carries the whole fleet and ends with fleet_replay_done; Detach
// announces a lone reset; a fleet attached later opens with the reset too (two
// Rooms never merge: their cursors restart at 1).
func TestFleetReplayOnDemandAndResetOnDetach(t *testing.T) {
	hostWs := t.TempDir()
	rig := newRig(t, hostWs)
	rig.addHome(hostWs)
	rig.spawn("alice", "dev", t.TempDir())
	if _, err := rig.fleet.Say("alice", "hello from the old workspace"); err != nil {
		t.Fatalf("say: %v", err)
	}
	rig.attach()
	rig.sink.clear()

	rig.app.FleetReplay()
	types := rig.sink.types()
	if len(types) < 3 || types[0] != fleetReset || types[len(types)-1] != fleetReplayDone {
		t.Fatalf("FleetReplay must open with %s and end with %s, got %v", fleetReset, fleetReplayDone, types)
	}
	if first := rig.sink.of(fleetReset)[0]; first["replay"] != true || first["agent"] != nil {
		t.Fatalf("the opening reset = %v, want the replay flag and no agent", first)
	}
	var posts int
	for _, ty := range types {
		if ty == peers.EventRoomPost {
			posts++
		}
	}
	if posts < 2 {
		t.Errorf("FleetReplay carried %d room posts, want the whole Room", posts)
	}

	// Detach: the Room of the workspace that closed is gone - one reset, no
	// replay flag (nothing follows), no done frame.
	rig.sink.clear()
	rig.app.fleet.Detach()
	types = rig.sink.types()
	if len(types) != 1 || types[0] != fleetReset {
		t.Fatalf("Detach must emit exactly one %s, got %v", fleetReset, types)
	}
	if reset := rig.sink.of(fleetReset)[0]; reset["replay"] != nil {
		t.Fatalf("the reset of a detach must not promise a replay: %v", reset)
	}

	// Without a fleet the on-demand replay clears the view the same way.
	rig.sink.clear()
	rig.app.FleetReplay()
	if types = rig.sink.types(); len(types) != 1 || types[0] != fleetReset {
		t.Fatalf("FleetReplay without a fleet = %v, want one reset", types)
	}

	// Another workspace's fleet: its Attach opens with the reset again.
	other := newRig(t, t.TempDir())
	other.addHome(t.TempDir())
	other.app.fleet.Attach(other.fleet)
	types = other.sink.types()
	if len(types) < 2 || types[0] != fleetReset || types[len(types)-1] != fleetReplayDone {
		t.Fatalf("Attach must open with %s and end with %s, got %v", fleetReset, fleetReplayDone, types)
	}
}

// P1-4: the dialog learns up front that nothing can be spawned here; a spawn
// still answers the builder's reason (the dialog shows it inline).
func TestFleetCapabilitiesSayNoSpawn(t *testing.T) {
	if desktopCanSpawn {
		t.Fatalf("desktopCanSpawn: desktopPeerBuilder cannot build another agent yet - flip this test with it")
	}
	rig := newRig(t, t.TempDir())
	rig.addHome(t.TempDir())
	if caps := rig.app.FleetCapabilities(); caps.CanSpawn {
		t.Fatalf("capabilities = %+v, want CanSpawn false", caps)
	}
	_, err := desktopPeerBuilder(chatRunner{}, t.TempDir())(peers.AgentSpec{Name: "carol", Role: "dev", Workspace: t.TempDir()})
	if err != errNoPeerBuilder {
		t.Fatalf("builder err = %v, want %v", err, errNoPeerBuilder)
	}
}

// A registry that already exists when startFleet runs (the session was resumed
// first) gets the tools right away, not only on the next InitAgent.
func TestStartFleetRegistersPeersToolsOnAnExistingRegistry(t *testing.T) {
	src, err := os.ReadFile("fleet_host.go")
	if err != nil {
		t.Fatalf("read fleet_host.go: %v", err)
	}
	startFleet := goFuncBody(string(src), "func (a *App) startFleet(")
	if !strings.Contains(startFleet, "chat.Registry()") || !strings.Contains(startFleet, "chat.OnRegistryBuilt = ") {
		t.Fatalf("startFleet must register the tools on the live registry and hook every rebuild:\n%s", startFleet)
	}
}
