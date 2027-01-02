package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	imagepkg "github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/provider"
	"time"

	"github.com/topcheer/ggcode/internal/memreclaim"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/session"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/util"
)

// homeAgentName is the roster name of the agent the process was started with.
const homeAgentName = "home"

// roomTools is the allowlist of the Room agent (the Room's host): it routes,
// answers, spawns and plans; it never edits files or runs commands. lanchat
// is in for its read actions (list, history): a question about who is on
// the LAN is answered by the host, not routed to members (the guard in
// fleet_lan.go still refuses its outbound actions).
var roomTools = []string{"room_say", "room_history", "room_subscribe", "session_search", "fleet_summary",
	"agent_spawn", "agent_close", "peer_ask", "peer_context", "plan_", "task_", "lanchat"}

// fleetUI is the TUI side of the fleet: the screen switcher between the Room
// view and the agent panels, the fleet keys (Alt+R) and the slash commands
// (/agent, /all, /continue, /room). With one agent nothing changes: the home
// panel is the landing screen and the Room stays in the background.
type fleetUI struct {
	app        *opentui.App
	cfg        *config.Config
	screens    *tui2.Screens
	im         *fleetIM // nil without an IM manager; the relay follows Room mode on/off
	room       *tui2.RoomView
	roomFrame  *core.Node
	board      *tui2.BoardView
	boardFrame *core.Node
	// fleetLAN lists the remote members (LAN) after the local roster; nil
	// without LAN chat.
	fleetLAN *fleetLAN
	fleet    *peers.Fleet
	host     *peerHost
	theme    tui2.Theme

	mu      sync.Mutex
	panels  map[string]*tui2.Shell
	frames  map[string]*core.Node
	last    string          // the agent panel shown before the Room
	landing bool            // true while the Room is the landing screen (>= 2 agents)
	noticed map[string]bool // noticeOnce keys
	// roomPending: the Room is the landing screen but the switch was deferred
	// (a typed draft or an open dialog); retried on every refresh.
	roomPending bool
	// startingRoom guards the asynchronous host build of startRoom (UI
	// goroutine only): a second /room while it runs changes nothing.
	startingRoom bool
	// console is what the hidden home shell said while the human was in the
	// Room: the system rows of the process-level commands a Room composer
	// routed to it (/webui, /share, /et, "Switched model to") and the host
	// notices projected beside their toasts. Local to this TUI - never a
	// Room ring row, so the share credentials stay in the process. Newest
	// last, bounded to consoleMax lines; emptied by /room close.
	console []consoleLine

	// remoteEchoUntil bounds the window in which the home shell's output is
	// posted to the Room ring (redacted) instead of the local console: it
	// opens when a remote surface's Room composer ran a command, so the
	// browser or phone that typed it reads the answer (CommandFromRemote).
	// UI goroutine only.
	remoteEchoUntil time.Time
	// batches counts the add-agents batches in flight; while one runs
	// the per-agent join rows stay quiet (one card replaces them).
	batches int
	batch   *spawnBatch
}

// remoteEchoWindow is how long after a remote-issued command the home shell's
// output keeps flowing to the Room ring (a /webui prints its URL a moment
// after the submit returned).
const remoteEchoWindow = 20 * time.Second

type consoleLine struct {
	at   time.Time
	text string
}

// consoleMax bounds the Room stream's local console tail.
const consoleMax = 100

// talkGuardLimit is the conversation guard's limit in posts: off (0) by
// default - owner decision 2027-01-01: a Room of cooperating agents must not
// be silenced after six posts without the human ("这个限制让agents怎么协
// 作"). GGCODE_TALK_GUARD=<n> brings the guard back with n consecutive agent
// posts as its limit (peers.Guard, /continue lifts it).
func talkGuardLimit() int {
	n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GGCODE_TALK_GUARD")))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// startFleet wires the fleet into a running home shell: the fleet on the host
// workspace, the UI (screens, Room view, keys), the home agent and the roster
// restore. It returns the fleet (also stored in deps for the tools).
func startFleet(sh *tui2.Shell, ag *agent.Agent, cfg *config.Config, store session.Store, workingDir string, registry *toolpkg.Registry, deps *tui2RuntimeDeps, bypass bool) (*peers.Fleet, error) {
	fleet, err := peers.NewFleet(peers.FleetConfig{HostWorkspace: workingDir, TalkGuard: talkGuardLimit()})
	if err != nil {
		return nil, err
	}
	host := &peerHost{cfgFile: deps.configPath, bypass: bypass, app: sh.App(), fleet: fleet, deps: *deps, store: store}
	fleet.Build = host.build
	fleet.ResolveSpec = host.resolveSpec
	ui := newFleetUI(sh.App(), fleet, host, cfg)
	host.ui = ui
	host.homeShell = func() *tui2.Shell { return sh }
	// The home panel is a panel like the others: once the Room is the landing
	// screen (two agents or more) it stays reachable - Alt+R, Enter on its
	// row - instead of being the hidden screen under it.
	if root := sh.MountRoot(); root != nil && root != sh.App().Root() {
		ui.RegisterAgent(homeAgentName, root, sh)
	}
	// The working clock (m:ss on a working row) ticks once a second while
	// any agent works; a refresh is cheap and skips when nothing changes.
	safego.Go("fleet.ui.clock", func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for range tick.C {
			if ui.anyWorking() {
				ui.refreshAsync()
			}
		}
	})
	// The keyboard never stays nowhere: a dialog or a toast going away can
	// leave the app with nothing focused while the human types (UX journeys
	// 2026-12-29: Alt+R back to the Room after /webui, and the first
	// keystrokes went nowhere until a Tab). Twice a second a screen without
	// any focused element gives its composer the keyboard; a focus the human
	// chose (the agents list, the sidebar filter) is left alone.
	safego.Go("fleet.ui.focus", func() {
		tick := time.NewTicker(500 * time.Millisecond)
		defer tick.Stop()
		for range tick.C {
			ui.app.Post(ui.ensureFocus)
		}
	})
	fleet.Notice = func(text string) { ui.notice(text) }
	// Join notices read the way the agents column does ("." / "./.ggcode/
	// worktrees/x"), not as absolute temp paths wrapping the Room stream.
	fleet.FormatWorkspace = func(ws string) string { return displayWorkspace(fleet.HostWorkspace(), ws) }
	// The fleet's notices (joined, left, restored ...) go through the same
	// catalog as the Room view: the home shell's live language, else the
	// configured one (owner question 2026-12-29).
	fleet.Translate = ui.tr
	// The home shell's process-level output (unredacted, local only) is shown
	// in the Room stream: a /webui, /share or /et typed in the Room runs on
	// the home panel, which is hidden, so its answer would be invisible there.
	sh.SetConsoleMirror(func(text string) { ui.consoleLine(text) })
	// fleet_im hook (peer-agents US9): the bound IM chat is the Room for the
	// human - one relay per process on the IM manager, fed from the fleet sink
	// below. nil without an IM manager: nothing can be bound, nothing changes.
	var fim *fleetIM
	if deps.imMgr != nil {
		fim = newFleetIM(deps.imMgr, fleet, host, ui)
		ui.im = fim
	}
	// Client events (#11): one fleet sink feeds every client of the process -
	// the hosted WebUI (frames to each browser, (re)connect replay after a
	// cursor, room_post / fleet_focus actions) and the mobile share (the
	// tunnel frames the subagent_* events travel through). Installed before
	// the first Add / Restore: newFleetUI set OnChange just above and the
	// sink chains it, so the chain is never written while a change runs.
	if deps.webuiSrv != nil {
		deps.webuiSrv.SetFleetSource(fleet)
		// A slash typed in a browser's Room composer runs on the host as in the
		// TUI (fleet commands, then the home shell) - never a prompt for the
		// Room host LLM; the answer comes back as Room rows.
		deps.webuiSrv.SetFleetCommandFn(func(text string) error { return ui.CommandFromRemote("webui", text) })
	}
	// LAN relay of the Room (design §3.7, addressed only): with a Room host,
	// a LAN message addressed to our agent enters the Room and the Room's
	// answer goes back to its sender; the roster rides our presence so a peer
	// knows which agent to address. nil without LAN chat: the legacy path stays.
	deps.fleetLAN = newFleetLAN(deps.lanchat, fleet)
	if deps.fleetLAN != nil {
		// A seat's set_identity renames it everywhere at once (seat ids): the
		// panel's dialog titles follow through the seat's label.
		deps.fleetLAN.onSeatIdentity = func(seat string) {
			name := fleet.SeatName(seat)
			sh.App().Post(func() {
				if s := host.seat(name); s != nil && s.shell != nil {
					s.shell.SetAgentLabel(fleet.SeatID(name))
				}
			})
		}
		// The Room and the seat's LAN identity share one name: a /nick or
		// set_identity change renames the Room (/room setname sets both).
		deps.lanchat.SetOnSelfNick(func(name string) {
			if err := fleet.SetRoomName(name); err != nil {
				debug.Log("fleet", "room name after nick change: %v", err)
			}
		})
		// Roster changes (spawn, close, restore, a status flip) re-announce
		// the agents; chained behind the UI refresh newFleetUI installed.
		prev := fleet.OnChange
		fleet.OnChange = func() {
			if prev != nil {
				prev()
			}
			deps.fleetLAN.publishRoster()
		}
		deps.fleetLAN.publishRoster()
	}
	// Mobile share (#19): a broker created later (the /share command) is
	// wired when it appears; one that exists now (online mode) right away.
	deps.onShareBroker = host.wireFleetTunnel
	host.wireFleetTunnel(deps.shareBroker())
	ui.fleetLAN = deps.fleetLAN
	fleet.SetEventSink(func(ev peers.FleetEvent) {
		if deps.webuiSrv != nil {
			deps.webuiSrv.EmitFleetEvent(ev)
		}
		if deps.shareBroker != nil {
			// The whole frame, cursor and timestamp included: the phone
			// resumes after that cursor (tasks.md #19). A broker that just
			// appeared gets the fleet faces first.
			if br := host.tunnelBroker(); br != nil {
				br.PushFleetFrame(ev)
			}
		}
		if fim != nil {
			fim.onFleetEvent(ev) // fleet_im hook
		}
	})
	host.registerPeersTools = func(reg *toolpkg.Registry, f *peers.Fleet, agentName string) error {
		return registerPeersToolsFor(reg, f, agentName, store)
	}
	deps.fleet = fleet
	deps.fleetUI = ui
	deps.observeSeats = host.observeSeats

	home := &peers.Agent{Name: homeAgentName, Role: "main", Workspace: workingDir, Model: cfg.Model, Home: true,
		SessionID: ag.SessionID(), Status: peers.StatusIdle, Ring: peers.NewRing(peers.DefaultRingSize)}
	if err := fleet.Add(home, homeSeat{shell: func() *tui2.Shell { return sh }}); err != nil {
		debug.Log("peers", "home agent registration: %v", err)
	}
	// The home agent's session is the live one once the backend activates it.
	fleet.SetAgentSession(homeAgentName, ag.SessionID())
	// The home agent gets the Room/fleet tools too (it is a main agent).
	if registry != nil {
		if err := host.registerPeersTools(registry, fleet, homeAgentName); err != nil {
			debug.Log("peers", "home fleet tools: %v", err)
		}
	}
	// Wakes are mirrored into the agent's ring so the agents list and
	// peer_context show them (and the clients, as an agent_text item).
	fleet.OnWake = func(a *peers.Agent, text string) {
		// The wake text is the human's prompt: clients show it as one.
		fleet.RecordPrompt(a.Name, text)
	}

	// The roster restore builds full runtimes (seconds each): off the UI
	// thread, the shells mount through app.Post.
	safego.Go("fleet.restore", func() {
		if err := fleet.Restore(); err != nil {
			debug.Log("peers", "roster restore: %v", err)
		}
		ui.refreshAsync()
	})
	return fleet, nil
}

