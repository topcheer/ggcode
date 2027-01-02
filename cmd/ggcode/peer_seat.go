package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"

	"github.com/topcheer/ggcode/internal/acpclient"
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/checkpoint"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/cron"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/task"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// peerHost is the process-level context every spawned main agent shares: the
// config file the process was started with, the bypass flag, the host App
// the shells mount on, the process-global managers and the fleet.
type peerHost struct {
	cfgFile string
	bypass  bool
	app     *opentui.App
	fleet   *peers.Fleet
	// ui is the TUI side of the fleet (screens, Room view, commands).
	ui *fleetUI
	// homeShell returns the home agent's shell (hosts the spawn picker).
	homeShell func() *tui2.Shell
	// store is the process session store (spawn-time session validation).
	store   session.Store
	seatsMu sync.Mutex
	seats   map[string]*peerSeat
	// deps holds the process-global parts of tui2RuntimeDeps (lanchat, a2a
	// server); the per-agent parts are rebuilt for every seat.
	deps tui2RuntimeDeps
	// registerPeersTools adds the Room/fleet tools to a seat's registry
	// (room_say, agent_spawn, ...). nil in tests.
	registerPeersTools func(reg *toolpkg.Registry, fleet *peers.Fleet, agentName string) error
	// tunnelMu guards wiredTunnel: the mobile share broker that already got
	// the fleet faces (fleet_tunnel_hooks.go); nil until one does.
	tunnelMu    sync.Mutex
	wiredTunnel *tunnel.Broker
}

// roomToolAllowed reports whether a tool is in the Room agent's allowlist.
func roomToolAllowed(name string) bool {
	for _, p := range roomTools {
		if strings.HasSuffix(p, "_") {
			if strings.HasPrefix(name, p) {
				return true
			}
			continue
		}
		if name == p {
			return true
		}
	}
	return false
}

// restrictRoomTools strips everything outside the Room agent's allowlist from
// a registry (the Room agent never edits files or runs commands).
func restrictRoomTools(reg *toolpkg.Registry) int {
	removed := 0
	for _, t := range reg.List() {
		if roomToolAllowed(t.Name()) {
			continue
		}
		if reg.Unregister(t.Name()) {
			removed++
		}
	}
	return removed
}

// peerSeat is everything one spawned main agent owns: a full runtime built
// from its workspace exactly like a standalone instance (config, provider,
// policy, registry, session store, sub-agent and swarm managers), a headless
// Shell that is mounted on the host App when the human focuses the agent, and
// the services that live as long as the seat does. It implements
// peers.Runner: Submit starts a turn when idle and queues the text for the
// next LLM round when busy (the same path as a message typed into the panel).
type peerSeat struct {
	host     *peerHost
	spec     peers.AgentSpec
	cfg      *config.Config
	ag       *agent.Agent
	core     *agentruntime.InteractiveRuntimeCore
	store    *session.JSONLStore
	locks    *tui2SessionLocks
	backend  *tui2.AgentBackend
	taskMgr  *task.Manager
	cron     *cron.Scheduler
	subMgr   *subagent.Manager
	acpMgr   *acpclient.ClientManager
	swarmMgr *swarm.Manager
	// resumeNotes is the agent's "resume-reconciliation" prompt layer; the
	// post-activation chain (afterSeatActivate) recomputes it per session.
	resumeNotes *resumeNoteHolder
	shell       *tui2.Shell
	frame       *core.Node
	stops       []func()
	once        sync.Once
	// imEmitter / imBridge carry this agent's own chat: a chat bound to its
	// session talks to it as before the Room, through the process's IM
	// manager (BindAgentSession below).
	imEmitter *im.IMEmitter
	imBridge  *tui2IMBridge
	// imMirror pushes this seat's run activity to its own chat; ask_user
	// questionnaires go through it too (a remote human can answer a seat's
	// question the way it can answer its approvals).
	imMirror *tui2IMMirror
	// refreshSystemPrompt rebuilds the seat's system prompt from its live
	// config (called after /lang, /style and the settings form save).
	refreshSystemPrompt func()
	// approvalsPending / askPending feed the Room badge together (UI thread
	// only): a hidden panel's open question counts like a pending approval.
	approvalsPending int
	askPending       bool
	// identityDir is the lanchat base directory the seat's LAN identity
	// persists under (restoreLANIdentity reads and set_identity writes
	// <identityDir>/sessions/<sessionID>/lanchat-*); the config dir's
	// lanchat/ by default, a temp dir in tests.
	identityDir func() string
}

// badgeCount is what the Room shows on the agent: pending approvals plus an
// open question.
func (s *peerSeat) badgeCount() int {
	n := s.approvalsPending
	if s.askPending {
		n++
	}
	return n
}

// askUserOpened / askUserResolved are the Shell's question hooks. The dialog
// is an app-level layer and shows over the screen the human looks at (the
// Room included, titled with the agent's name); the open question also counts
// on the Room badge while it waits - the WebUI/phone read that count - and
// the resolve hook clears it. The open hook fires again on every question
// switch: the badge moves once per questionnaire.
func (s *peerSeat) askUserOpened(name string) func(string, toolpkg.AskUserRequest, int) {
	return func(_ string, req toolpkg.AskUserRequest, idx int) {
		// The seat's own chat hears every question as it becomes current, the
		// way the home's does through the ask bridge (a remote human could
		// answer a seat's approvals but never saw its questions).
		if s.imMirror != nil {
			s.imMirror.AskUserQuestion(req, idx)
		}
		h := s.host
		if h == nil || h.fleet == nil || s.askPending {
			return
		}
		s.askPending = true
		h.fleet.SetApprovals(name, s.badgeCount())
	}
}

func (s *peerSeat) askUserResolved(name string) func(string, toolpkg.AskUserRequest, toolpkg.AskUserResponse) {
	return func(_ string, req toolpkg.AskUserRequest, resp toolpkg.AskUserResponse) {
		if s.imMirror != nil {
			s.imMirror.AskUserResolved(req, resp)
		}
		if !s.askPending {
			return
		}
		s.askPending = false
		if s.host != nil && s.host.fleet != nil {
			s.host.fleet.SetApprovals(name, s.badgeCount())
		}
	}
}

