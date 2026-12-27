package main

// fleet_host.go - the desktop as a fleet host (peer-agents US7 / US2b).
// The desktop process embeds one ggcode runtime, the home agent's
// ChatBridge. startFleet opens the Room of that workspace (~/.ggcode/rooms/
// <workspace-key>, shared with a TUI session on the same workspace),
// registers the ChatBridge as the roster's "home" agent, restores the roster
// the TUI persisted and hands the fleet to the AgentBridge, which forwards
// its frames to the frontend.
//
// What this host cannot do yet is build the runtime of another agent: the
// ChatBridge binds to the process-global config and cwd, so a second one in
// the same process is not safe. The builder says so for every non-home spec
// (a restored agent shows "unavailable" with that reason, a spawn from the
// dialog returns it as the error text) until wailskit grows a
// workspace-scoped bridge.

import (
	"errors"
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/desktop/wailskit"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/peers"
)

// defaultTalkGuard is the conversation guard of the TUI host (agents.talkGuard).
const defaultTalkGuard = 6

// errNoPeerBuilder is the builder's answer for every agent but home.
var errNoPeerBuilder = errors.New("the desktop process cannot build another agent's runtime yet; start it from a ggcode TUI session on this workspace")

// chatRunner adapts the home agent's ChatBridge to peers.Runner: a Room wake
// is a normal turn of the desktop runtime (shown in its panel as a message
// from the Room), steering when a turn runs; its lifetime is the process.
type chatRunner struct {
	chat *wailskit.ChatBridge
}

var _ peers.Runner = chatRunner{}
var _ peers.SessionReporter = chatRunner{}

func (r chatRunner) Submit(text string) error {
	if r.chat == nil {
		return errors.New("home runtime not ready")
	}
	return r.chat.SendNonUIMessage(text, "room", "")
}

func (r chatRunner) Busy() bool { return r.chat != nil && r.chat.IsWorking() }

func (r chatRunner) Cancel() error {
	if r.chat != nil {
		r.chat.Cancel()
	}
	return nil
}

// Close is a no-op: the home agent's lifetime is the process.
func (r chatRunner) Close() error { return nil }

func (r chatRunner) SessionID() string {
	if r.chat == nil {
		return ""
	}
	return r.chat.CurrentSessionID()
}

// homeSessionID is the session the home runtime runs ("" without a runtime).
func homeSessionID(chat *wailskit.ChatBridge) string {
	if chat == nil {
		return ""
	}
	return chat.CurrentSessionID()
}

// startFleet builds the fleet of workDir around the running ChatBridge and
// connects it to the bridge. A failure is logged and the desktop keeps its
// single-agent experience (every fleet action then answers errNoFleet).
func (a *App) startFleet(workDir string, chat *wailskit.ChatBridge) {
	fleet, err := peers.NewFleet(peers.FleetConfig{HostWorkspace: workDir, TalkGuard: defaultTalkGuard})
	if err != nil {
		debug.Log("desktop", "fleet: open room of %s: %v (running without a fleet)", workDir, err)
		return
	}
	store, err := openSessionStore()
	if err != nil {
		debug.Log("desktop", "fleet: session store: %v (spawns resolve workspaces without sessions)", err)
	}
	home := chatRunner{chat: chat}
	fleet.ResolveSpec = func(spec peers.AgentSpec) (peers.AgentSpec, error) {
		if store == nil {
			return resolveSpecWithoutStore(spec, workDir)
		}
		return resolveSpawnSpec(store, spec, workDir)
	}
	fleet.Build = desktopPeerBuilder(home, workDir)
	// The roster a TUI session persisted for this workspace: its agents come
	// back as unavailable (nothing here can run them), "home" binds to the
	// live runtime. Restore persists what it re-adds, so nothing is lost.
	if err := fleet.Restore(); err != nil {
		debug.Log("desktop", "fleet: restore roster: %v", err)
	}
	model := ""
	if cfg := wailskit.GetGlobalConfig(); cfg != nil {
		model = cfg.Model
	}
	if fleet.Home() == nil {
		homeAgent := &peers.Agent{Name: homeAgentName, Role: "main", Workspace: workDir, Model: model,
			SessionID: homeSessionID(chat), Home: true}
		if err := fleet.Add(homeAgent, home); err != nil {
			debug.Log("desktop", "fleet: register home: %v", err)
		}
	} else {
		fleet.SetAgentModel(homeAgentName, model)
		fleet.SetAgentSession(homeAgentName, homeSessionID(chat))
	}
	a.fleet.Attach(fleet)
}

// desktopPeerBuilder is the fleet's peers.Builder: the home agent binds to
// the running runtime, the Room agent belongs to the session hosting the
// Room, and nobody else can be built here yet.
func desktopPeerBuilder(home chatRunner, workDir string) peers.Builder {
	return func(spec peers.AgentSpec) (peers.Runner, error) {
		switch {
		case spec.Home:
			return home, nil
		case spec.Role == peers.RoleRoom:
			return nil, fmt.Errorf("the Room agent runs in the ggcode session that hosts this Room (%s)", workDir)
		}
		return nil, errNoPeerBuilder
	}
}

// resolveSpecWithoutStore settles a spawn without a session store: no
// workspace means the host's, a relative one is relative to it; a named
// session cannot be resolved.
func resolveSpecWithoutStore(spec peers.AgentSpec, hostWs string) (peers.AgentSpec, error) {
	if spec.Role == peers.RoleRoom {
		spec.Workspace = hostWs
		return spec, nil
	}
	if strings.TrimSpace(spec.SessionID) != "" {
		return spec, errors.New("session store unavailable: pick a workspace instead of a session")
	}
	ws, err := resolveSpawnWorkspace(hostWs, spec.Workspace)
	if err != nil {
		return spec, err
	}
	if ws == "" {
		ws = hostWs
	}
	spec.Workspace = ws
	return spec, nil
}

// setFleetSource connects the bridge to a fleet built elsewhere (a host that
// owns several runtimes); nil detaches. The desktop's own fleet is replaced.
func (a *App) setFleetSource(src FleetSource) {
	if src == nil {
		a.fleet.Detach()
		return
	}
	a.fleet.Attach(src)
}