// tr translates a fixed UI string for the human: the home shell's catalog
// (the live language) when there is one, else the configured language, else
// the key verbatim.
func (ui *fleetUI) tr(text string) string {
	if ui == nil {
		return text
	}
	if ui.host != nil && ui.host.homeShell != nil {
		if sh := ui.host.homeShell(); sh != nil {
			return sh.TrUI(text)
		}
	}
	if ui.cfg != nil {
		return tui2.TrUILang(ui.cfg.Language, text)
	}
	return text
}

// trf localizes a format string and fills it in.
func (ui *fleetUI) trf(format string, args ...any) string {
	return fmt.Sprintf(ui.tr(format), args...)
}

func newFleetUI(app *opentui.App, fleet *peers.Fleet, host *peerHost, cfg *config.Config) *fleetUI {
	themeName := strings.TrimSpace(cfg.UI.Theme)
	if envTheme := strings.TrimSpace(os.Getenv("GGCODE_TUI_THEME")); envTheme != "" {
		themeName = envTheme
	}
	theme, _ := tui2.ThemeByName(themeName)
	ui := &fleetUI{
		app:     app,
		cfg:     cfg,
		fleet:   fleet,
		host:    host,
		theme:   theme,
		panels:  map[string]*tui2.Shell{},
		frames:  map[string]*core.Node{},
		noticed: map[string]bool{},
	}
	ui.room = tui2.NewRoomView(tui2.RoomViewOptions{
		App:   app,
		Tr:    ui.tr,
		Theme: &theme,
		OnSay: ui.onSay,
		// A submit with pasted images (Ctrl+V): the post carries them.
		OnSayImages:    ui.onSayImages,
		AttachmentsDir: func() string { return imagepkg.AttachmentsDir(fleet.RoomDir()) },
		// An answer prefilled from a card is threaded under the card's row.
		OnReply: ui.onReply,
		// The Room composer completes commands like a panel's: the home
		// shell's suggestions (names, then the fleet's argument words).
		OnSlashSuggest: func(text string) []tui2.SlashSuggestion {
			if host.homeShell == nil {
				return nil
			}
			sh := host.homeShell()
			if sh == nil {
				return nil
			}
			return sh.SlashSuggest(text)
		},
		OnOpenAgent: func(name string) {
			app.Post(func() { ui.ShowAgent(name) })
		},
		// The view arms the first x (再按 x 关闭): the second press is the
		// confirmation, so it closes a working agent with force.
		OnCloseAgent: func(name string) { app.Post(func() { ui.closeAgent(name, true) }) },
		OnCatchUp:    func() { app.Post(ui.catchUp) },
		OnToggle:     func() { app.Post(ui.toggle) },
		OnBoard:      func() { app.Post(ui.ToggleBoard) },
		// The + on the AGENTS title row (and Alt+A): pick old sessions
		// across directories, they join as agents.
		OnAddAgents: ui.openAddAgents,
	})
	ui.roomFrame = ui.room.Frame()
	ui.screens = tui2.NewScreens(app)
	ui.screens.Register(ui.roomFrame)
	km := app.Keymap()
	km.Bind("alt+r", "fleet.room")
	km.On("fleet.room", func() { app.Post(ui.toggle) })
	// Alt+N on the Room opens the add-agents picker (Alt+A is the agents
	// panel's; the focused composer
	// would swallow an unbound Alt+key before the Room's own handler saw
	// it - UX journey 2026-12-29); on the Board it does nothing.
	km.Bind("alt+n", "fleet.addAgents")
	km.On("fleet.addAgents", func() {
		app.Post(func() {
			if ui.screens.Current() == ui.roomFrame {
				ui.openAddAgents()
			}
		})
	})
	fleet.OnChange = func() {
		// The host runs every agent's runtime in this process: the GC knobs
		// ApplyGCDefaults sized for one seat must follow the roster.
		memreclaim.HostSeats(len(fleet.Agents()))
		ui.refreshAsync()
	}
	// One focus for every surface: a client (browser, phone) that looks at an
	// agent moves the TUI there too, as the TUI's focus moves the clients
	// (UX journey 2026-12-29: the browser's panel click was undone by the
	// next snapshot mirroring the TUI's Room). The TUI's own focus changes
	// arrive here too and find the screen already shown, so nothing loops.
	fleet.OnFocusChange = func(name string) { app.Post(func() { ui.followFocus(name) }) }
	// Every removal path (the agent_close tool, Room host pruning) releases
	// the seat and panel, not only the human's /agent close.
	fleet.OnRetired = func(name string) {
		ui.app.Post(func() {
			ui.retirePanel(name)
			if ui.last == name {
				ui.last = ""
			}
			ui.refresh()
		})
	}
	return ui
}

// RegisterAgent mounts an agent panel (hidden) on the shared App.
func (ui *fleetUI) RegisterAgent(name string, frame *core.Node, sh *tui2.Shell) {
	ui.registerCompletions(sh)
	if sh != nil && frame != nil && sh.MountRoot() != frame {
		// A panel shell mounted anywhere else (the App root, when its
		// FrameHost was nil) can never be hidden: it draws over every screen.
		debug.Log("peers", "panel %s: shell is not mounted on its own frame", name)
	}
	ui.mu.Lock()
	ui.panels[name] = sh
	ui.frames[name] = frame
	ui.mu.Unlock()
	ui.screens.Register(frame)
	// A mounted panel never runs Shell.Run, which is where the home shell's
	// ambient provider usage probe starts; without this the sidebar of every
	// seat showed no usage block at all (owner report 2027-01-02). Idempotent
	// with Run's own start on the home panel, in either order.
	if sh != nil {
		sh.StartSidebarUsage()
	}
}

func (ui *fleetUI) panel(name string) (*tui2.Shell, *core.Node, bool) {
	ui.mu.Lock()
	defer ui.mu.Unlock()
	sh, ok := ui.panels[name]
	if !ok {
		return nil, nil, false
	}
	return sh, ui.frames[name], true
}

// IsLanding reports whether the Room is the landing screen (two or more agents).
func (ui *fleetUI) IsLanding() bool {
	ui.mu.Lock()
	defer ui.mu.Unlock()
	return ui.landing
}

// ShowRoom makes the Room the visible screen.
func (ui *fleetUI) ShowRoom() {
	ui.screens.Show(ui.roomFrame)
	ui.room.Focus()
	// As in ShowAgent: whatever the screen change clears synchronously after
	// this, the Room composer keeps the keyboard (UX journey 2026-12-29: after
	// Alt+R back from a panel the first keystrokes went nowhere until a Tab).
	ui.app.Post(func() {
		if ui.screens.Current() == ui.roomFrame {
			ui.room.Focus()
		}
	})
	ui.setFocus("")
	ui.refresh()
}

// ShowRoomAt is ShowRoom for the sidebar Room block's Unread row: firstUnread
// selects the first seat with unread output in the Room's AGENTS list (the
// closest the Room comes to "positioned at the unread": the unread count is a
// seat's unseen output, read in that seat's panel).
func (ui *fleetUI) ShowRoomAt(firstUnread bool) {
	ui.ShowRoom()
	if firstUnread {
		ui.room.SelectFirstUnread()
	}
}

// ShowApprovals opens the panel of the first seat with pending approvals (the
// sidebar Room block's Approvals row): a hidden panel keeps its approval
// dialogs queued until it is shown, so showing it raises the first one
// (ShowAgent -> ResumeApprovals).
func (ui *fleetUI) ShowApprovals() {
	for _, a := range ui.fleet.Agents() {
		if a.Approvals > 0 {
			ui.ShowAgent(a.Name)
			return
		}
	}
}

// ShowAgent makes the agent's panel the visible screen and marks the Room
// read for it. The agent may be named by its roster name or by the id the
// Room shows for it (its seat id).
func (ui *fleetUI) ShowAgent(id string) {
	name := ui.fleet.SeatName(id)
	sh, frame, ok := ui.panel(name)
	if !ok {
		ui.notice(ui.trf("agent %s has no panel to show", id))
		return
	}
	ui.last = name
	ui.mu.Lock()
	ui.roomPending = false
	ui.mu.Unlock()
	ui.screens.Show(frame)
	sh.BindKeys()
	sh.FocusComposer()
	// Whatever the screen change clears synchronously after this (a seat
	// release, a layer closing), the shown panel's composer keeps the keyboard
	// (UX journey 2026-12-29: after /room close the first keystrokes went
	// nowhere until a Tab).
	ui.app.Post(func() {
		if ui.screens.Current() == frame {
			sh.FocusComposer()
		}
	})
	// Approvals queued while the panel was hidden open now (one at a time).
	sh.ResumeApprovals()
	// The panel's sidebar describes this seat from its first visible frame: a
	// shown panel whose usage probe landed nothing yet probes now (the token
	// stat rows are drawn from the live backend counters anyway).
	sh.PanelShown()
	ui.fleet.Room().MarkRead(name)
	ui.fleet.SetUnread(name, 0)
	ui.setFocus(name)
	ui.refresh()
}

// ShowBoard shows the Board (plans, tasks, the human's acceptance actions);
// Alt+B / Alt+B again or the back action return to the previous screen.
func (ui *fleetUI) ShowBoard() {
	if ui.board == nil {
		ui.board = tui2.NewBoardView(tui2.BoardViewOptions{
			Tr:  ui.tr,
			App: ui.app, Theme: &ui.theme,
			OnAccept:   ui.boardAccept,
			OnReopen:   ui.boardReopen,
			OnReassign: ui.boardReassign,
			OnDropPlan: ui.boardDropPlan,
			OnDelegate: ui.boardDelegate,
			OnBack:     func() { ui.app.Post(ui.boardBack) },
		})
		ui.boardFrame = ui.board.Frame()
		ui.screens.Register(ui.boardFrame)
	}
	if cur := ui.screens.Current(); cur != ui.boardFrame && cur != ui.roomFrame {
		if name := ui.panelNameOf(cur); name != "" {
			ui.last = name
		}
	}
	ui.refreshBoard()
	ui.screens.Show(ui.boardFrame)
	ui.board.Focus()
	ui.setFocus("")
}

// ToggleBoard is the Alt+B action of every panel's Shell (a global chord, so
// it fires with the Board on screen too): show the Board, or - when it is
// the current screen - leave it the way its own Alt+B does.
func (ui *fleetUI) ToggleBoard() {
	if ui.boardFrame != nil && ui.screens.Current() == ui.boardFrame {
		ui.boardBack()
		return
	}
	ui.ShowBoard()
}

// boardBack returns from the Board to the Room (landing) or the last panel.
func (ui *fleetUI) boardBack() {
	if ui.landing {
		ui.ShowRoom()
		return
	}
	if ui.last != "" {
		ui.ShowAgent(ui.last)
		return
	}
	ui.ShowRoom()
}

// panelNameOf maps a shown frame back to its agent name ("" for none).
func (ui *fleetUI) panelNameOf(frame *core.Node) string {
	ui.mu.Lock()
	defer ui.mu.Unlock()
	for name, f := range ui.frames {
		if f == frame {
			return name
		}
	}
	return ""
}