// buildPeerSeat builds a main agent for spec on the host.
func (h *peerHost) buildPeerSeat(spec peers.AgentSpec) (*peerSeat, error) {
	if spec.Role != peers.RoleRoom {
		if _, err := os.Stat(spec.Workspace); err != nil {
			return nil, fmt.Errorf("workspace %s: %w", spec.Workspace, err)
		}
	}
	wd := spec.Workspace
	cfg, err := config.LoadWithInstance(h.cfgFile, wd)
	if err != nil {
		return nil, fmt.Errorf("loading config for %s: %w", wd, err)
	}
	if m := strings.TrimSpace(spec.Model); m != "" {
		cfg.Model = m
	}
	prov, resolved, err := ResolveProvider(cfg)
	if err != nil {
		return nil, err
	}
	policy := agentruntime.BuildInteractivePermissionPolicy(cfg, wd, h.bypass)
	mode := agentruntime.InteractivePermissionMode(cfg, h.bypass)

	s := &peerSeat{host: h, spec: spec, cfg: cfg}

	// The session index host is process-global (the home agent owns it).
	rt, err := agentruntime.BuildInteractiveRuntimeCore(cfg, wd, policy, agentruntime.WithoutSessionIndexHost())
	if err != nil {
		return nil, err
	}
	rt.SetConfigPath(h.cfgFile)
	s.core = rt
	s.stops = append(s.stops, rt.Close)
	registry := rt.Registry
	mcpMgr := rt.MCPManager
	autoMem := rt.AutoMemory
	projectAutoMem := rt.ProjectAutoMem
	saveMemoryTool := rt.SaveMemoryTool
	commandMgr := rt.StartupAssets.CommandManager
	rt.StartBackgroundServices()

	agentruntime.EnsureSectionCollector(wd)

	skillAgentFactory := func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) subagent.AgentRunner {
		a := agent.NewAgent(prov, tools.(*toolpkg.Registry), systemPrompt, maxTurns)
		a.SetWorkingDir(s.ag.WorkingDir())
		// #6377 follow-up: a child records its edits on the seat's own stack
		// (never the home's - the seat is this child's parent).
		a.InheritCheckpointRecordSink(s.ag)
		return a
	}
	skillTool := agentruntime.NewSkillTool(commandMgr, mcpMgr, prov, registry, skillAgentFactory, wd, nil, nil, nil)

	s.acpMgr = agentruntime.NewACPClientManager(wd, policy, nil)
	agentruntime.RegisterDelegateTool(registry, s.acpMgr, func() *subagent.Manager { return s.subMgr }, wd, func() string {
		if s.ag != nil {
			return s.ag.WorkingDir()
		}
		return wd
	})

	// G12 (seat lifecycle audit, 2026-12-31): the "## Persistent Teams" section
	// follows the seat's own session, never the process-level owner the home
	// prompt reads. The session is known only after the activation below, so
	// this first head is rebuilt there through refreshAgentSystemPrompt.
	systemPrompt := agentruntime.BuildInteractiveSystemPromptForSession(cfg, wd, mode, registry, commandMgr, autoMem, projectAutoMem, detectGitStatus(wd), "", "")
	skillTool.SystemPromptBuilder = func(task, agentType string) string {
		return agentruntime.BuildSubAgentSystemPrompt(agentruntime.SubAgentPromptContext{
			Cfg:            cfg,
			WorkingDir:     wd,
			Registry:       registry,
			CommandMgr:     commandMgr,
			GlobalAutoMem:  autoMem,
			ProjectAutoMem: projectAutoMem,
			GitStatus:      func() string { return detectGitStatus(wd) },
		}, task, agentType)
	}
	_ = registry.Register(skillTool)
	_ = registry.Register(toolpkg.CreateSkillTool{CommandMgr: commandMgr, WorkingDir: wd})

	s.subMgr = subagent.NewManager(cfg.SubAgents)
	s.stops = append(s.stops, s.subMgr.Shutdown)

	ag := agent.NewAgent(prov, registry, systemPrompt, cfg.MaxIterations)
	s.ag = ag
	// The charter is the one thing that tells this agent who it is in the fleet.
	// The name it reads is its seat id (the LAN identity every surface shows
	// for it, owner ruling 2027-01-01) - read per turn, so a set_identity
	// renames it in the prompt too.
	if c := strings.TrimSpace(spec.Charter); c != "" {
		ag.AddTurnContextSection("fleet-charter", func() string {
			return "Fleet charter: you are main agent \"" + h.seatID(spec.Name) + "\" (role " + spec.Role + ") in workspace " + wd + ". " + c
		})
	}
	agentruntime.RegisterCompactContextTool(registry, ag)
	agentruntime.RegisterRecallCompactedTool(registry, ag)
	// No autopilot goal tools on a seat: it is driven by the Room, not by a
	// goal loop, and a woken worker once called complete_goal to "finish"
	// its reply instead of room_say (UX journey 2026-12-29).
	agentruntime.RegisterRefusalRuleTools(registry, ag)
	rt.SetConfigAgent(ag)
	leaderInboxStore := toolpkg.NewLeaderInboxStore()
	_ = registry.Register(toolpkg.NewReportToLeaderTool(leaderInboxStore, func() string { return ag.SessionID() }))
	_ = registry.Register(toolpkg.NewLeaderInboxTool(leaderInboxStore, func() string { return ag.SessionID() }))

	refreshAgentSystemPrompt := func() {
		// The owner session is read at rebuild time, so the head follows a switch.
		systemPrompt = agentruntime.BuildInteractiveSystemPromptForSession(cfg, wd, mode, registry, commandMgr, autoMem, projectAutoMem, detectGitStatus(wd), "", ag.SessionID())
		ag.UpdateSystemPrompt(systemPrompt)
	}
	saveMemoryTool.SetAfterSave(refreshAgentSystemPrompt)
	s.refreshSystemPrompt = refreshAgentSystemPrompt
	agentruntime.ApplyResolvedLimitsToAgent(ag, resolved)
	agentruntime.ApplyVerifyConfigToAgent(ag, cfg)
	agentruntime.StartAsyncRelayModelLimitRefresh(cfg, resolved, ag, nil)
	ag.SetPermissionPolicy(policy)
	ag.SetHookConfig(cfg.Hooks)
	ag.SetAuxModel(resolved, cfg.AuxModel)
	ag.SetWorkingDir(wd)
	// Project memory parity with home and the daemon (root.go / daemon.go
	// ApplyProjectMemoryToAgent): without it a seat in a workspace with
	// AGENTS.md was never told the file exists - its prompt carried only the
	// generic "check project memory files" line (tui2 wiring audit P1-3).
	_, _ = agentruntime.ApplyProjectMemoryToAgent(ag, wd)
	ag.SetCheckpointManager(checkpoint.NewPersistentManager(50, wd))
	ag.SetSupportsVision(resolved.SupportsVision)

	store, err := session.NewDefaultStore()
	if err != nil {
		s.Close()
		return nil, fmt.Errorf("creating session store: %w", err)
	}
	s.store = store
	var ses *session.Session
	if id := strings.TrimSpace(spec.SessionID); id != "" {
		if loaded, err := store.Load(id); err == nil && loaded != nil {
			ses = loaded
		} else {
			debug.Log("peers", "agent %s: resume %s failed: %v", spec.Name, id, err)
		}
	}
	if ses == nil {
		ses = newOpenTUISession(cfg, wd)
		if err := store.Save(ses); err != nil {
			debug.Log("peers", "save new session: %v", err)
		}
	}
	storeDir, _ := session.DefaultDir()
	s.locks = newTUI2SessionLocks(storeDir, nil)
	s.stops = append(s.stops, s.locks.release)
	// The seat's session under the same discipline as `ggcode --resume`: a
	// session another holder has (another Room, another instance, the home
	// panel, a sibling seat) is never opened - two writers on one transcript
	// - the seat starts a fresh one and the human reads why in the Room
	// (owner question 2026-12-29: the same session in two Rooms).
	ses, requested, held, lockErr := lockSeatSession(s.locks, ses, func() *session.Session {
		ns := newOpenTUISession(cfg, wd)
		if err := store.Save(ns); err != nil {
			debug.Log("peers", "save fallback session: %v", err)
		}
		return ns
	})
	if lockErr != nil {
		// The notice is UI text: the host's catalog, the key verbatim
		// without a UI (owner question 2026-12-29).
		trf := func(format string, args ...any) string {
			if h.ui != nil {
				return h.ui.trf(format, args...)
			}
			return fmt.Sprintf(format, args...)
		}
		notice := seatLockNotice(trf, spec.Name, requested, ses, held, lockErr)
		if h.ui != nil {
			h.ui.notice(notice)
		} else {
			debug.Log("peers", "agent %s: %s", spec.Name, notice)
		}
	}
	// The roster records the session the seat actually started with (a fresh
	// one when no id was given, or the fallback when the id did not load) so
	// a restart resumes it.
	s.syncRosterSession(ses.ID)

	backend := tui2.NewAgentBackend(ag, policy)
	s.backend = backend
	s.taskMgr = task.NewManager()
	s.cron = agentruntime.NewSessionCronScheduler(ses.ID, wd, nil)
	if s.cron != nil {
		s.stops = append(s.stops, s.cron.Shutdown)
	}
	if stop := startOpenTUIWatchTriggers(cfg, wd, s.cron); stop != nil {
		s.stops = append(s.stops, stop)
	}
	ag.SetTaskBoardSnapshotter(func() string { return s.taskMgr.Digest(20, 1200) })
	// The periodic self-reflection runs on the seat's own agent and scheduler
	// like on the home shell (it never did before the tui2 wiring audit).
	s.seatReflection()
	resumeNotes := &resumeNoteHolder{}
	s.resumeNotes = resumeNotes
	ag.AddSystemPromptLayer("resume-reconciliation", resumeNotes.get)
	continuity := activateTUISession(ag, backend, store, ses, nil, nil, cfg, s.subMgr, s.cron)
	restoreOpenTUITaskBoard(s.taskMgr, ses)
	startupResumeNote := reconcileOpenTUIResume(resumeNotes, ses, wd)
	applySessionProvider(ag, cfg, ses, nil)
	// The seat's LAN identity is its session's (the nick/role/team that
	// session persisted), not the Room's placeholder - loaded before the
	// fleet adds the seat, so its first roster row carries the id.
	s.preloadLANIdentity()
	// The head built above predates the session (G12): rebuild it once with the
	// seat's own session so the persistent-teams section is right from the
	// first turn.
	refreshAgentSystemPrompt()

	msgs := make([]tui2.Message, 0, 1+len(ses.Messages))
	msgs = append(msgs, messagesFromSession(ses)...)
	msgs = openTUISystemNotices(msgs, continuity)
	// Shown like the home shell's startup note (runOpenTUI appends it once the
	// shell exists); it used to be computed and discarded here (G1).
	msgs = openTUISystemNotices(msgs, []string{startupResumeNote})

	themeName := strings.TrimSpace(cfg.UI.Theme)
	if envTheme := strings.TrimSpace(os.Getenv("GGCODE_TUI_THEME")); envTheme != "" {
		themeName = envTheme
	}
	theme, themeName := tui2.ThemeByName(themeName)
	imagePlan := detectImagePlan(os.Getenv, true)
	summaries := func(activeID, activeTitle string) []tui2.SessionSummary {
		out := loadSessionSummaries(store, wd, activeID, activeTitle)
		s.locks.annotate(out, activeID)
		return out
	}
	name := spec.Name
	// The hidden panel frame must exist before the options capture it as
	// their FrameHost: a nil host mounts the shell on the App root itself,
	// where no screen switcher can hide it (every spawned agent then draws
	// over the current screen). Creating a detached node is safe off the UI
	// thread; only attaching it (Screens.Show) touches the tree.
	s.frame = core.NewNode("tui2.frame.peer." + spec.Name)
	// The agent's own chat. The process's IM manager runs every adapter; a
	// chat bound to this session is this agent's (prompt, approvals, replies
	// - the legacy single-agent path), never a Room post. Its events are
	// stamped with the session so they reach that chat and no other.
	var imMirror *tui2IMMirror
	if h.deps.imMgr != nil {
		s.imEmitter = im.NewIMEmitter(h.deps.imMgr, cfg.Language, wd)
		s.imEmitter.SetSession(ses.ID)
		if mode := strings.TrimSpace(cfg.IM.OutputMode); mode != "" {
			s.imEmitter.SetOutputMode(mode)
		}
		imMirror = newTUI2IMMirror(s.imEmitter, cfg.Language)
		s.imMirror = imMirror
	}
	opts := tui2.Options{
		App:       h.app,
		FrameHost: s.frame,
		NoFocus:   true,
		BackLabel: "← Room",
		OnBack:    func() { h.ui.ShowRoom() },
		// The fleet's commands work from every panel's composer, not only
		// the home one (/room, /agent, /all, /continue used to end as
		// "Unknown command" here); the rest stay this agent's own. Their
		// answers are Room rows, so the Room is shown (Alt+R comes back).
		OnCommand: func(text string) bool {
			if h.ui == nil {
				return false
			}
			if h.ui.Command(text) {
				h.ui.showRoomAfterCommand(text)
				return true
			}
			// /webui, /share, /et, /im, /model... act on the process, not on
			// this agent's session: run them on the home shell as the Room
			// does, instead of refusing them as "not available in this
			// session".
			if isProcessCommand(text) {
				h.ui.runOnHome(name, text)
				return true
			}
			return false
		},
		Theme:     &theme,
		ThemeName: themeName,
		// seat=<name> on the panel's turn goroutine: the observe readings
		// (/api/observe) count a member's goroutines by it.
		SeatName:             spec.Name,
		Language:             cfg.Language,
		ImageProtocol:        imagePlan.Protocol,
		ImageTmuxPassthrough: imagePlan.TmuxPassthrough,
		ImageKittyPlace:      imagePlan.KittyPlace,
		DraftsDir:            tui2.DefaultDraftsDir(),
		Keybindings:          cfg.UI.Keybindings,
		ProfileProvider:      func() []tui2.ProfileInfo { return openTUIProfiles(h.cfgFile) },
		ActiveProfile:        h.cfgFile,
		Title:                tui2.TerminalTitle(wd, cfg.Model),
		StatusLine:           cfg.StatusLine,
		SessionName:          ses.Title,
		Model:                cfg.Model,
		Vendor:               cfg.Vendor,
		Backend:              backend,
		Messages:             msgs,
		Sessions:             summaries(ses.ID, ses.Title),
		ActiveSessionID:      ses.ID,
		ModelOptions:         openTUIModelOptions(cfg),
		BeforeSessionSelect:  func(id string) error { return s.locks.switchTo(id) },
		OnSessionSelect: func(id string) error {
			if err := s.locks.switchTo(id); err != nil {
				return err
			}
			snapshotOpenTUITaskBoard(backend, s.taskMgr, wd)
			loaded, err := store.Load(id)
			if err != nil || loaded == nil {
				if prev := backend.Session(); prev != nil {
					_ = s.locks.switchTo(prev.ID)
				}
				if err == nil {
					err = fmt.Errorf("session %q not found", id)
				}
				return fmt.Errorf("loading session: %w", err)
			}
			notices := activateTUISession(ag, backend, store, loaded, nil, nil, cfg, s.subMgr, s.cron)
			s.shell.SetMessages(messagesFromSession(loaded))
			// Transcript first, then the activation hooks (G1: the entered
			// session's board, note, swarm namespace and agents panel).
			s.afterSeatActivate(loaded)
			applySessionProvider(ag, cfg, loaded, nil)
			appendOpenTUISystemNotices(s.shell, notices)
			s.shell.SetSessions(summaries(loaded.ID, loaded.Title), loaded.ID)
			// The usage row describes the selected session's provider (a session
			// restored on another endpoint than the previous one): re-probe now
			// rather than at the next 60 s tick.
			s.shell.RefreshUsage()
			s.syncRosterSession(loaded.ID)
			s.rebindIM(ses.ID)
			return nil
		},
		OnNewSession: func() {
			ns := newOpenTUISession(cfg, wd)
			if err := s.locks.switchTo(ns.ID); err != nil {
				s.shell.SetStatus("Session lock unavailable: " + err.Error())
				return
			}
			snapshotOpenTUITaskBoard(backend, s.taskMgr, wd)
			if err := store.Save(ns); err != nil {
				debug.Log("peers", "save new session: %v", err)
			}
			activateTUISession(ag, backend, store, ns, nil, nil, cfg, s.subMgr, s.cron)
			s.shell.SetMessages(nil)
			s.afterSeatActivate(ns)
			s.shell.SetSessions(summaries(ns.ID, ns.Title), ns.ID)
			s.shell.SetStatus("Started new session")
			s.shell.RefreshUsage()
			s.syncRosterSession(ns.ID)
			s.rebindIM(ses.ID)
		},
		OnSessionRename: func(id, title string) error {
			target, err := store.Load(id)
			if err != nil {
				return err
			}
			if target == nil {
				return fmt.Errorf("session not found")
			}
			target.Title = title
			target.UpdatedAt = time.Now()
			if err := store.AppendMetaToDisk(target); err != nil {
				return err
			}
			if cur := backend.Session(); cur != nil && cur.ID == id {
				cur.Title = title
				cur.UpdatedAt = target.UpdatedAt
			}
			return nil
		},
		SessionSearch: func(query string, limit int) []tui2.SessionSearchHit {
			return searchSessionsForWorkspace(store, wd, query, limit)
		},
		ConfigProvider: func() []tui2.SettingInfo { return openTUISettingInfos(cfg) },
		StatsProvider:  func() string { return backend.SessionStatsMarkdown() },
		GoalProvider:   func() string { return openTUIGoalReport(wd) },
		// The seat's usage row and /usage describe this seat's own provider:
		// the selection comes from its session first (a seat switched with
		// /model talks to another endpoint than the process default; the
		// config alone would show home's vendor next to another vendor's
		// turns), resolved on the UI thread and probed off it like the home
		// shell. Without this a seat's /usage said "unavailable".
		UsageProvider: func() []tui2.UsageInfo {
			return openTUIUsageInfos(cfg, usageSelectionFor(cfg, backend.Session()))
		},
		UsageResolver: func() func() []tui2.UsageInfo {
			resolved := resolveUsageSelection(cfg, usageSelectionFor(cfg, backend.Session()))
			return func() []tui2.UsageInfo { return openTUIUsageInfosFor(resolved) }
		},
		UsageRetry: func() { openTUIUsageRetry(cfg, usageSelectionFor(cfg, backend.Session())) },
		// /cost, /evidence, /why, /refusals, /traj ... run on this seat's own
		// agent and session (the Room composer forwards them to home, where
		// they describe home's session); the LAN chat report reads the
		// process's hub like every seat's lanchat tool.
		OnDiagnostic: func(kind, arg string) (string, error) {
			return openTUIDiagnostic(s.ag, backend, store, wd, kind, arg, h.deps.lanchat)
		},
		OnExportTrace: func(id string, otel bool) (string, error) {
			return openTUIExportTrace(backend, store, wd, id, otel)
		},
		OnThemeSelect: func(name string) error {
			canon, ok := tui2.CanonicalThemeName(name)
			if !ok {
				return fmt.Errorf("unknown theme %q", name)
			}
			cfg.UI.Theme = canon
			return cfg.Save()
		},
		SettingsProvider: func() tui2.SettingsInput {
			return tui2.SettingsInput{Theme: cfg.UI.Theme, Language: cfg.Language, DefaultMode: cfg.DefaultMode,
				MaxIterations: cfg.MaxIterations, SubagentsTimeout: cfg.SubAgents.Timeout.String()}
		},
		OnSettingsSave: func(in tui2.SettingsInput) error {
			canon, ok := tui2.CanonicalThemeName(in.Theme)
			if !ok {
				return fmt.Errorf("unknown theme %q", in.Theme)
			}
			timeout, err := time.ParseDuration(in.SubagentsTimeout)
			if err != nil {
				return fmt.Errorf("invalid subagent timeout: %w", err)
			}
			cfg.UI.Theme = canon
			cfg.Language = in.Language
			cfg.DefaultMode = in.DefaultMode
			cfg.MaxIterations = in.MaxIterations
			cfg.SubAgents.Timeout = timeout
			if err := cfg.Save(); err != nil {
				return err
			}
			// The prompt carries the reply language and the output style
			// guidance: a saved change must reach the running agent.
			s.refreshPrompt()
			return nil
		},
		OnModelSwitch: s.applyModelSwitch,
		OnStreamEvent: func(ev provider.StreamEvent) {
			if h.fleet != nil {
				// The ring is the agent's transcript memory; the same call
				// announces the transcript item to the fleet's clients (#11).
				h.fleet.RecordStream(name, ev)
				if ev.Type == provider.StreamEventToolCallDone || ev.Type == provider.StreamEventToolResult {
					h.fleet.NoteActivity(ev.Tool.Name)
				}
			}
		},
		OnTurnStart: func() {
			if h.fleet != nil {
				h.fleet.SetStatus(name, true)
			}
		},
		OnTurnFinished: func(failed, canceled bool) {
			if h.fleet != nil {
				// A failed turn is the news (no "said nothing" notice), a
				// canceled one is silent, a finished one ends through SetStatus.
				h.fleet.TurnDone(name, failed, canceled)
			}
		},
		OnTurnError: func(err error) {
			if h.fleet != nil && err != nil {
				h.fleet.Fail(name, err.Error())
			}
		},
		IsVisible: func() bool {
			// The keymap is application-wide: a hidden panel's shortcuts
			// (Shift+Tab, Ctrl+C...) must not act on the screen the human
			// looks at.
			return h.ui == nil || h.ui.screens.IsCurrent(s.frame)
		},
		ApprovalBridge: h.approvalBridgeFor(name, s),
		OnApprovalQueue: func(pending int) {
			s.approvalsPending = pending
			if h.fleet != nil {
				h.fleet.SetApprovals(name, s.badgeCount())
			}
		},
		// A question opens on the panel's own frame. Hidden (the human is on
		// the Room), it used to be invisible: the agent just sat "working".
		// It counts on the badge now, and the Room says where to answer (UX
		// journey 2026-12-29). The hook fires again on every question switch;
		// the notice goes out once per questionnaire.
		OnAskUserQuestion: s.askUserOpened(name),
		OnAskUserResolved: s.askUserResolved(name),
		IsForeground: func() bool {
			// IM = Room (US9) / mobile (US8) / WebUI (US10): with a remote human
			// who can answer, a hidden panel opens its approval dialog right away
			// (on its own frame) so the request reaches that surface's card;
			// otherwise it waits for the panel (fleet_ui).
			return h.ui == nil || h.ui.screens.IsCurrent(s.frame) || h.remoteBound()
		},
		OnRoomToggle: func() bool {
			if h.ui == nil {
				return false
			}
			h.ui.toggle()
			return true
		},
		// The sidebar Room block's click targets (owner report 2027-01-02): a
		// working seat's row opens that seat, the Unread row the Room at its
		// first unread seat, the Approvals row the seat that waits.
		OnShowAgent: func(name string) {
			if h.ui != nil {
				h.ui.ShowAgent(name)
			}
		},
		OnShowRoom: func(firstUnread bool) {
			if h.ui != nil {
				h.ui.ShowRoomAt(firstUnread)
			}
		},
		OnShowApprovals: func() {
			if h.ui != nil {
				h.ui.ShowApprovals()
			}
		},
		OnBoard: func() bool {
			if h.ui == nil {
				return false
			}
			h.ui.ToggleBoard()
			return true
		},
		AgentLabel:      h.seatID(name),
		OnSkillsChanged: refreshAgentSystemPrompt,
	}
	// The seat's session stays resumable: its meta record carries the
	// workspace, and a turn that ends without usage (refused, cancelled,
	// failed) wrote none - a reload then fell back to the process cwd and the
	// Room's next start refused the session as moved (a fresh one every
	// start).
	persist := func() { s.persistMeta() }
	if imMirror != nil {
		opts.OnStreamEvent = func(ev provider.StreamEvent) {
			imMirror.HandleEvent(ev)
			if ev.Type == provider.StreamEventDone {
				persist()
			}
		}
		opts.OnUserPrompt = func(text, sourceAdapter string) {
			imMirror.UserPrompt(text, sourceAdapter)
			persist()
		}
		opts.OnTurnError = func(err error) {
			imMirror.TurnError(err)
			persist()
		}
		opts.OnCronFiring = imMirror.CronFiring
	} else {
		opts.OnStreamEvent = func(ev provider.StreamEvent) {
			if ev.Type == provider.StreamEventDone {
				persist()
			}
		}
		opts.OnTurnError = func(error) { persist() }
	}
	// The shell and its wiring touch the shared App (frames, keymap, panels):
	// they run on the UI thread; the runtime above was built off it.
	h.onUI(func() {
		// The sidebar mirrors the process-level services from the home shell
		// (IM / WebUI / Mobile Connection rows): they run for the whole
		// process, and "unavailable" on an agent panel read as if they had
		// died. The seat's commands still run on the host (OnCommand above).
		if h.homeShell != nil {
			if home := h.homeShell(); home != nil {
				opts.IMProvider, opts.OnWebUIURL, opts.OnShareStatus, opts.OnETunnelStatus = home.StatusProviders()
			}
		}
		// The per-session host callbacks (tasks, cron, MCP, tags, pin,
		// branches, commit/review/init prompts ...) over this seat's own
		// runtime, the same hooks the home shell hands its panel.
		s.wireSeatHostOptions(&opts, seatHostDeps{
			mcpMgr: mcpMgr, pluginMgr: rt.PluginManager, commandMgr: commandMgr, summaries: summaries,
		})
		// The IM panel acts on THIS agent's own config and workspace: a binding
		// made from a seat's panel is the seat's (BindAdapterToWorkspace lands in
		// its workspace, the chat routes to its session through imBridge), not
		// home's - in Room mode home is just the seat the process was started
		// with (owner rule 2027-01-01). The sidebar's status rows above still
		// mirror the process's services from the home shell.
		if s.imEmitter != nil {
			wireOpenTUIIMPanel(&opts, openTUIIMPanelDeps{cfg: cfg, imMgr: h.deps.imMgr, imEmitter: s.imEmitter, workingDir: wd, storeDir: store.Dir()})
		}
		sh := tui2.New(opts)
		s.shell = sh
		if h.deps.imMgr != nil && s.imEmitter != nil {
			s.imBridge = &tui2IMBridge{
				shell:   func() *tui2.Shell { return s.shell },
				emitter: s.imEmitter,
				lang:    cfg.Language,
				// This chat is the agent's: the prompt and approval paths
				// of its own shell, never the Room relay.
				private: true,
				fleetCommand: func(adapter, text string) string {
					if h.ui == nil {
						return ""
					}
					if err := h.ui.CommandFromRemote(adapter, text); err != nil {
						return "❌ " + err.Error()
					}
					return ""
				},
				remote: newTUI2RemoteSlash(tui2RemoteSlashOptions{
					Manager:          h.deps.imMgr,
					Agent:            func() *agent.Agent { return s.ag },
					WorkingDir:       wd,
					Config:           cfg,
					RoomUp:           func() bool { return h.deps.imMgr.Room() != nil },
					SwitchMode:       func(mode string) error { return sh.SetPermissionModeExternal(mode) },
					ApplyModelSwitch: s.applyModelSwitch,
					UIPost:           func(fn func()) { sh.Post(fn) },
					OnRestart: func(debugMode bool) (string, error) {
						// The process restart is not a home privilege: the seat's
						// `restart` tool requester arms the same exec (wired by
						// wireSeatTools below; looked up at call time).
						if rt, ok := registry.Get("restart"); ok {
							if rtt, ok := rt.(*toolpkg.RestartTool); ok && rtt.Requester != nil {
								rtt.Requester.RequestRestart("IM /restart", debugMode)
								if debugMode {
									return "Restarting with debug logging (GGCODE_DEBUG=1)...", nil
								}
								return "Restarting...", nil
							}
						}
						return "", errors.New("restart is not available in this host")
					},
				}),
			}
			h.deps.imMgr.SetAdapterConfig(wd, cfg.IMSnapshot())
			if err := h.deps.imMgr.BindAgentSession(wd, ses.ID, s.imBridge); err != nil {
				debug.Log("peers", "im: agent session %s (%s): %v", name, wd, err)
			}
		}
		deps := tui2RuntimeDeps{
			mcpMgr: mcpMgr, pluginMgr: rt.PluginManager, subMgr: s.subMgr, prov: prov,
			commandMgr: commandMgr, systemPromptBuilder: skillTool.SystemPromptBuilder,
			taskMgr: s.taskMgr, cronScheduler: s.cron, configPath: h.cfgFile, core: rt, acpMgr: s.acpMgr,
			refreshSystemPrompt: refreshAgentSystemPrompt,
			lanchat:             h.deps.lanchat,
			// The host's active mobile share (fleet_tunnel_hooks.go), so the
			// sub-agent/teammate mirror wireOpenTUIRuntime installs on the
			// seat's manager reaches the phone from a seat too (D4). Without
			// it the projection's broker() was nil and every callback returned
			// before pushing (tui2-tool-wiring audit, P3).
			shareBroker: h.tunnelBroker,
		}
		wireOpenTUIAskUser(registry, sh)
		installOpenTUICronEnqueue(sh, s.cron)
		if stop := wireOpenTUIIntentions(sh, registry, wd); stop != nil {
			s.stops = append(s.stops, stop)
		}
		// The seat's displayed status follows its children (sub-agents,
		// teammates, named agents): the runtime wiring calls the hook from the
		// managers' own callbacks - its sub-agent manager here, and the swarm
		// manager onSwarmReady assigns below before any callback can fire -
		// and the fleet folds the report into the status (peers.SetChildActivity).
		// Routing never reads it: a mention still starts a normal turn
		// (peers.Agent.Busy, child_activity.go).
		deps.onChildActivity = func() {
			if h.fleet != nil {
				act := childActivityOf(s.subMgr, s.swarmMgr)
				postUI(h.app, func() { h.fleet.SetChildActivity(name, act) })
			}
		}
		wireOpenTUIRuntime(sh, ag, policy, cfg, registry, wd, ses.ID, deps, backend, func(m *swarm.Manager) { s.swarmMgr = m })
		s.acpMgr.SetApprovalHandler(sh.RequestApproval)
		// The LAN chat tool for a member: it reads the LAN (list, history,
		// receipts) but never messages it itself - registerPeersTools wraps it
		// in the guard (fleet_lan.go). Without it here the guard had nothing
		// to wrap and every member lacked lanchat entirely (owner report
		// 2026-12-30: a question about the LAN members went host -> two
		// members -> "no lanchat tool" and back, unanswered).
		registerOpenTUILanChatToolAs(registry, h.deps.lanchat, cfg, seatLANIdentity(spec))
		if h.registerPeersTools != nil && h.fleet != nil {
			_ = h.registerPeersTools(registry, h.fleet, name)
		}
		if spec.Role == peers.RoleRoom {
			if n := restrictRoomTools(registry); n > 0 {
				debug.Log("peers", "room host: %d tools outside the allowlist removed", n)
			}
		}
		// The host-dependent builtin tools (im, runtime, send_file_to_mobile)
		// answer from this seat's own session and the process's services.
		s.wireSeatTools(registry, policy, sh)
		h.rememberSeat(name, s)
		if stop := startTUI2CommandReload(commandMgr, refreshAgentSystemPrompt); stop != nil {
			s.stops = append(s.stops, stop)
		}
		h.ui.RegisterAgent(spec.Name, s.frame, sh)
	})
	return s, nil
}

