package main

import (
	"github.com/topcheer/ggcode/internal/agentruntime"
	commandspkg "github.com/topcheer/ggcode/internal/commands"
	"github.com/topcheer/ggcode/internal/cron"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/plugin"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
)

// Seat host parity (tui2 wiring audit, 2026-12-31): a seat is "a full
// runtime built from its workspace exactly like a standalone instance", but
// only its agent side was. Its Shell got no per-session host callbacks, so
// the panel answered "... is unavailable in this session" for /tasks, /cron,
// /mcp, /plugins, /tag, /pin, /commit, /review, /init, /bug, /reflect,
// /branches and /delete while the seat's own model drove the very managers
// those panels show (task_*, cron_*, mcp tools). The home shell's callbacks
// are shared through tui2SessionHooks (tui2_host_hooks.go); this file hands
// the same hooks to a seat over the seat's own runtime, plus the few that
// are seat-specific because the Room roster and the IM binding follow the
// active session.

// seatHostDeps are the parts of buildPeerSeat the host callbacks need that
// are not stored on peerSeat.
type seatHostDeps struct {
	mcpMgr     *plugin.MCPManager
	pluginMgr  *plugin.Manager
	commandMgr *commandspkg.Manager
	// summaries reloads the seat's session list for its workspace.
	summaries func(activeID, activeTitle string) []tui2.SessionSummary
}