// refreshBoard pushes the plans and the roster ids into the Board view: the
// plans as the human reads them (owners and coordinators by their seat ids;
// the Board keeps the roster names), the agents list as the ids to reassign
// to (boardReassign resolves them back).
func (ui *fleetUI) refreshBoard() {
	if ui.board == nil {
		return
	}
	snap := tui2.BoardSnapshot{Agents: []string{}}
	if b := ui.fleet.Board(); b != nil {
		for _, p := range b.Plans() {
			snap.Plans = append(snap.Plans, ui.displayPlan(p))
		}
	}
	for _, a := range ui.fleet.Agents() {
		if !a.IsRoom() {
			snap.Agents = append(snap.Agents, ui.fleet.SeatID(a.Name))
		}
	}
	ui.board.Update(snap)
}

// displayPlan is the plan as the Board view shows it: owners and the
// coordinator by their seat ids (what every surface shows), the rest as the
// Board holds it.
func (ui *fleetUI) displayPlan(p peers.Plan) peers.Plan {
	p.Coordinator = ui.fleet.SeatID(p.Coordinator)
	p.Tasks = append([]peers.Task(nil), p.Tasks...)
	for i := range p.Tasks {
		p.Tasks[i].Owner = ui.fleet.SeatID(p.Tasks[i].Owner)
	}
	return p
}

// boardPlan loads a plan with its current rev for a CAS action.
func (ui *fleetUI) boardPlan(planID string) (peers.Plan, bool) {
	b := ui.fleet.Board()
	if b == nil {
		return peers.Plan{}, false
	}
	p, err := b.Plan(planID)
	if err != nil {
		ui.board.SetMessage(err.Error())
		return peers.Plan{}, false
	}
	return p, true
}

// boardResult reports a Board action's outcome and refreshes the Board, the
// Room and the clients.
func (ui *fleetUI) boardResult(err error, ok string) {
	if err != nil {
		ui.board.SetMessage(err.Error())
		return
	}
	if ui.board != nil {
		ui.board.SetMessage(ok)
	}
	ui.fleet.BoardChanged()
	ui.refreshBoard()
	ui.refresh()
}

// boardAccept accepts a delivered task on the human's behalf.
func (ui *fleetUI) boardAccept(planID, taskID string) {
	p, ok := ui.boardPlan(planID)
	if !ok {
		return
	}
	_, err := ui.fleet.Board().AcceptTask(planID, p.Rev, taskID, peers.Human, "")
	ui.boardResult(err, "accepted "+taskID)
}

// boardReopen reopens a task with the human's note. The note is for the
// owner: without the row the owner never learned its delivered task was
// reopened and the task sat active with nobody working on it (Room audit
// 2027-01-01, P3). Posted as the human - a human action, so the guard
// resets - the mention wakes the owner with the note and IM relays it.
func (ui *fleetUI) boardReopen(planID, taskID, note string) {
	p, ok := ui.boardPlan(planID)
	if !ok {
		return
	}
	owner := ""
	for _, t := range p.Tasks {
		if t.ID == taskID {
			owner = t.Owner
		}
	}
	if _, err := ui.fleet.Board().ReopenTask(planID, p.Rev, taskID, peers.Human, note); err != nil {
		ui.boardResult(err, "")
		return
	}
	if owner != "" {
		if _, err := ui.fleet.HumanSay(ui.trf("@%s task %s was reopened by the human (plan %s): %s", ui.fleet.SeatID(owner), taskID, p.Subject, note)); err != nil {
			ui.notice(err.Error())
		}
	}
	ui.boardResult(nil, "reopened "+taskID)
}

// boardReassign hands a task to another agent and wakes it with a mention. The
// owner comes from the Board view's list - a seat id - and resolves to the
// roster name the Board keeps.
func (ui *fleetUI) boardReassign(planID, taskID, owner string) {
	p, ok := ui.boardPlan(planID)
	if !ok {
		return
	}
	owner = ui.fleet.SeatName(owner)
	var title string
	var deps []string
	for _, t := range p.Tasks {
		if t.ID == taskID {
			title, deps = t.Title, t.DependsOn
		}
	}
	if _, _, err := ui.fleet.Board().AssignTask(planID, p.Rev, taskID, title, owner, deps); err != nil {
		ui.boardResult(err, "")
		return
	}
	_, _ = ui.fleet.Say(peers.Human, ui.trf("@%s task %s is reassigned to you (plan %s)", ui.fleet.SeatID(owner), title, p.Subject))
	ui.boardResult(nil, "reassigned "+taskID+" to "+ui.fleet.SeatID(owner))
}

// boardDropPlan drops the selected task's plan.
func (ui *fleetUI) boardDropPlan(planID string) {
	p, ok := ui.boardPlan(planID)
	if !ok {
		return
	}
	_, err := ui.fleet.Board().DropPlan(planID, p.Rev)
	ui.boardResult(err, "dropped "+p.Subject)
}

// boardDelegate hands the plan's acceptance to its coordinator.
func (ui *fleetUI) boardDelegate(planID string) {
	p, ok := ui.boardPlan(planID)
	if !ok {
		return
	}
	_, err := ui.fleet.Board().SetAcceptance(planID, p.Rev, "coordinator")
	ui.boardResult(err, "acceptance delegated to "+ui.fleet.SeatID(p.Coordinator))
}

// setFocus tells the fleet (and through it the clients) which agent the human
// looks at now; the panel-less Room is "".
func (ui *fleetUI) setFocus(name string) {
	if err := ui.fleet.SetFocus(name); err != nil {
		debug.Log("peers", "focus %q: %v", name, err)
	}
}

func (ui *fleetUI) toggle() {
	if ui.screens.Current() == ui.boardFrame && ui.boardFrame != nil {
		ui.boardBack()
		return
	}
	if ui.screens.Current() == ui.roomFrame {
		if ui.last != "" {
			ui.ShowAgent(ui.last)
			return
		}
		ui.ShowAgent(homeAgentName)
		return
	}
	ui.ShowRoom()
}

// Command handles the fleet slash commands from any composer. It returns
// false for commands it does not own.
func (ui *fleetUI) Command(text string) bool {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return false
	}
	cmd := strings.ToLower(fields[0])
	arg := strings.TrimSpace(text[len(fields[0]):])
	switch {
	case cmd == "/room":
		ui.roomCommand(arg)
		return true
	case cmd == "/continue":
		// Lifts the guard and re-wakes the agents whose posts it refused
		// (loop.go): the stalled conversation resumes, nobody keeps waiting.
		ui.fleet.Continue()
		ui.notice(ui.tr("Conversation limit lifted; agents may speak again"))
		return true
	case cmd == "/all":
		if arg == "" {
			ui.notice(ui.tr("Usage: /all <message for every agent>"))
			return true
		}
		ui.onSay(ui.mentionAll(arg))
		return true
	case cmd == "/agent":
		ui.agentCommand(arg)
		return true
	}
	return false
}

// roomHelp lists what the Room composer runs itself; every other slash
// command is handed to the home shell (see onSay).
func (ui *fleetUI) roomHelp() {
	// One row per line: the stream shows a message as a single line.
	ui.notice(ui.tr("Room commands: /room · /room close · /room setname <name> · /agent · /all <message> · /continue"))
	ui.notice(ui.tr("Other commands (/webui /share /et /model /effort …) run on the home agent; /im opens on the Room host"))
	ui.notice(ui.tr("Lines starting with ⌂ are home's output; commands that open a panel (/model) switch to the home panel, Alt+R returns"))
}

// showRoomAfterCommand is what a panel's composer does after the fleet took
// its command: the answer is a Room row, so the Room is shown (Alt+R comes
// back to the panel). Not for /room, which decides its own screen (on shows
// the Room, close shows home), and not while the Room is no screen at all
// (one agent, mode off).
func (ui *fleetUI) showRoomAfterCommand(text string) {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return
	}
	switch strings.ToLower(fields[0]) {
	case "/room":
		// Decides its own screen: on shows the Room, close shows home.
		return
	case "/agent":
		if len(fields) >= 2 {
			switch strings.ToLower(fields[1]) {
			case "spawn", "add", "new":
				// The session picker overlays the screen; afterSpawn shows the Room.
				return
			case "close", "remove", "rm", "list", "ls", "subscribe":
				// Their answer is a Room row: fall through to the Room.
			default:
				// "/agent <name>" opens that agent's panel: stay on it.
				if len(fields) == 2 {
					return
				}
			}
		}
	}
	ui.app.Post(func() {
		if ui.homeDialogOpen() {
			ui.ShowAgent(homeAgentName)
			return
		}
		if ui.landing || ui.fleet.RoomActive() {
			ui.ShowRoom()
		}
	})
}

// homeDialogOpen reports whether the home shell shows a dialog or panel layer
// (the /model picker, the config panel...) that the human cannot see from the
// screen they are on. Runs on the UI goroutine.
func (ui *fleetUI) homeDialogOpen() bool {
	return ui.dialogOpen(homeAgentName)
}

// dialogOpen is homeDialogOpen for any registered panel: the named shell
// shows a dialog or panel layer that the human cannot see from the screen
// they are on. Runs on the UI goroutine.
func (ui *fleetUI) dialogOpen(name string) bool {
	ui.mu.Lock()
	sh := ui.panels[name]
	ui.mu.Unlock()
	if sh == nil {
		if ui.host == nil || ui.host.homeShell == nil || name != homeAgentName {
			return false
		}
		sh = ui.host.homeShell()
	}
	return sh != nil && sh.DialogOpen() && ui.screens.Current() != sh.MountRoot()
}

func (ui *fleetUI) mentionAll(text string) string {
	var names []string
	for _, a := range ui.fleet.Agents() {
		if a.IsRoom() {
			continue
		}
		names = append(names, "@"+ui.fleet.SeatID(a.Name))
	}
	return strings.Join(names, " ") + " " + text
}

// agentCommand implements /agent spawn|close|list|subscribe and the direct
// form /agent <name> <text>.
func (ui *fleetUI) agentCommand(arg string) {
	fields := strings.Fields(arg)
	if len(fields) == 0 {
		ui.notice(ui.tr("Usage: /agent spawn <role> [--workspace W|--worktree] [--model M] [--session ID|--new] [--charter C] · /agent close <name> · /agent list · /agent <name> <text>"))
		ui.notice(ui.tr("--workspace . = the home directory; empty = a fresh worktree at .ggcode/worktrees/<role>"))
		return
	}
	switch strings.ToLower(fields[0]) {
	case "spawn", "add", "new":
		if len(fields) == 1 && strings.ToLower(fields[0]) == "add" {
			// /agent add alone: pick old sessions across directories
			// (the batch join), no command to type.
			ui.openAddAgents()
			return
		}
		ui.spawnCommand(strings.Join(fields[1:], " "))
	case "close", "remove", "rm":
		if len(fields) < 2 {
			ui.notice(ui.tr("Usage: /agent close <name>"))
			return
		}
		ui.closeAgent(fields[1], len(fields) > 2 && strings.ToLower(fields[2]) == "force")
	case "list", "ls":
		var b strings.Builder
		for _, a := range ui.fleet.Agents() {
			b.WriteString(fmt.Sprintf("- %s · %s · %s · %s\n", ui.fleet.SeatID(a.Name), a.Status, workspaceLabel(a.Workspace), modelOr(a.Model)))
		}
		ui.notice(strings.TrimRight(b.String(), "\n"))
	case "subscribe":
		if len(fields) < 3 {
			ui.notice(ui.tr("Usage: /agent subscribe <name> mentions|all|none"))
			return
		}
		if err := ui.fleet.Subscribe(fields[1], peers.Subscription(strings.ToLower(fields[2]))); err != nil {
			ui.notice(err.Error())
			return
		}
		ui.notice(ui.trf("%s's wake rule is now %s", ui.fleet.SeatID(ui.fleet.SeatName(fields[1])), fields[2]))
	default:
		id := fields[0]
		rest := strings.TrimSpace(arg[len(id):])
		if rest == "" {
			ui.ShowAgent(id)
			return
		}
		if err := ui.fleet.Direct(id, rest); err != nil {
			ui.notice(err.Error())
		}
	}
}