// applyModelSwitch persists the per-session model selection of this agent only
// (the config's active selection is process-global, so only the session and
// the agent change).
func (s *peerSeat) applyModelSwitch(vendor, endpoint, model string) error {
	if s.cfg == nil {
		return fmt.Errorf("config unavailable")
	}
	resolved, prov, err := agentruntime.ResolveSelection(s.cfg, vendor, endpoint, model)
	if err != nil {
		return err
	}
	agentruntime.ApplyProviderToAgent(s.ag, prov, resolved)
	cur := s.backend.Session()
	if cur == nil {
		ses, err := s.store.Load(s.ag.SessionID())
		if err == nil {
			cur = ses
		}
	}
	if cur != nil {
		cur.Vendor, cur.Endpoint, cur.Model = vendor, endpoint, model
		cur.UpdatedAt = time.Now()
		if err := s.store.AppendMetaToDisk(cur); err != nil {
			debug.Log("peers", "persist model switch: %v", err)
		}
		s.shell.SetSessions(loadSessionSummaries(s.store, s.spec.Workspace, cur.ID, cur.Title), cur.ID)
		s.shell.RefreshUsage()
	}
	if s.host.fleet != nil {
		if a, ok := s.host.fleet.Agent(s.spec.Name); ok {
			s.host.fleet.SetAgentModel(a.Name, model)
		}
	}
	return nil
}