// wireSeatHostOptions sets the per-session host callbacks on a seat's shell
// options: the shared hooks over the seat's own store, backend, managers and
// config, so its panels drive what its model drives.
func (s *peerSeat) wireSeatHostOptions(opts *tui2.Options, d seatHostDeps) {
	if opts == nil || s == nil {
		return
	}
	h := s.host
	cfg, wd, store, ag, backend := s.cfg, s.spec.Workspace, s.store, s.ag, s.backend
	hooks := tui2SessionHooks{
		cfg: cfg, wd: wd, store: store, ag: ag, backend: backend,
		taskMgr: s.taskMgr, cron: s.cron, mcpMgr: d.mcpMgr, pluginMgr: d.pluginMgr,
	}
	opts.OnSessionTags = hooks.SessionTags()
	opts.OnSessionPin = hooks.SessionPin(func(activeID, activeTitle string) {
		s.shell.SetSessions(d.summaries(activeID, activeTitle), activeID)
	})
	opts.OnSessionBranches = hooks.Branches
	opts.OnSessionBranch = func(dropRounds int, rewind bool) (tui2.BranchResult, error) {
		// The branch copies the stored board: make sure it is current.
		snapshotOpenTUITaskBoard(backend, s.taskMgr, wd)
		oldID := ""
		if cur := backend.Session(); cur != nil {
			oldID = cur.ID
		}
		// G2 (seat lifecycle audit, 2026-12-31): no process IM manager and no LAN
		// hub here, like every other seat activation - bindOpenTUIIMSession
		// would re-point the PROCESS IM active session at the seat's branch (and
		// migrate the workspace's binding ownership to it) and the hub would
		// re-point LAN persistence to the branch's directory. The seat rebinds
		// its own bridge right after (rebindIM).
		result, err := openTUIBranchSession(ag, backend, cfg, nil, nil, store, wd, dropRounds, rewind, s.locks, s.subMgr, s.cron)
		if err == nil {
			branchID := result.Summary.ID
			if branchID == "" {
				if cur := backend.Session(); cur != nil {
					branchID = cur.ID
				}
			}
			// The Room resumes the branch on restart and the agent's own
			// chat follows it, exactly as after a session switch; the branch is
			// the entered session for the activation chain too (G1: board, note,
			// swarm namespace, agents panel).
			s.afterSeatActivate(backend.Session())
			s.shell.RefreshUsage()
			s.syncRosterSession(branchID)
			s.rebindIM(oldID)
		}
		return result, err
	}
	opts.OnSessionDelete = func(id string) error {
		cur := backend.Session()
		deletingActive := cur != nil && cur.ID == id
		if err := store.Delete(id); err != nil {
			return err
		}
		if !deletingActive {
			if cur != nil {
				s.shell.SetSessions(d.summaries(cur.ID, cur.Title), cur.ID)
			}
			s.shell.SetStatus("Deleted session")
			return nil
		}
		// Deleting the active session starts a fresh one under the same
		// discipline as /new (lock, activate, roster, IM binding).
		ns := newOpenTUISession(cfg, wd)
		if err := s.locks.switchTo(ns.ID); err != nil {
			s.shell.SetStatus("Session lock unavailable: " + err.Error())
			return nil
		}
		if err := store.Save(ns); err != nil {
			debug.Log("peers", "save replacement session: %v", err)
		}
		activateTUISession(ag, backend, store, ns, nil, nil, cfg, s.subMgr, s.cron)
		s.shell.SetMessages(nil)
		// Transcript first, then the activation hooks (G1).
		s.afterSeatActivate(ns)
		s.shell.SetSessions(d.summaries(ns.ID, ns.Title), ns.ID)
		s.shell.SetStatus("Deleted session \u00b7 started new session")
		s.shell.RefreshUsage()
		s.syncRosterSession(ns.ID)
		s.rebindIM(cur.ID)
		return nil
	}
	opts.OnTurnComplete = func() {
		// The session list shows the active session's updated title/preview
		// after a turn, like the home sidebar.
		if cur := backend.Session(); cur != nil {
			s.shell.SetSessions(d.summaries(cur.ID, cur.Title), cur.ID)
		}
	}
	opts.TaskProvider, opts.OnTaskStatus = hooks.TaskProviders()
	cronHooks := hooks.CronHooks()
	opts.CronProvider = cronHooks.Provider
	opts.OnCronAction = cronHooks.Action
	opts.OnCronCreate = cronHooks.Create
	opts.OnCronUpdate = cronHooks.Update
	opts.OnCronValidate = cronHooks.Validate
	mcpHooks := hooks.MCPHooks()
	opts.MCPProvider = mcpHooks.Provider
	opts.OnMCPAction = mcpHooks.Action
	opts.MCPConfigProvider = mcpHooks.ConfigProvider
	opts.OnMCPSave = mcpHooks.Save
	opts.OnMCPOAuthLogin = mcpHooks.OAuthLogin
	opts.OnMCPOAuthReset = mcpHooks.OAuthReset
	opts.OnMCPDelete = mcpHooks.Delete
	opts.MCPOAuthProvider = mcpHooks.OAuthHealth
	// .ggcode/commands/*.md typed in a seat's composer expand and complete
	// like on the home shell (the seat's own command manager).
	opts.CustomCommands = newTUI2CustomCommands(d.commandMgr, func() string { return wd })
	opts.OnInitProject = hooks.InitProject()
	opts.OnCommitPrompt = hooks.CommitPrompt()
	opts.OnReviewPrompt = hooks.ReviewPrompt()
	opts.OnReflect = hooks.Reflect()
	opts.OnBugReport = hooks.BugReport()
	opts.OnGuidance = hooks.Guidance()
	opts.PluginProvider = hooks.PluginProvider()
	// The LAN chat report reads the process's hub, like the seat's lanchat
	// tool (openTUIDiagnostic above already does).
	opts.OnLanChatReport = func() string { return openTUILanChatReport(h.deps.lanchat, seatLANIdentity(s.spec), "") }
	opts.LANChat = newPeerSeatLanChatSink(h, s)
	// /nick changes the seat's own LAN identity (the home shell changes the
	// process identity; a seat must not).
	if seat := seatLANIdentity(s.spec); seat != "" {
		seatName := seat
		opts.OnNickChange = func(input string) (string, error) {
			return openTUILanChatSeatNick(h.deps.lanchat, seatName, input)
		}
	}
	opts.OnVendorLogin = openTUIVendorLogin
	opts.OnVendorLogout = openTUIVendorLogout
	opts.OnOpenURL = openTUI2Browser
	opts.OnTmuxCommand = func(arg string) (string, error) { return openTUITmuxCommand(wd, arg) }
	wireSeatExtraHooks(opts, h, s)
}