func modelOr(m string) string {
	if m == "" {
		return "default model"
	}
	return m
}

// --- /room: Room mode ----------------------------------------------------------

// roomCommand implements /room (Room mode on: the Room host beside home; a
// no-op when it is already on), /room close (Room mode off and the saved
// Room deleted) and /room setname <name> (the Room's name, linked with the
// LAN chat nick).
func (ui *fleetUI) roomCommand(arg string) {
	fields := strings.Fields(arg)
	switch {
	case len(fields) == 0:
		ui.startRoom()
	case strings.EqualFold(fields[0], "close"):
		ui.closeRoom()
	case fields[0] == "setname" || fields[0] == "name":
		if len(fields) < 2 {
			ui.notice(ui.tr("Usage: /room setname <new name>"))
			return
		}
		ui.setRoomName(strings.TrimSpace(arg[len(fields[0]):]))
	default:
		ui.notice(ui.tr("Usage: /room · /room close · /room setname <name>"))
	}
}

// startRoom turns Room mode on. Already on: the Room is shown.
//
// The Room host is built off the UI thread, as a spawned agent is
// (launchSpawn): building a seat constructs its shell, which hops to the UI
// thread (peerHost.onUI) - from the UI thread the build would wait for the
// UI thread to run its own request. That froze the TUI on "/room" from a
// single-agent session (UX journey 2026-12-29: the screen kept the typed
// command, no key reached it any more).
func (ui *fleetUI) startRoom() {
	if ui.fleet.RoomActive() {
		// Already on: nothing to rebuild, but typed from a panel the human
		// wants the Room in front of them.
		ui.ShowRoom()
		return
	}
	if ui.startingRoom {
		return
	}
	ui.startingRoom = true
	ui.notice(ui.tr("Opening Room mode: creating the room host …"))
	if ui.im != nil && ui.im.relay == nil {
		ui.im.attach()
	}
	safego.Go("fleet.startRoom", func() {
		_, err := ui.fleet.StartRoom()
		ui.app.Post(func() {
			ui.startingRoom = false
			if err != nil {
				ui.notice(ui.tr("Could not open Room mode: ") + err.Error())
				return
			}
			ui.refresh()
			ui.ShowRoom()
		})
	})
}

// closeRoom turns Room mode off: every agent but home leaves and the saved
// Room (log, roster rows, board, claims, name) is deleted. The home panel
// is the screen again.
func (ui *fleetUI) closeRoom() {
	// Something to close: the host, the switch, or a fleet beyond home. A
	// restored roster with no host and no switch (owner report 2026-12-30:
	// 15 agents after a dissolve, "Room mode is not on" on every /room
	// close) is exactly the state the human wants undone.
	if !ui.fleet.RoomActive() && !ui.fleet.RoomOn() && ui.fleet.Count() <= 1 {
		ui.notice(ui.tr("Room mode is not on"))
		return
	}
	if err := ui.fleet.CloseRoom(); err != nil {
		ui.notice(ui.tr("Error while closing Room mode: ") + err.Error())
	}
	// IM = Room only while the Room is on: the chats go back to the
	// process's active session (the legacy single-agent relay).
	if ui.im != nil {
		ui.im.detach()
	}
	ui.mu.Lock()
	ui.console = nil
	ui.mu.Unlock()
	if ui.last == peers.NameRoom {
		ui.last = ""
	}
	ui.refresh()
	ui.ShowAgent(homeAgentName)
}

// setRoomName names the Room and, with LAN chat on, the seat's LAN nick
// follows (they are one name); a /nick change flows back the other way
// through the hub's self-nick callback (startFleet).
func (ui *fleetUI) setRoomName(name string) {
	name, err := peers.ValidateRoomName(name)
	if err != nil {
		ui.notice(err.Error())
		return
	}
	if err := ui.fleet.SetRoomName(name); err != nil {
		ui.notice(ui.tr("Could not rename the Room: ") + err.Error())
		return
	}
	if hub := ui.lanHub(); hub != nil {
		if err := hub.SetNickRoleTeam(name, hub.Role(), hub.Team()); err != nil {
			ui.notice(ui.tr("Room named, but the LAN chat nick did not change: ") + err.Error())
			return
		}
		ui.notice(ui.trf("Room and LAN chat nick are now %s (agent: %s)", name, hub.AgentNick()))
	} else {
		ui.notice(ui.trf("Room named %s", name))
	}
}

// lanHub is the process's LAN chat hub, nil without LAN chat.
func (ui *fleetUI) lanHub() *lanchat.Hub {
	if ui.fleetLAN == nil {
		return nil
	}
	return ui.fleetLAN.hub
}

// roomName is what the Room header shows: the human's name, else the
// process's LAN nick (the name the Room and the LAN identity share).
func (ui *fleetUI) roomName() string {
	def := ""
	if hub := ui.lanHub(); hub != nil {
		def = procNick(hub.AgentNick())
	}
	return ui.fleet.RoomDisplay(def)
}

// --- Slash completion for the fleet commands ----------------------------------

// registerCompletions gives a composer the fleet's argument completions.
func (ui *fleetUI) registerCompletions(sh *tui2.Shell) {
	if sh == nil {
		return
	}
	sh.SetSlashArgCompleter("agent", ui.agentCompletions)
	sh.SetSlashArgCompleter("room", ui.roomCompletions)
}

var agentSpawnFlags = []tui2.SlashSuggestion{
	{Name: "--workspace", Desc: "working directory (W; . = the home agent's)"},
	{Name: "--worktree", Desc: "a fresh worktree under .ggcode/worktrees/<role> (default)"},
	{Name: "--model", Desc: "model (M)"},
	{Name: "--session", Desc: "an existing session id to resume (s)"},
	{Name: "--new", Desc: "start from a new session"},
	{Name: "--charter", Desc: "the agent's charter (C)"},
}

// agentCompletions completes /agent: subcommands and agent names first,
// then the spawn flags (after a dash) or agent names for close / subscribe.
func (ui *fleetUI) agentCompletions(args []string, partial string) []tui2.SlashSuggestion {
	out := make([]tui2.SlashSuggestion, 0, 8)
	if len(args) == 0 {
		out = append(out,
			tui2.SlashSuggestion{Name: "spawn", Desc: "<role> [--workspace W|--worktree] [--model M] [--session ID|--new] [--charter C]"},
			tui2.SlashSuggestion{Name: "close", Desc: "<name> [force]"},
			tui2.SlashSuggestion{Name: "list", Desc: "the roster"},
			tui2.SlashSuggestion{Name: "subscribe", Desc: "<name> mentions|all|none"},
		)
		return append(out, ui.agentNames("")...)
	}
	switch strings.ToLower(args[0]) {
	case "spawn", "add", "new":
		if strings.HasPrefix(partial, "-") {
			return append(out, agentSpawnFlags...)
		}
	case "close", "remove", "rm":
		return append(out, ui.agentNames(homeAgentName)...)
	case "subscribe":
		if len(args) == 1 {
			return append(out, ui.agentNames("")...)
		}
		return append(out, tui2.SlashSuggestion{Name: "mentions", Desc: "wake on @mentions only"}, tui2.SlashSuggestion{Name: "all", Desc: "wake on every message"}, tui2.SlashSuggestion{Name: "none", Desc: "never wake"})
	}
	return out
}

// agentNames lists the roster for completion, skipping except (home cannot
// be closed) and the Room host (closed with /room close). The suggestions are
// the ids every surface shows (seat ids): what the human types is what the
// Room resolves.
func (ui *fleetUI) agentNames(except string) []tui2.SlashSuggestion {
	except = ui.fleet.SeatName(except)
	var out []tui2.SlashSuggestion
	for _, a := range ui.fleet.Agents() {
		if a.Name == except || a.IsRoom() {
			continue
		}
		out = append(out, tui2.SlashSuggestion{Name: ui.fleet.SeatID(a.Name), Desc: a.Role + " · " + a.Status})
	}
	return out
}

// roomCompletions completes /room: close and setname; setname offers the
// current name to edit.
func (ui *fleetUI) roomCompletions(args []string, partial string) []tui2.SlashSuggestion {
	if len(args) == 0 {
		return []tui2.SlashSuggestion{
			{Name: "close", Desc: "turn Room mode off and delete the saved Room"},
			{Name: "setname", Desc: "<name> rename the Room (and the LAN chat nick)"},
		}
	}
	if args[0] == "setname" || args[0] == "name" {
		if len(args) == 1 {
			return []tui2.SlashSuggestion{{Name: ui.roomName(), Desc: "the current name"}}
		}
	}
	return nil
}

// spawnCommand parses "/agent spawn" arguments and spawns in the background.
func (ui *fleetUI) spawnCommand(arg string) {
	spec := peers.AgentSpec{SpawnedBy: "human"}
	role := ""
	explicitSession := false
	toks := splitArgs(arg)
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		next := func() string {
			i++
			if i >= len(toks) {
				return ""
			}
			return toks[i]
		}
		switch {
		case t == "--workspace" || t == "-w":
			spec.Workspace = next()
		case t == "--worktree":
			spec.Workspace = ""
		case t == "--model" || t == "-m":
			spec.Model = next()
		case t == "--session" || t == "-s":
			spec.SessionID = next()
			explicitSession = true
		case t == "--new":
			spec.SessionID = ""
			explicitSession = true
		case t == "--charter" || t == "-c":
			spec.Charter = next()
		case strings.HasPrefix(t, "-"):
			ui.notice(ui.tr("Unknown argument: ") + t)
			return
		default:
			if role == "" {
				role = t
			} else if spec.Charter == "" {
				spec.Charter = strings.Join(toks[i:], " ")
				i = len(toks)
			}
		}
	}
	if role == "" {
		ui.notice(ui.tr("Usage: /agent spawn <role> [--workspace W|--worktree] [--model M] [--session ID|--new] [--charter C]"))
		ui.notice(ui.tr("--workspace . = the home directory; empty = a fresh worktree at .ggcode/worktrees/<role>"))
		return
	}
	if spec.Name == "" {
		spec.Name = role
	}
	spec.Role = "main"
	if _, exists := ui.fleet.Agent(spec.Name); exists {
		ui.notice(ui.trf("agent %s already exists", spec.Name))
		return
	}
	if !explicitSession && ui.host.homeShell != nil {
		// Ask which session the newcomer loads (the workspace's sessions,
		// keyword search, "new session" on top).
		ui.pickSessionThenSpawn(spec)
		return
	}
	ui.launchSpawn(spec)
}