// syncRosterSession records the agent's current session in the roster.
// SessionID reports the session the runtime currently runs (the fleet records
// it in the roster).
func (s *peerSeat) SessionID() string { return s.ag.SessionID() }

func (s *peerSeat) syncRosterSession(id string) {
	if s.host.fleet != nil {
		s.host.fleet.SetAgentSession(s.spec.Name, id)
	}
}

// persistMeta writes the session's meta record (title, model, workspace)
// once the store deems it worth keeping; a session without one reloads with
// the process cwd as its workspace.
func (s *peerSeat) persistMeta() {
	if s == nil || s.store == nil || s.backend == nil {
		return
	}
	if ses := s.backend.Session(); ses != nil {
		if err := s.store.AppendMetaToDisk(ses); err != nil {
			debug.Log("peers", "persist session meta %s: %v", ses.ID, err)
		}
	}
}

// rebindIM moves the agent's chat registration to the session the runtime
// now runs (a session switch in the panel): the old session's bindings stop
// being this process's, the new one's load and start.
func (s *peerSeat) rebindIM(oldSessionID string) {
	mgr := s.host.deps.imMgr
	if mgr == nil || s.imBridge == nil {
		return
	}
	newID := s.ag.SessionID()
	if oldSessionID != "" && oldSessionID != newID {
		mgr.UnbindAgentSession(oldSessionID)
	}
	s.imEmitter.SetSession(newID)
	if err := mgr.BindAgentSession(s.spec.Workspace, newID, s.imBridge); err != nil {
		debug.Log("peers", "im: rebind agent session %s -> %s: %v", oldSessionID, newID, err)
	}
}