// wireSeatTools connects the builtin tools that stay registered but answer
// "not available" without a host: `im` (the process's IM manager, the one
// the seat's own chat is bound through), `runtime` (the seat's own session,
// mode and provider) and `send_file_to_mobile` (the active mobile share's
// broker, process-wide). start_share/stop_share stay unwired on purpose: a
// share is started from the home shell (/share is a process command).
func (s *peerSeat) wireSeatTools(registry *toolpkg.Registry, policy permission.PermissionPolicy, sh tui2RestartShell) {
	if registry == nil || s == nil {
		return
	}
	h := s.host
	if h.deps.imMgr != nil {
		if t, ok := registry.Get("im"); ok {
			if imTool, ok := t.(toolpkg.IMTool); ok {
				imTool.Manager = im.NewToolManagerAdapter(h.deps.imMgr)
				registry.Unregister("im")
				_ = registry.Register(imTool)
			}
		}
	}
	wireOpenTUIRuntimeTool(registry, &openTUIRuntimeStatus{
		cfg: s.cfg, ag: s.ag, policy: policy,
		session: func() string {
			if cur := s.backend.Session(); cur != nil {
				return cur.ID
			}
			return s.ag.SessionID()
		},
		imMgr:   h.deps.imMgr,
		mobile:  s.seatMobileInfo,
		etunnel: s.seatEtunnelInfo,
	})
	if t, ok := registry.Get(toolpkg.MobileFileTool{}.Name()); ok {
		if mft, ok := t.(toolpkg.MobileFileTool); ok {
			mft.Sender = tui2MobileFileSender{broker: h.tunnelBroker}
			registry.Unregister(mft.Name())
			_ = registry.Register(mft)
		}
	}
	// `restart` is a process capability, not a home privilege (owner: in Room
	// mode home is just the seat bound to the launching workspace). The
	// requester watches THIS seat's turn for idle, nudges this seat's own
	// session after the resume and names the seat in the Room notice before
	// the exec. Without a process restart (tests, hosts with no TUI) the tool
	// stays hidden as before.
	if h.deps.restartNow != nil && sh != nil {
		wireOpenTUIRestartTool(registry, sh, s.cron, h.deps.restartNow, s.spec.Name, roomNoticePoster(h.fleet))
	}
}

// seatMobileInfo reports the active mobile share from the fleet's broker
// (the broker every seat's approvals are mirrored to).
func (s *peerSeat) seatMobileInfo() toolpkg.RuntimeMobileInfo {
	var info toolpkg.RuntimeMobileInfo
	if broker := s.host.tunnelBroker(); broker != nil {
		info.SessionID = broker.SessionID()
		info.Connected = info.SessionID != ""
	}
	return info
}

// seatEtunnelInfo reads the /et state from the home shell's status provider
// (the tunnel is process-wide); zero when there is no home shell.
func (s *peerSeat) seatEtunnelInfo() toolpkg.RuntimeEtunnelInfo {
	if s.host.homeShell == nil {
		return toolpkg.RuntimeEtunnelInfo{}
	}
	home := s.host.homeShell()
	if home == nil {
		return toolpkg.RuntimeEtunnelInfo{}
	}
	_, _, _, etunnel := home.StatusProviders()
	if etunnel == nil {
		return toolpkg.RuntimeEtunnelInfo{}
	}
	st := etunnel()
	return toolpkg.RuntimeEtunnelInfo{Active: st.Active, URL: st.URL, Subdomain: st.Subdomain}
}

// seatReflection runs the periodic self-reflection on the seat's own agent
// with the seat's own scheduler, like the home shell does.
func (s *peerSeat) seatReflection() {
	agentruntime.SetupReflection(s.ag, func() *cron.Scheduler { return s.cron })
}