// pickSessionThenSpawn loads the target workspace's session list and opens
// the picker on the home shell; the spawn runs with the chosen session.
func (ui *fleetUI) pickSessionThenSpawn(spec peers.AgentSpec) {
	ws := spec.Workspace
	if ws == "" {
		ws = ui.fleet.HostWorkspace()
	} else if resolved, err := resolveSpawnWorkspace(ui.fleet.HostWorkspace(), ws); err == nil {
		ws = resolved
	}
	active := ""
	if home := ui.host.homeShell(); home != nil {
		active = home.ActiveSessionID()
	}
	safego.Go("fleet.spawnPicker", func() {
		var sessions []tui2.SessionSummary
		if ui.host.store != nil {
			sessions = loadableSessions(loadSessionSummaries(ui.host.store, ws, "", ""), active)
		}
		ui.app.Post(func() {
			sh := ui.host.homeShell()
			if sh == nil {
				ui.launchSpawn(spec)
				return
			}
			sh.OpenSpawnSessionPicker(tui2.SpawnSessionPickerOptions{Role: spec.Name, Workspace: ws, Sessions: sessions,
				OnPick: func(id string) {
					if id != tui2.SpawnNewSessionID {
						spec.SessionID = id
					}
					ui.launchSpawn(spec)
				}})
		})
	})
}

// loadableSessions keeps the sessions a newcomer may load: not the one the
// human's home panel has open, not one any holder has locked - a live agent's
// own session (the Room host's wake-up session showed up in the picker, UX
// journey 2026-12-29); two writers on one transcript are never wanted.
func loadableSessions(sessions []tui2.SessionSummary, excludeID string) []tui2.SessionSummary {
	dir, _ := session.DefaultDir()
	out := sessions[:0]
	for _, s := range sessions {
		if s.ID == "" || s.ID == excludeID {
			continue
		}
		if dir != "" && session.IsSessionLocked(dir, s.ID) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// spawnFailure says why a spawn did not happen the way the human reads the
// rest of the Room: a duplicate or an impossible name in the UI's language
// (the fleet's errors are English with a package prefix), anything else as
// it is (UX journey 2026-12-29: `创建失败：peers: agent "x" already exists`).
func (ui *fleetUI) spawnFailure(name string, err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "already exists"):
		return ui.trf("%s already exists (/agent list for the roster, or another name)", name)
	case strings.Contains(msg, "invalid agent name"):
		return ui.trf("Name %q will not do: 1-32 characters, letters, digits, _ and -", name)
	}
	return msg
}

// launchSpawn builds the agent in the background and announces it.
// openAddAgents opens the add-agents picker on the home shell: the recent
// directories on the left (a read - the TUI is not restarted the way
// /workspaces does), the highlighted directory's sessions on the right; the
// checked sessions join as one batch (owner, 2026-12-29: pick old sessions
// from another directory inside the add-agent dialog and bring them into
// the Room).
func (ui *fleetUI) openAddAgents() {
	ui.app.Post(func() {
		home := ui.host.homeShell()
		if home == nil {
			return
		}
		home.OpenAddAgentsPicker(tui2.AddAgentsOptions{
			Current:    ui.fleet.HostWorkspace(),
			Workspaces: ui.addAgentWorkspaces,
			Sessions:   ui.addAgentSessions,
			Browse:     addAgentSubdirs,
			OnAdd:      ui.launchSpawnBatch,
		})
	})
}

// addAgentWorkspaces lists the directories that have sessions - the
// workspace switcher's list - with the home workspace marked as here.
func (ui *fleetUI) addAgentWorkspaces() []tui2.AddAgentsWorkspace {
	out := []tui2.AddAgentsWorkspace{}
	for _, w := range openTUIWorkspaces(ui.host.store, ui.fleet.HostWorkspace()) {
		out = append(out, tui2.AddAgentsWorkspace{Path: w.Path, Name: w.Name, Here: w.Active, Sessions: w.Sessions, LastUsed: w.LastUsed})
	}
	return out
}

// addAgentSessions lists a directory's sessions the way the sidebar does
// (pinned first, newest first) and names who holds each one: the home
// panel's open session, a live agent's session, another instance's lock.
// Only the unheld ones can join - never two writers on one transcript.
func (ui *fleetUI) addAgentSessions(ws string) ([]tui2.AddAgentsSession, error) {
	if ui.host.store == nil {
		return nil, nil
	}
	active := ""
	if home := ui.host.homeShell(); home != nil {
		active = home.ActiveSessionID()
	}
	held := map[string]string{}
	for _, a := range ui.fleet.Agents() {
		if a != nil && strings.TrimSpace(a.SessionID) != "" {
			held[a.SessionID] = a.Name
		}
	}
	dir, _ := session.DefaultDir()
	out := []tui2.AddAgentsSession{}
	for _, s := range loadSessionSummaries(ui.host.store, ws, "", "") {
		by := ""
		switch {
		case s.ID == active:
			by = "home"
		case held[s.ID] != "":
			by = held[s.ID]
		case dir != "" && session.IsSessionLocked(dir, s.ID):
			by = ui.tr("another instance")
		}
		out = append(out, tui2.AddAgentsSession{ID: s.ID, Title: s.Title, Detail: s.Detail, UpdatedAt: s.UpdatedAt, Pinned: s.Pinned, HeldBy: by})
	}
	return out, nil
}

// addAgentSubdirs lists a directory's subdirectories for the picker's tree:
// the visible ones plus .ggcode/worktrees (hidden, but where the Room's
// worktree agents and their sessions live).
func addAgentSubdirs(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		out = append(out, filepath.Join(dir, e.Name()))
	}
	if wt := filepath.Join(dir, ".ggcode", "worktrees"); dirExists(wt) {
		out = append(out, wt)
	}
	return out, nil
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// spawnBatch is one add-agents batch settling: the agents that joined and
// the failures, read into one card when the batch is done.
type spawnBatch struct {
	mu     sync.Mutex
	joined []string
	failed []string
}

// launchSpawnBatch joins the picked sessions: an agent per session, named
// after its title, running in the session's own directory, one after another
// (the seat build hops to the UI thread). No per-agent "Creating x …" or
// "x joined" rows - the stream gets one card when the batch settles.
func (ui *fleetUI) launchSpawnBatch(picks []tui2.AddAgentsPick) {
	if len(picks) == 0 {
		return
	}
	names := map[string]bool{}
	for _, a := range ui.fleet.Agents() {
		names[a.Name] = true
	}
	specs := make([]peers.AgentSpec, 0, len(picks))
	for _, p := range picks {
		// A pick without a session (the directory's "New session" row)
		// starts fresh there; it has no title, so the directory names it.
		title := p.Title
		if p.SessionID == "" {
			title = filepath.Base(p.Workspace)
		}
		name := uniqueAgentName(agentNameFromTitle(title, p.SessionID), func(n string) bool { return names[n] })
		names[name] = true
		specs = append(specs, peers.AgentSpec{Name: name, Role: "main", Workspace: p.Workspace, SessionID: p.SessionID, SpawnedBy: "human"})
	}
	b := &spawnBatch{}
	ui.batches++
	ui.batch = b
	ui.fleet.SetJoinNoticesQuiet(true)
	safego.Go("fleet.spawnBatch", func() {
		for _, spec := range specs {
			a, err := ui.fleet.SpawnBuilt(spec, spec.Model)
			if err == nil && a != nil && !a.IsRoom() {
				// The first worker brings the Room host into being; the
				// build hops to the UI thread, so it runs here, never in
				// the posted callback (see launchSpawn).
				if _, herr := ui.fleet.EnsureHost(); herr != nil {
					debug.Log("peers", "room host: %v", herr)
				}
			}
			ui.app.Post(func() { ui.batchSettled(spec, a, err) })
		}
		ui.app.Post(func() { ui.batchSummary(b) })
	})
}

// batchSettled records one agent of the batch (on the UI thread) and shows
// its panel like a single spawn does.
func (ui *fleetUI) batchSettled(spec peers.AgentSpec, a *peers.Agent, err error) {
	b := ui.batch
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err != nil || a == nil {
		b.failed = append(b.failed, spec.Name+" ("+ui.spawnFailure(spec.Name, err)+")")
		return
	}
	b.joined = append(b.joined, ui.fleet.SeatID(a.Name))
	ui.afterSpawn(a)
}

// batchSummary posts the batch's one card and lifts the quiet mode when no
// batch is left.
func (ui *fleetUI) batchSummary(b *spawnBatch) {
	if ui.batches > 0 {
		ui.batches--
	}
	if ui.batches == 0 {
		ui.fleet.SetJoinNoticesQuiet(false)
	}
	if ui.batch == b {
		ui.batch = nil
	}
	b.mu.Lock()
	joined, failed := append([]string(nil), b.joined...), append([]string(nil), b.failed...)
	b.mu.Unlock()
	switch {
	case len(joined) > 0 && len(failed) > 0:
		ui.notice(ui.trf("Added %d agents: %s", len(joined), strings.Join(joined, " ")) + " · " + ui.trf("%d failed: %s", len(failed), strings.Join(failed, ", ")))
	case len(joined) > 0:
		ui.notice(ui.trf("Added %d agents: %s", len(joined), strings.Join(joined, " ")))
	case len(failed) > 0:
		ui.notice(ui.trf("%d failed: %s", len(failed), strings.Join(failed, ", ")))
	}
}

// agentNameMaxLen is the fleet's name limit (peers.AgentSpec.Validate): the
// batch picker's names must satisfy it after the duplicate suffix is added.
const agentNameMaxLen = 32

// uniqueAgentName returns base, or base with "-2", "-3" ... once taken says
// the name is in use, shortened from the right so the suffixed name still
// fits agentNameMaxLen (owner report 2027-01-01: a 31-character base got
// "-2" appended and the spawn failed with "Name ... will not do: 1-32
// characters").
func uniqueAgentName(base string, taken func(string) bool) string {
	name := base
	for i := 2; taken(name); i++ {
		suffix := fmt.Sprintf("-%d", i)
		name = base
		if len(name)+len(suffix) > agentNameMaxLen {
			name = strings.Trim(name[:agentNameMaxLen-len(suffix)], "-")
		}
		name += suffix
	}
	return name
}

// agentNameFromTitle derives an agent's name from its session title ("fix
// login page" -> "fix-login-page"); a title without ASCII letters or digits
// falls back to the session id's tail.
func agentNameFromTitle(title, id string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(title) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_':
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
	}
	name := strings.Trim(b.String(), "-")
	if name == "" {
		tail := id
		if len(tail) > 8 {
			tail = tail[len(tail)-8:]
		}
		name = "s-" + tail
	}
	if len(name) > agentNameMaxLen {
		name = strings.Trim(name[:agentNameMaxLen], "-")
	}
	return name
}

func (ui *fleetUI) launchSpawn(spec peers.AgentSpec) {
	ui.notice(ui.trf("Creating %s …", spec.Name))
	safego.Go("fleet.spawn", func() {
		a, err := ui.fleet.SpawnBuilt(spec, spec.Model)
		if err == nil && a != nil && !a.IsRoom() {
			// The first worker brings the Room host into being. Building a
			// seat constructs its shell, which hops to the UI thread - so this
			// must run here, never inside the posted afterSpawn: from the UI
			// thread the build would wait for the UI thread to run its own
			// request (the first /agent spawn froze the TUI that way).
			if _, herr := ui.fleet.EnsureHost(); herr != nil {
				debug.Log("peers", "room host: %v", herr)
			}
		}
		ui.app.Post(func() {
			if err != nil {
				ui.notice(ui.tr("Could not create: ") + ui.spawnFailure(spec.Name, err))
				return
			}
			ui.afterSpawn(a)
		})
	})
}