// Submit implements peers.Runner: starts a turn when idle, queues the text
// for the next LLM round when busy (Shell.Submit's own queue).
func (s *peerSeat) Submit(text string) error {
	if s.shell == nil {
		return errors.New("seat not ready")
	}
	s.shell.SubmitExternal(text)
	return nil
}

// SubmitImages implements peers.ImageRunner: a Room post that woke the seat
// with images - they travel with the turn as the home panel's pasted image
// does (Shell.SubmitExternalImages: the same image blocks, a path hint, and
// a notice in the panel for one that cannot be read; the text keeps the
// markers). The seat has no shell yet: the same refusal as Submit.
func (s *peerSeat) SubmitImages(text string, images []string) error {
	if s.shell == nil {
		return errors.New("seat not ready")
	}
	s.shell.SubmitExternalImages("", text, images)
	return nil
}

// Busy reports whether a turn is running.
func (s *peerSeat) Busy() bool { return s.shell != nil && s.shell.Running() }

// Cancel aborts the running turn.
func (s *peerSeat) Cancel() error {
	if s.shell != nil {
		s.shell.CancelRunExternal()
	}
	return nil
}

// Close releases the seat: services in reverse order, the session lock, the
// frame, and the runtime.
func (s *peerSeat) Close() error {
	var err error
	s.once.Do(func() {
		// A session that never got a message is deleted as litter by the
		// store's repair on the next start; the roster must not keep
		// pointing at it (the rebuild then starts a fresh one).
		willCleanup := false
		if s.store != nil && s.backend != nil {
			if ses := s.backend.Session(); ses != nil && s.store.WillCleanupIfEmpty(ses) {
				s.syncRosterSession("")
				willCleanup = true
			}
		}
		// The agent's chat leaves with it: no longer this process's, so the
		// workspace's next run owns it again; a session deleted as litter
		// must not stay recorded as the chat's owner.
		if mgr := s.host.deps.imMgr; mgr != nil {
			sid := s.ag.SessionID()
			mgr.UnbindAgentSession(sid)
			if willCleanup && sid != "" {
				mgr.ClearSessionBindings(sid)
			}
		}
		// The panel's ambient usage probe stops with the seat (the UI path
		// already did in retirePanel; fleet CloseAll at shutdown comes here
		// from another goroutine). The ticker handles are UI-thread state, so
		// the stop goes through the shell's dispatch rather than racing it.
		if s.shell != nil {
			s.shell.Post(func() { s.shell.StopSidebarUsage() })
		}
		for i := len(s.stops) - 1; i >= 0; i-- {
			if s.stops[i] == nil {
				continue
			}
			if e := safeStop(s.stops[i]); e != nil && err == nil {
				err = e
			}
		}
		if s.frame != nil {
			s.host.ui.screens.Remove(s.frame)
		}
		if s.acpMgr != nil {
			s.acpMgr.SetApprovalHandler(nil)
		}
	})
	return err
}

