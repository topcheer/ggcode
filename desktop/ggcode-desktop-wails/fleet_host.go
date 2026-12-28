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
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/desktop/wailskit"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/session"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// defaultTalkGuard is the conversation guard of the TUI host (agents.talkGuard).
const defaultTalkGuard = 6

// errNoPeerBuilder is the builder's answer for every agent but home.
var errNoPeerBuilder = errors.New("the desktop process cannot build another agent's runtime yet; start it from a ggcode TUI session on this workspace")

// desktopCanSpawn reports whether this process can build the runtime of
// another agent (desktopPeerBuilder). False until wailskit grows a
// workspace-scoped bridge: FleetCapabilities hands it to the spawn dialog, which
// says so up front instead of failing after the whole form.
const desktopCanSpawn = false

// FleetCapabilities is what the desktop host can do for the fleet.
type FleetCapabilities struct {
	// CanSpawn: a spawn from the dialog can build the newcomer's runtime here.
	CanSpawn bool `json:"canSpawn"`
}

// FleetCapabilities answers the frontend before it opens the spawn dialog.
func (a *App) FleetCapabilities() FleetCapabilities {
	return FleetCapabilities{CanSpawn: desktopCanSpawn}
}

// chatRunner adapts the home agent's ChatBridge to peers.Runner: a Room wake
// is a normal turn of the desktop runtime (shown in its panel as a message
// from the Room, steering when a turn runs); its lifetime is the process.
type chatRunner struct {
	chat  *wailskit.ChatBridge
	fleet *peers.Fleet
}

var _ peers.Runner = chatRunner{}
var _ peers.SessionReporter = chatRunner{}

// Submit starts the turn of a Room wake in the home chat. The turn itself runs
// on its own goroutine: SendNonUIMessage returns when the turn ends, and the
// fleet calls Submit on the path of the human's post (outside its lock) -
// blocking here would hold that post's fleet frames back until the home agent
// finished answering. A turn error marks home failed in the roster, as the
// fleet does for a refused Submit; the home chat shows it on its own.
func (r chatRunner) Submit(text string) error {
	if r.chat == nil {
		return errors.New("home runtime not ready")
	}
	safego.Go("desktop-room-wake", func() {
		if err := r.chat.SendNonUIMessage(text, "room", ""); err != nil && !errors.Is(err, context.Canceled) {
			debug.Log("desktop", "fleet: home wake: %v", err)
			if r.fleet != nil {
				r.fleet.Fail(homeAgentName, err.Error())
			}
		}
	})
	return nil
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
	home := chatRunner{chat: chat, fleet: fleet}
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
	// The home agent gets the Room/fleet tools too (it is a main agent), the
	// calls of the TUI's registerPeersToolsFor: without room_say a Room post
	// wakes home, whose prompt says "answer with room_say", into a registry
	// that has none - the Room never got a reply. The runtime rebuilds its
	// registry on every InitAgent (after startup here, then per /clear or
	// session switch), so the hook re-adds them each time; a registry that
	// exists already (the session was resumed first) gets them now.
	if chat != nil {
		if reg := chat.Registry(); reg != nil {
			_ = registerHomeFleetTools(reg, fleet, store)
		}
		chat.OnRegistryBuilt = func(reg *toolpkg.Registry) { _ = registerHomeFleetTools(reg, fleet, store) }
	}
	// Wakes are mirrored into the woken agent's ring as the TUI does, so its
	// panel, peer_context and the clients see them; the wake itself is a turn
	// of the home runtime (chatRunner.Submit) whose reply reaches the Room
	// through room_say.
	fleet.OnWake = fleetWakeMirror(fleet)
	// A slash typed in the Room composer runs on the home runtime's chat (the
	// desktop's home shell): its answer - a dialog, a panel, a URL - appears
	// there, so the UI opens that chat (room view audit 2026-12-28: the text
	// used to be posted to the Room and the host LLM read the command).
	a.fleet.SetCommandFn(func(text string) (bool, error) {
		if chat == nil {
			return false, fmt.Errorf("chat not available")
		}
		if err := chat.SendMessage(text); err != nil {
			return false, err
		}
		return true, nil
	})
	a.fleet.Attach(fleet)
}

// registerHomeFleetTools registers the Room/fleet tools and the file claims
// for the home agent on one of its registries (the two calls of the TUI's
// registerPeersToolsFor, cmd/ggcode/fleet_ui.go). A failure is logged and
// returned: the runtime keeps its core tools, the Room stays one-way for that
// registry.
func registerHomeFleetTools(reg *toolpkg.Registry, fleet *peers.Fleet, store *session.JSONLStore) error {
	var sessions toolpkg.SessionLister
	if store != nil {
		sessions = store
	}
	if err := toolpkg.RegisterPeersTools(reg, fleet, homeAgentName, sessions); err != nil {
		debug.Log("desktop", "fleet: home peers tools: %v", err)
		return err
	}
	if err := toolpkg.RegisterClaimsTools(reg, fleet.Claims(), homeAgentName); err != nil {
		debug.Log("desktop", "fleet: home claims tools: %v", err)
		return err
	}
	return nil
}

// fleetWakeMirror is the fleet's OnWake for the desktop (the TUI's): the wake
// text lands in the woken agent's ring as a prompt item - the human's words,
// not the agent's - so its panel, peer_context and the clients see it.
func fleetWakeMirror(fleet *peers.Fleet) func(*peers.Agent, string) {
	return func(a *peers.Agent, text string) {
		fleet.RecordPrompt(a.Name, text)
	}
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