// workspaceLabel shortens an agent's workspace for /agent list: "." when it
// is the home workspace, the path relative to it when inside, "~" for the
// home directory - the absolute temp/worktree path was noise in the Room
// (UX journey 2026-12-29).
func workspaceLabel(ws string) string {
	if ws == "" {
		return ""
	}
	if cwd, err := os.Getwd(); err == nil {
		if rel, err := filepath.Rel(cwd, ws); err == nil && !strings.HasPrefix(rel, "..") {
			return rel
		}
	}
	if home := util.HomeDir(); home != "" && strings.HasPrefix(ws, home) {
		return "~" + strings.TrimPrefix(ws, home)
	}
	return ws
}

// splitArgs splits a command line into tokens, honouring double quotes.
func splitArgs(s string) []string {
	var out []string
	var cur strings.Builder
	inQ := false
	for _, r := range s {
		switch {
		case r == '"':
			inQ = !inQ
		case r == ' ' && !inQ:
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// afterSpawn runs on the UI thread once a spawn finished: the Room becomes
// the landing screen and the newcomer is selected in the agents list. It must
// not build anything: a seat build hops to the UI thread (peerHost.onUI) and
// would wait for itself here. launchSpawn brings the Room host up before
// posting.
func (ui *fleetUI) afterSpawn(a *peers.Agent) {
	if a == nil {
		return
	}
	if a.IsRoom() {
		ui.refresh()
		return
	}
	if _, _, ok := ui.panel(a.Name); ok {
		ui.ShowRoom()
	}
	ui.refresh()
}

// closeAgent closes an agent from the UI (its seat is released). The agent may
// be named by its roster name or by the id the Room shows for it.
func (ui *fleetUI) closeAgent(id string, force bool) {
	id = ui.fleet.SeatName(id)
	if id == homeAgentName {
		ui.notice(ui.tr("The home agent cannot be closed"))
		return
	}
	pending, err := ui.fleet.Close(id, "human", force)
	if err != nil {
		ui.notice(err.Error())
		return
	}
	if pending {
		ui.notice(ui.trf("%s is working; asked it - add force to close now", ui.fleet.SeatID(id)))
		return
	}
	ui.retirePanel(id)
	if ui.last == id || ui.last == peers.NameRoom {
		ui.last = ""
	}
	ui.refresh()
	// With one agent left the home panel is the screen again; otherwise the
	// Room stays when the closed panel was the one shown.
	if !ui.landing {
		ui.ShowAgent(homeAgentName)
	} else if cur := ui.screens.Current(); cur == nil {
		ui.ShowRoom()
	}
}

// retirePanel removes a closed agent's panel and releases its seat.
func (ui *fleetUI) retirePanel(name string) {
	ui.mu.Lock()
	sh := ui.panels[name]
	frame := ui.frames[name]
	delete(ui.panels, name)
	delete(ui.frames, name)
	ui.mu.Unlock()
	if sh != nil {
		// The panel's ambient usage probe goes with it; the seat's Close stops
		// it again for the paths that skip the panel (shutdown).
		sh.StopSidebarUsage()
	}
	if frame != nil {
		ui.screens.Remove(frame)
	}
	ui.host.retireSeat(name)
	// Detaching a frame from the root drops the keyboard focus with it in
	// opentui; the screen that stays up must take the keys back (UX journey
	// 2026-12-29: after /room close the first keystrokes went nowhere).
	ui.refocus()
}

// followFocus shows what a client looked at: the Room (""), or an agent's
// panel; a name without a panel (home before its frame, a retired seat)
// leaves the screen alone - and so does the Board, which the human opened
// on purpose (ShowBoard itself records the focus as the Room's).
func (ui *fleetUI) followFocus(name string) {
	cur := ui.screens.Current()
	if ui.boardFrame != nil && cur == ui.boardFrame {
		return
	}
	if cur != nil && cur != ui.roomFrame && !ui.canSwitchToRoom() {
		// A draft in the composer or a dialog on the panel the human is on:
		// their work wins over a client's click (the clients still follow
		// each other); the next focus change asks again.
		return
	}
	if name == "" {
		if ui.roomFrame != nil && cur != ui.roomFrame {
			ui.ShowRoom()
		}
		return
	}
	ui.mu.Lock()
	frame := ui.frames[name]
	ui.mu.Unlock()
	if frame != nil && cur != frame {
		ui.ShowAgent(name)
	}
}

// ensureFocus gives the keyboard to the shown screen's composer when nothing
// has it - or when a hidden screen's node holds it (a closed panel's sidebar
// filter kept the keys after /room close: the human's "q" landed in the
// sessions filter, UX journey 2026-12-29). A focus inside the shown screen
// (the composer, the agents list, its sidebar filter) is the human's own
// and stays; a panel with a dialog open keeps its layer's focus.
func (ui *fleetUI) ensureFocus() {
	cur := ui.screens.Current()
	if cur == nil {
		return
	}
	if foc := ui.app.Focused(); foc != nil && (nodeWithin(foc, cur) || ui.anyDialogOpen()) {
		return
	}
	if sh := ui.panelByFrame(cur); sh != nil {
		if !sh.DialogOpen() {
			sh.FocusComposer()
		}
		return
	}
	if cur == ui.roomFrame && ui.room != nil {
		ui.room.Focus()
	}
}

// anyDialogOpen reports whether any shell of the process - the home panel or
// an agent's, shown or hidden - has a live layer: a dialog is an app-level
// modal and owns the keyboard wherever it opened (a hidden agent's ask_user
// shows over the Room; the watchdog must not pull the keys off it - UX
// journey 2026-12-29, rounds 34-35).
func (ui *fleetUI) anyDialogOpen() bool {
	if ui.host != nil {
		if home := ui.host.homeShell(); home != nil && home.DialogOpen() {
			return true
		}
	}
	ui.mu.Lock()
	defer ui.mu.Unlock()
	for _, sh := range ui.panels {
		if sh != nil && sh.DialogOpen() {
			return true
		}
	}
	return false
}

// nodeWithin reports whether node is frame itself or one of its descendants.
func nodeWithin(node, frame *core.Node) bool {
	for n := node; n != nil; n = n.ParentNode {
		if n == frame {
			return true
		}
	}
	return false
}

// refocus gives the keyboard to the shown screen's composer (a panel's, or
// the Room's); a screen shown later focuses itself in ShowAgent/ShowRoom.
func (ui *fleetUI) refocus() {
	if cur := ui.screens.Current(); cur != nil {
		ui.mu.Lock()
		sh := ui.panelByFrame(cur)
		ui.mu.Unlock()
		if sh != nil {
			sh.FocusComposer()
			return
		}
		if cur == ui.roomFrame && ui.room != nil {
			ui.room.Focus()
		}
	}
}

// panelByFrame returns the panel shell mounted on frame (nil for the Room).
func (ui *fleetUI) panelByFrame(frame *core.Node) *tui2.Shell {
	for name, f := range ui.frames {
		if f == frame {
			return ui.panels[name]
		}
	}
	return nil
}

// catchUp asks the Room host (or every agent) for a progress digest.
func (ui *fleetUI) catchUp() {
	if a, ok := ui.fleet.Agent(peers.NameRoom); ok && a.Status != peers.StatusFailed {
		_ = ui.fleet.Direct(peers.NameRoom, "请根据 Room 最近的内容给出当前进展摘要（谁在做什么、有什么阻塞），并 @ 合适的 agent 继续推进。")
		return
	}
	for _, a := range ui.fleet.Agents() {
		if a.IsRoom() {
			continue
		}
		_ = ui.fleet.Direct(a.Name, "请用 3 行以内汇报你当前的进展和阻塞。")
	}
}

// onSay receives the Room composer's text: a slash command or a human post.
func (ui *fleetUI) onSay(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if strings.HasPrefix(text, "/") {
		first := strings.Fields(text)[0]
		if first == "/help" || first == "/?" || first == "/commands" {
			ui.roomHelp()
			return
		}
		if ui.Command(text) {
			return
		}
		// The IM panel belongs to the agent whose composer opened it: from
		// the Room that is the Room host (a binding made here is the Room
		// host's - in Room mode home is just the seat the process was started
		// with), so /im runs on its panel; home is the fallback when the
		// Room host has no panel yet.
		if tui2.IsIMPanelCommand(first) && ui.runOnAgent("room", peers.NameRoom, text) {
			return
		}
		// WebUI, mobile, etunnel, model, effort, config, MCP... are the
		// process's, not an agent's: the home shell owns those commands and
		// runs the text exactly as if it were typed in its own composer. A
		// slash is never posted: the agents would read a command the human
		// meant for the process. The home shell reports an unknown one itself
		// ("Unknown command /x"), mirrored into the Room by the console.
		ui.runOnHome("room", text)
		return
	}
	if _, err := ui.fleet.HumanSay(text); err != nil {
		ui.notice(err.Error())
	}
}

// onSayImages receives the Room composer's submit with pasted images (the
// paths under the Room's attachments dir): the same post path as onSay's
// text, carrying the images so every seat the post wakes reads them. A slash
// command never carries an image - the command runs, a notice says the
// images were not attached. An image-only submit posts an empty text: every
// reader renders its markers (peers.Message.MarkerText).
func (ui *fleetUI) onSayImages(text string, images []string) {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "/") {
		ui.notice(ui.tr("Images are not attached to a command · it ran without them"))
		ui.onSay(text)
		return
	}
	if _, err := ui.fleet.HumanSayImages(text, images); err != nil {
		ui.notice(err.Error())
		if text != "" {
			// The post itself failed on its images: the words still go out.
			ui.onSay(text)
		}
	}
}

// onReply receives the Room composer's answer to a card (room_view_inbox.go):
// threaded under the card's row (in_reply_to) so the seat sees what it
// answers. A card whose row is gone (the Room was closed meanwhile) is
// answered with a plain post - the human's words are never dropped.
func (ui *fleetUI) onReply(text string, inReplyTo int64) {
	if _, err := ui.fleet.Room().PostReply(peers.Human, text, inReplyTo); err != nil {
		ui.notice(err.Error())
		ui.onSay(text)
	}
}

// processCommands are the home shell's commands a spawned agent's panel
// cannot run itself (they need the lifecycle hooks only the home shell has:
// slash.go falls through to "not available in this session"). Typed in an
// agent panel they are forwarded to the home shell instead. Every other
// slash (/model, /effort, /mcp, /help...) is the panel's own and stays.
var processCommands = map[string]bool{
	"/webui": true, "/share": true, "/unshare": true, "/tunnel": true,
	"/et": true, "/etunnel": true, "/restart": true,
	"/update": true, "/mobile": true,
	// Process pages a seat cannot run itself (seat audit G5, G6, G8): the
	// profile and workspace pickers restart the process exactly like /restart
	// (home's hooks are ExecRestart), the live stream mirrors home's transcript
	// through the process stream manager, and the PrivateClaw bridge is the
	// process's one adapter (a second /pc host per seat would stop it for
	// everyone when the seat closed). Forwarded, the line carries its argument
	// like /restart's.
	"/profiles": true, "/workspaces": true, "/ws": true, "/stream": true,
	"/pc": true, "/privateclaw": true,
}

// isProcessCommand reports whether text is one of those process commands.
func isProcessCommand(text string) bool {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return false
	}
	// The IM panel is not a process command: a binding made from a panel
	// belongs to the agent whose panel it is (a seat's /im is the seat's own,
	// over its own config and workspace - peer_seat.go wires the panel per
	// seat), so it is never forwarded to home.
	if tui2.IsIMPanelCommand(fields[0]) {
		return false
	}
	return processCommands[strings.ToLower(fields[0])]
}

// runOnHome runs a process command on the home shell exactly as if it were
// typed in its own composer, and shows the home panel when the command opened
// something there (a picker, a panel) that the human cannot see from the
// screen they are on. from names the composer the text came from ("room" or
// an agent's name) for the command's output routing.
func (ui *fleetUI) runOnHome(from, text string) bool {
	var sh *tui2.Shell
	if ui.host != nil && ui.host.homeShell != nil {
		sh = ui.host.homeShell()
	}
	if sh == nil {
		ui.notice(ui.trf("Cannot run %s: the home agent is unavailable", strings.Fields(text)[0]))
		return true
	}
	return ui.runOnShell(from, homeAgentName, sh, text)
}

// runOnAgent runs a slash on the named agent's panel shell exactly as if it
// were typed in its own composer, showing that panel when the command opened
// something there. The IM panel is routed this way: the binding a panel makes
// belongs to the agent whose panel it is (from the Room, the Room host's).
// false when the agent has no panel shell yet (the caller falls back).
func (ui *fleetUI) runOnAgent(from, name, text string) bool {
	ui.mu.Lock()
	sh := ui.panels[name]
	ui.mu.Unlock()
	if sh == nil {
		return false
	}
	return ui.runOnShell(from, name, sh, text)
}

// runOnShell is runOnHome's body for an arbitrary target shell.
func (ui *fleetUI) runOnShell(from, name string, sh *tui2.Shell, text string) bool {
	// A seat panel cannot see the target transcript where the answer lands
	// (G11). Mirror the answer back into that seat as a system row. The Room's
	// own console mirror is a separate subscriber and stays untouched.
	if from != "" && from != "room" && from != homeAgentName && from != name {
		ui.mu.Lock()
		seat := ui.panels[from]
		ui.mu.Unlock()
		if seat != nil {
			remove := sh.AddConsoleMirror("seat-answer:"+from, func(text string) {
				seat.AppendSystemNote(text)
			})
			time.AfterFunc(remoteEchoWindow, remove)
		}
	}
	sh.SubmitExternalFrom(from, text)
	// The submit is posted to the UI loop, so the check runs behind it.
	ui.app.Post(func() {
		if ui.dialogOpen(name) {
			ui.ShowAgent(name)
		}
	})
	return true
}

// CommandFromRemote runs a slash command typed in a remote surface's Room
// composer (browser, phone) on the UI thread: the fleet's commands as the
// TUI composer does, every other one on the home shell with its answer
// echoed to the Room (see consoleLine). It returns an error for a spawn
// that would open a session picker nobody can see. Safe off the UI goroutine.
func (ui *fleetUI) CommandFromRemote(surface, text string) error {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "/") {
		return fmt.Errorf("not a command")
	}
	fields := strings.Fields(text)
	if strings.EqualFold(fields[0], "/agent") && len(fields) >= 2 && strings.EqualFold(fields[1], "spawn") &&
		!strings.Contains(text, "--new") && !strings.Contains(text, "--session") {
		return fmt.Errorf("%s", ui.tr("Creating an agent from a remote surface needs --new or --session <id> (the session picker is terminal-only)"))
	}
	if strings.EqualFold(fields[0], "/help") || fields[0] == "/?" || fields[0] == "/commands" {
		ui.callOnUI(func() { ui.roomHelp() })
		return nil
	}
	var handled bool
	ui.callOnUI(func() {
		// The answer arrives behind the submit (a /webui prints its URL from
		// a goroutine): mirror the next seconds of home output into the Room.
		// IM adapters are left out: their relay already carries home's rows to
		// the chat, a ring echo would double them.
		if surface == "webui" || surface == "tunnel" {
			ui.remoteEchoUntil = time.Now().Add(remoteEchoWindow)
		}
		if ui.Command(text) {
			handled = true
			return
		}
		ui.runOnHome(surface, text)
		handled = true
	})
	if !handled {
		return fmt.Errorf("command could not run")
	}
	return nil
}