func safeStop(fn func()) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("stop panicked: %v", r)
		}
	}()
	fn()
	return nil
}

// postUI runs fn on the App's UI thread without waiting for it. The fleet's
// agent fields (Status, Child ...) are written there - SetStatus comes from
// the shell's own turn callbacks on that thread - and the Room's refresh reads
// them unlocked, so a report from another goroutine (the sub-agent and swarm
// managers call their callbacks on their own goroutines) hops over instead of
// writing in place. It must not wait for the UI thread: a cancel cascade there
// waits for the managers' goroutines. Without an App (a headless host, tests)
// fn runs inline.
func postUI(app *opentui.App, fn func()) {
	if app == nil {
		fn()
		return
	}
	app.Post(fn)
}

// build is the peers.Builder for the host.
// onUI runs fn on the App's UI thread and waits for it. Agents are built
// from background goroutines (roster restore, spawn tool); everything that
// mutates the shared node tree must go through here.
func (h *peerHost) onUI(fn func()) {
	if h.app == nil {
		fn()
		return
	}
	done := make(chan struct{})
	h.app.Post(func() {
		defer close(done)
		fn()
	})
	<-done
}

func (h *peerHost) build(spec peers.AgentSpec) (peers.Runner, error) {
	if h.fleet != nil && h.fleet.ResolveSpec != nil {
		resolved, err := h.fleet.ResolveSpec(spec)
		if err != nil {
			return nil, err
		}
		spec = resolved
	}
	seat, err := h.buildPeerSeat(spec)
	if err != nil {
		return nil, err
	}
	return seat, nil
}