// callOnUI runs fn on the UI goroutine and waits for it (bounded: a stuck
// UI loop must not hang a websocket handler forever).
func (ui *fleetUI) callOnUI(fn func()) {
	done := make(chan struct{})
	ui.app.Post(func() {
		defer close(done)
		fn()
	})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
}

// consoleLine records one line of the home shell's output for the Room
// stream and redraws (the line is the answer to a Room-issued command: it
// must show at once, not on the next unrelated refresh - owner report
// 2026-12-28). Runs on the UI goroutine (appendEntry's caller).
//
// While a remote surface's command is answering (remoteEchoUntil, see
// CommandFromRemote), the line is posted to the Room ring instead - redacted:
// tokens and the URLs carrying them never leave the process unredacted - so
// the browser, the phone and the TUI all read what the command said. The
// home panel's own output is not mirrored while the human looks at it.
func (ui *fleetUI) consoleLine(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if time.Now().Before(ui.remoteEchoUntil) {
		ui.notice(tui2.RedactProjection(text))
		return
	}
	if ui.host != nil && ui.host.homeShell != nil {
		if sh := ui.host.homeShell(); sh != nil && ui.screens.Current() == sh.MountRoot() {
			return
		}
	}
	ui.mu.Lock()
	ui.console = append(ui.console, consoleLine{at: time.Now(), text: text})
	if len(ui.console) > consoleMax {
		ui.console = append([]consoleLine(nil), ui.console[len(ui.console)-consoleMax:]...)
	}
	ui.mu.Unlock()
	ui.refreshAsync()
}

// consoleSnapshot copies the local console lines (tests and debugging).
func (ui *fleetUI) consoleSnapshot() []consoleLine {
	ui.mu.Lock()
	defer ui.mu.Unlock()
	return append([]consoleLine(nil), ui.console...)
}

// withConsole merges the local console into the stream by time: both lists
// are chronological, so one pass interleaves them. A console line reads as
// a dim home row prefixed "⌂" (what the hidden home shell said).
func (ui *fleetUI) withConsole(rows []tui2.RoomRow) []tui2.RoomRow {
	ui.mu.Lock()
	console := append([]consoleLine(nil), ui.console...)
	ui.mu.Unlock()
	if len(console) == 0 {
		return rows
	}
	out := make([]tui2.RoomRow, 0, len(rows)+len(console))
	// The console rows are home's output ("⌂"), labelled by home's id like its posts.
	home := ui.fleet.SeatID(homeAgentName)
	i := 0
	for _, r := range rows {
		for i < len(console) && !console[i].at.After(r.At) {
			out = append(out, consoleRow(console[i], home))
			i++
		}
		out = append(out, r)
	}
	for ; i < len(console); i++ {
		out = append(out, consoleRow(console[i], home))
	}
	return out
}

func consoleRow(c consoleLine, from string) tui2.RoomRow {
	return tui2.RoomRow{From: from, Kind: peers.KindNotice, Text: "⌂ " + c.text, At: c.at}
}

// notice appends a system row to the Room (shown in the stream) and redraws:
// a system row does not pass onPost's wake path, so without the refresh the
// row stayed invisible until the next unrelated change (owner report
// 2026-12-28: the "未知命令" reply showed only after switching panels).
func (ui *fleetUI) notice(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	_, _ = ui.fleet.Room().Append(peers.Message{From: peers.SystemFrom, Kind: peers.KindNotice, Text: text})
	ui.refreshAsync()
}

func (ui *fleetUI) refreshAsync() { ui.app.Post(ui.refresh) }

// anyWorking reports whether any agent works (the clock only ticks then).
func (ui *fleetUI) anyWorking() bool {
	for _, a := range ui.fleet.Agents() {
		if a.Busy() || a.Status == peers.StatusWorking {
			return true
		}
	}
	return false
}

// canSwitchToRoom reports whether the human can be moved to the Room right
// now: no dialog open on the shown panel and nothing typed in its composer.
func (ui *fleetUI) canSwitchToRoom() bool {
	cur := ui.screens.Current()
	if cur == nil {
		return true
	}
	ui.mu.Lock()
	panels := make([]*tui2.Shell, 0, len(ui.panels))
	for _, sh := range ui.panels {
		panels = append(panels, sh)
	}
	ui.mu.Unlock()
	for _, sh := range panels {
		if sh.MountRoot() == cur {
			return !sh.DialogOpen() && strings.TrimSpace(sh.ComposerText()) == ""
		}
	}
	return true
}

// noticeOnce posts a notice once per key (repeated conditions stay quiet).
func (ui *fleetUI) noticeOnce(key, text string) {
	ui.mu.Lock()
	first := !ui.noticed[key]
	ui.noticed[key] = true
	ui.mu.Unlock()
	if first {
		ui.notice(text)
	}
}

// displayWorkspace shows an agent's workspace the way the human thinks of
// it: "." is the host workspace itself, "./.ggcode/worktrees/x" a worktree
// of it, anything else the full path.
func displayWorkspace(hostWs, ws string) string {
	ws = strings.TrimSpace(ws)
	if ws == "" {
		return ""
	}
	if hostWs != "" && agentruntime.WorkspaceMatches(hostWs, ws) {
		return "."
	}
	if rel, err := filepath.Rel(hostWs, ws); err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
		return "./" + rel
	}
	return ws
}

// elapsedLabel renders a running clock as m:ss.
func elapsedLabel(d time.Duration) string {
	d = d.Round(time.Second)
	return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
}

// refresh rebuilds the Room snapshot from the fleet and applies the landing
// rule (one agent: home panel; two or more: Room).
func (ui *fleetUI) refresh() {
	agents := ui.fleet.Agents()
	if ui.board != nil && ui.screens.Current() == ui.boardFrame {
		ui.refreshBoard()
	}
	msgs := ui.fleet.Room().Messages()
	start := 0
	if len(msgs) > 200 {
		start = len(msgs) - 200
	}
	rows := make([]tui2.RoomRow, 0, len(msgs)-start)
	for _, m := range msgs[start:] {
		// The speaker label is the seat's id (its LAN identity): rows persisted
		// under a roster name render the same way as new ones. The card and
		// the row id come from roomRowOf (#6388).
		row := roomRowOf(m)
		row.From = ui.fleet.SeatID(m.From)
		rows = append(rows, row)
	}
	rows = ui.withConsole(rows)
	agentRows := make([]tui2.AgentRow, 0, len(agents))
	working, unread, approvals := 0, 0, 0
	hostWs := ui.fleet.HostWorkspace()
	// The fleet summary every panel's sidebar carries (the Room block): the
	// working seats with their current tool, Room host first like the Room's
	// AGENTS list.
	room := tui2.FleetRoom{Agents: len(agents)}
	var roomHostWorking []tui2.FleetSeat
	for _, a := range agents {
		// The AGENTS list names every agent by its seat id. The id already
		// carries a seat's identity role (nick_role), so the stream's
		// "name_role" label adds the roster role only when the id is the
		// roster name.
		id, role := ui.fleet.SeatID(a.Name), a.Role
		if id != a.Name {
			role = ""
		}
		row := tui2.AgentRow{Name: id, Role: role, Status: a.Status, Model: modelOr(a.Model), Workspace: displayWorkspace(hostWs, a.Workspace),
			Reason: a.Reason, Unread: a.Unread, Approvals: a.Approvals, IsRoom: a.IsRoom()}
		if a.Ring != nil {
			row.Tool = currentToolLabel(a.Ring)
		}
		if a.Status == peers.StatusWorking && !a.Busy() && a.Child.Active() {
			// The seat's children run while its own turn is idle: the tool
			// line says what runs ("subagent ×2", "teammate reviewer") instead
			// of the last tool of a turn that already ended.
			row.Tool = a.Child.Label()
		}
		if (a.Busy() || a.Status == peers.StatusWorking) && !a.WorkingSince.IsZero() {
			row.Elapsed = elapsedLabel(time.Since(a.WorkingSince))
		}
		agentRows = append(agentRows, row)
		if a.Busy() || a.Status == peers.StatusWorking {
			working++
			seat := tui2.FleetSeat{Name: id, Tool: row.Tool}
			if a.IsRoom() {
				roomHostWorking = append(roomHostWorking, seat)
			} else {
				room.Working = append(room.Working, seat)
			}
		}
		unread += a.Unread
		approvals += a.Approvals
	}
	room.Working = append(roomHostWorking, room.Working...)
	room.Unread, room.Approvals = unread, approvals
	// Remote members (LAN, design §3.7) come after the local roster: a
	// read-only row - no panel, no unread count.
	if ui.fleetLAN != nil {
		for _, name := range ui.fleetLAN.remoteMembers() {
			agentRows = append(agentRows, tui2.AgentRow{Name: name, Role: "remote", Status: "remote"})
		}
	}
	g := ui.fleet.Guard()
	ui.room.Update(tui2.RoomSnapshot{Name: ui.roomName(), Messages: rows, Agents: agentRows, GuardStreak: g.Streak(), GuardLimit: g.Limit(),
		GuardTripped: g.Tripped(), Working: working, Unread: unread, Approvals: approvals})

	// Landing rule: with two or more agents the Room is home and every panel
	// gets the back button; with one, the home panel is the only screen -
	// unless Room mode is on (/room: the Room host runs beside home).
	count := 0
	for _, a := range agents {
		if !a.IsRoom() {
			count++
		}
	}
	landing := count >= 2 || ui.fleet.RoomActive()
	ui.mu.Lock()
	changed := landing != ui.landing
	ui.landing = landing
	panels := make([]*tui2.Shell, 0, len(ui.panels))
	for _, sh := range ui.panels {
		panels = append(panels, sh)
	}
	ui.mu.Unlock()
	// The fleet summary rides on every panel's right sidebar (the Room block:
	// working seats, unread and approvals as click targets), so the human sees
	// the fleet without leaving an agent's screen - and the status bar keeps
	// its context meter (owner report 2027-01-02: the badge crowded it out).
	for _, sh := range panels {
		sh.SetFleetRoom(room)
		// Two Ctrl+C leave the TUI from the Room as from the home screen:
		// the host's own wake must not turn the first pair into a cancel.
		sh.SetInterruptMeansQuit(func() bool { return ui.screens.Current() == ui.roomFrame })
		if landing {
			sh.SetBackAction("← Room", ui.ShowRoom)
		} else {
			sh.SetBackAction("", nil)
		}
	}
	if landing && ui.screens.Current() != ui.roomFrame {
		// The Room became the landing screen (now, or earlier while the human
		// was typing / had a dialog open): the switch waits for a free panel
		// and is announced once; opening a panel on purpose cancels it.
		ui.mu.Lock()
		pending := changed || ui.roomPending
		ui.roomPending = pending
		ui.mu.Unlock()
		if pending {
			if ui.canSwitchToRoom() {
				ui.mu.Lock()
				ui.roomPending = false
				ui.mu.Unlock()
				ui.ShowRoom()
				return
			}
			ui.noticeOnce("room-ready", ui.tr("Room ready · Alt+R to see it"))
		}
	}
	if ui.screens.Current() == nil {
		if landing {
			ui.ShowRoom()
		} else {
			ui.ShowAgent(homeAgentName)
		}
	}
}

// currentToolLabel returns the tool an agent is running now (or its last one).
func currentToolLabel(r *peers.Ring) string {
	entries, _ := r.Since(0)
	for i := len(entries) - 1; i >= 0; i-- {
		ev := entries[i].Ev
		switch ev.Type {
		case provider.StreamEventToolCallChunk, provider.StreamEventToolCallDone:
			name := strings.TrimSpace(ev.Tool.Name)
			if name == "" {
				continue
			}
			if ev.Type == provider.StreamEventToolCallChunk {
				return name
			}
			return name + " ✓"
		}
	}
	return ""
}

// roomRowOf is the Room view's row of a Room message: the message's id (the
// reply target of a card the human answers), the speaker, the text, the
// @human highlight, the reply target, the card itself and whether the seat
// closed it (room_say with close_card).
func roomRowOf(m peers.Message) tui2.RoomRow {
	return tui2.RoomRow{ID: m.ID, From: m.From, Text: m.Text, At: m.At, Kind: m.Kind, Mentioned: mentionsHuman(m.Text), InReplyTo: m.InReplyTo, Card: m.Card, CardResolved: m.CardResolved, Images: len(m.Images)}
}

// mentionsHuman reports whether a message @mentions the human.
func mentionsHuman(text string) bool {
	for _, m := range peers.ParseMentions(text) {
		switch strings.ToLower(m) {
		case "human", "you", "user", "人类", "我":
			return true
		}
	}
	return false
}

// registerPeersToolsFor registers the Room/fleet tools for one agent (the
// concrete tool package function; kept here so the seat builder does not
// depend on its signature).
func registerPeersToolsFor(reg *toolpkg.Registry, fleet *peers.Fleet, agentName string, store session.Store) error {
	jsonl, _ := store.(*session.JSONLStore)
	if jsonl == nil {
		if err := toolpkg.RegisterPeersTools(reg, fleet, agentName, nil); err != nil {
			return err
		}
	} else if err := toolpkg.RegisterPeersTools(reg, fleet, agentName, jsonl); err != nil {
		return err
	}
	// The file claims (tasks.md #17): the agents that share a Room may share
	// a directory, and the claims live in the Room dir.
	if err := toolpkg.RegisterClaimsTools(reg, fleet.Claims(), agentName); err != nil {
		return err
	}
	// Members do not drive the LAN chat themselves (the Room is relayed).
	guardFleetLanChat(reg)
	return nil
}

// resolveSpec settles a spawn request: the Room agent lives in the host
// workspace; a session id decides (or must match) the workspace; no
// workspace means a fresh worktree of the host workspace.
func (h *peerHost) resolveSpec(spec peers.AgentSpec) (peers.AgentSpec, error) {
	hostWs := h.fleet.HostWorkspace()
	if spec.Role == peers.RoleRoom {
		spec.Workspace = hostWs
		return spec, nil
	}
	if id := strings.TrimSpace(spec.SessionID); id != "" {
		ses, err := h.store.Load(id)
		if (err != nil || ses == nil) && spec.FromRestore {
			// The roster's session never got a message (the store deletes
			// such files as litter): the rebuilt agent starts a fresh one in
			// its recorded workspace instead of staying unavailable.
			debug.Log("peers", "restore %s: session %s is gone, starting fresh in %s", spec.Name, id, spec.Workspace)
			spec.SessionID = ""
			if ws, err := resolveSpawnWorkspace(hostWs, spec.Workspace); err != nil {
				return spec, err
			} else if ws != "" {
				spec.Workspace = ws
			}
			return spec, nil
		}
		if err != nil || ses == nil {
			return spec, fmt.Errorf("session %q not found - use session_search to list persisted sessions", id)
		}
		switch {
		case strings.TrimSpace(spec.Workspace) == "":
			if strings.TrimSpace(ses.Workspace) == "" {
				spec.Workspace = hostWs
			} else {
				spec.Workspace = ses.Workspace
			}
		default:
			ws, err := resolveSpawnWorkspace(hostWs, spec.Workspace)
			if err != nil {
				return spec, err
			}
			if !agentruntime.WorkspaceMatches(ses.Workspace, ws) {
				if spec.FromRestore {
					// The roster's workspace is what the restore rebuilds;
					// a session that moved elsewhere is not resumed.
					spec.SessionID = ""
					return spec, nil
				}
				return spec, fmt.Errorf("session %q belongs to workspace %s, not %s (omit --workspace to resume it there)", id, ses.Workspace, ws)
			}
			spec.Workspace = ws
		}
		return spec, nil
	}
	if strings.TrimSpace(spec.Workspace) == "" {
		dir, err := createPeerWorktree(hostWs, spec.Name)
		if err != nil {
			// Not a git repository (or git missing): share the host workspace
			// and say so in the Room.
			spec.Workspace = hostWs
			spec.Charter = strings.TrimSpace(spec.Charter + " (shares the host workspace: " + err.Error() + ")")
			return spec, nil
		}
		spec.Workspace = dir
		return spec, nil
	}
	ws, err := resolveSpawnWorkspace(hostWs, spec.Workspace)
	if err != nil {
		return spec, err
	}
	spec.Workspace = ws
	return spec, nil
}

// createPeerWorktree creates (or reuses) .ggcode/worktrees/<name> of the host
// repository on a branch named after the agent.
func createPeerWorktree(hostWs, name string) (string, error) {
	if err := (peers.AgentSpec{Name: name}).Validate(); err != nil {
		return "", err
	}
	git := func(args ...string) (string, error) {
		cmd := exec.Command("git", append([]string{"-C", hostWs}, args...)...)
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	if _, err := git("rev-parse", "--is-inside-work-tree"); err != nil {
		return "", fmt.Errorf("%s is not a git repository", hostWs)
	}
	dir := filepath.Join(hostWs, ".ggcode", "worktrees", name)
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		return dir, nil
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return "", err
	}
	if _, err := git("show-ref", "--verify", "--quiet", "refs/heads/"+name); err != nil {
		if _, err := git("worktree", "add", "-b", name, dir); err != nil {
			return "", fmt.Errorf("git worktree add: %s", err)
		}
		return dir, nil
	}
	if _, err := git("worktree", "add", dir, name); err != nil {
		return "", fmt.Errorf("git worktree add: %s", err)
	}
	return dir, nil
}

// retireSeat releases the seat of a closed agent.
func (h *peerHost) retireSeat(name string) {
	h.seatsMu.Lock()
	seat := h.seats[name]
	if h.seats != nil {
		delete(h.seats, name)
	}
	h.seatsMu.Unlock()
	if seat != nil {
		_ = seat.Close()
	}
}

// rememberSeat records a built seat so close can release it.
// seatID is the id every surface shows for the roster agent name - its seat
// id (the LAN identity) - for the panel's dialog titles and the charter; the
// name as it is without a fleet.
func (h *peerHost) seatID(name string) string {
	if h == nil || h.fleet == nil {
		return name
	}
	return h.fleet.SeatID(name)
}

func (h *peerHost) rememberSeat(name string, seat *peerSeat) {
	h.seatsMu.Lock()
	if h.seats == nil {
		h.seats = map[string]*peerSeat{}
	}
	h.seats[name] = seat
	h.seatsMu.Unlock()
}

// seat returns the built seat of the roster agent name (nil without one).
func (h *peerHost) seat(name string) *peerSeat {
	h.seatsMu.Lock()
	defer h.seatsMu.Unlock()
	return h.seats[name]
}