var _ = filepath.Clean

// homeSeat adapts the home agent's existing Shell to peers.Runner.
type homeSeat struct {
	shell func() *tui2.Shell
}

// live returns the home shell, or nil when the process has none (a fleet
// whose home was registered without a UI, as tests do).
func (h homeSeat) live() *tui2.Shell {
	if h.shell == nil {
		return nil
	}
	return h.shell()
}

func (h homeSeat) Submit(text string) error {
	sh := h.live()
	if sh == nil {
		return errors.New("home shell not ready")
	}
	sh.SubmitExternal(text)
	return nil
}

// SubmitImages implements peers.ImageRunner for the home agent (a Room post
// that woke it with images): the shell reads them like a pasted image.
func (h homeSeat) SubmitImages(text string, images []string) error {
	sh := h.live()
	if sh == nil {
		return errors.New("home shell not ready")
	}
	sh.SubmitExternalImages("", text, images)
	return nil
}

func (h homeSeat) Busy() bool {
	sh := h.live()
	return sh != nil && sh.Running()
}

func (h homeSeat) Cancel() error {
	if sh := h.live(); sh != nil {
		sh.CancelRunExternal()
	}
	return nil
}

// Close is a no-op: the home agent's lifetime is the process.
func (h homeSeat) Close() error { return nil }

// searchSessionsForWorkspace narrows the store's search to one workspace.
func searchSessionsForWorkspace(store session.Store, workspace, query string, limit int) []tui2.SessionSearchHit {
	if limit <= 0 {
		limit = 20
	}
	jsonl, ok := store.(*session.JSONLStore)
	if !ok {
		return nil
	}
	hits, err := jsonl.SearchSessions(query, limit*4)
	if err != nil {
		return nil
	}
	out := make([]tui2.SessionSearchHit, 0, limit)
	for _, hit := range hits {
		if len(out) >= limit {
			break
		}
		ses, err := store.Load(hit.SessionID)
		if err != nil || ses == nil || !agentruntime.WorkspaceMatches(ses.Workspace, workspace) {
			continue
		}
		out = append(out, tui2.SessionSearchHit{SessionID: hit.SessionID, Title: hit.Title, Role: hit.Role, Snippet: hit.Snippet, Timestamp: hit.Timestamp.Format(time.RFC3339)})
	}
	return out
}

// resolveSpawnWorkspace resolves the workspace argument of a spawn relative to
// the host workspace (../x); empty means a fresh worktree of the host.
func resolveSpawnWorkspace(hostWorkspace, arg string) (string, error) {
	if strings.TrimSpace(arg) == "" {
		return "", nil
	}
	if filepath.IsAbs(arg) {
		return filepath.Clean(arg), nil
	}
	return filepath.Clean(filepath.Join(hostWorkspace, arg)), nil
}

var _ = context.Background

// seatLockNotice says why a seat did not get the session it was asked for:
// the holder's PID when another instance holds it, the error when the lock
// check failed. trf localizes the sentence (the host's catalog).
func seatLockNotice(trf func(format string, args ...any) string, name string, requested, next *session.Session, held bool, reason error) string {
	var se *tui2.SessionLockError
	if held && errors.As(reason, &se) {
		return trf("%s wanted to load session %s, which another instance holds (PID %d); started a fresh one (%s) instead",
			name, shortSession(requested.ID), se.PID, shortSession(next.ID))
	}
	return trf("%s wanted to load session %s, whose lock check failed (%v); started a fresh one (%s) instead",
		name, shortSession(requested.ID), reason, shortSession(next.ID))
}
