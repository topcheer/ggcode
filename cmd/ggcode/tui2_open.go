package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"

	"github.com/topcheer/go-opentui/core"
	"strings"
	"sync"
	"time"

	etunnel "github.com/topcheer/etunnel/sdk"
	"github.com/topcheer/ggcode/internal/a2a"
	"github.com/topcheer/ggcode/internal/acpclient"
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	auth "github.com/topcheer/ggcode/internal/auth"
	commandspkg "github.com/topcheer/ggcode/internal/commands"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/cron"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/memory"
	"github.com/topcheer/ggcode/internal/memreclaim"
	"github.com/topcheer/ggcode/internal/metrics"
	"github.com/topcheer/ggcode/internal/observe"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/plugin"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/restart"
	"github.com/topcheer/ggcode/internal/runfile"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/stream"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/task"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/tunnel"
	"github.com/topcheer/ggcode/internal/update"
	"github.com/topcheer/ggcode/internal/util"
	"github.com/topcheer/ggcode/internal/version"
	"github.com/topcheer/ggcode/internal/webui"
)

// tui2RunfileState tracks the active WebUI port file for the opentui
// frontend. Legacy writes it from the REPL's session-created callback; tui2
// needs the same discovery surface for one-shot/remote clients.
var tui2RunfileState struct {
	sync.Mutex
	addr, token, mode, workspace, sessionID string
}

func setTUI2WebUIRunfile(addr, token, mode, workspace string) {
	tui2RunfileState.Lock()
	tui2RunfileState.addr = addr
	tui2RunfileState.token = token
	tui2RunfileState.mode = mode
	tui2RunfileState.workspace = workspace
	sessionID := tui2RunfileState.sessionID
	tui2RunfileState.Unlock()
	writeTUI2PortFile(sessionID)
}

func writeTUI2PortFile(sessionID string) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || sessionID == "__new__" {
		return
	}
	tui2RunfileState.Lock()
	tui2RunfileState.sessionID = sessionID
	addr := tui2RunfileState.addr
	token := tui2RunfileState.token
	mode := tui2RunfileState.mode
	workspace := tui2RunfileState.workspace
	tui2RunfileState.Unlock()
	if addr == "" {
		return
	}
	if err := runfile.Write(runfile.PortFile{
		Addr: addr, Token: token, PID: os.Getpid(), SessionID: sessionID,
		Workspace: workspace, Mode: mode,
	}); err != nil {
		debug.Log("tui2", "write port file for session %s: %v", sessionID, err)
	}
}

func removeTUI2PortFile() {
	tui2RunfileState.Lock()
	sessionID := tui2RunfileState.sessionID
	tui2RunfileState.sessionID = ""
	tui2RunfileState.Unlock()
	if sessionID != "" {
		runfile.Remove(sessionID)
	}
}

// openTUIProjectMemoryInitTarget returns the AGENTS.md path that should be
// offered for creation, or "" when the workspace does not need the prompt.
func openTUIProjectMemoryInitTarget(workingDir string) string {
	workingDir = strings.TrimSpace(workingDir)
	if workingDir == "" {
		return ""
	}
	if home := util.HomeDir(); home != "" &&
		filepath.Clean(workingDir) == filepath.Clean(home) {
		return ""
	}
	target, existing, err := memory.ResolveProjectMemoryInitTarget(workingDir)
	if err != nil || len(existing) > 0 {
		return ""
	}
	entries, err := os.ReadDir(workingDir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			return target
		}
	}
	return ""
}

// openTUIProjectMemoryNotice mirrors the legacy TUI's startup check: a
// non-HOME workspace with project files but no AGENTS.md gets a reminder to
// run /init. Empty directories and existing project-memory files stay quiet.
func openTUIProjectMemoryNotice(workingDir string) string {
	target := openTUIProjectMemoryInitTarget(workingDir)
	if target == "" {
		return ""
	}
	return fmt.Sprintf("No AGENTS.md found in this project. Run /init to create %s with repository-specific guidance.", target)
}

// tui2RuntimeDeps carries runtime services from root into the opentui shell.
type tui2RuntimeDeps struct {
	mcpMgr              *plugin.MCPManager
	imMgr               *im.Manager
	subMgr              *subagent.Manager
	a2aServer           *a2a.Server
	prov                provider.Provider
	commandMgr          *commandspkg.Manager
	systemPromptBuilder func(task, agentType string) string
	taskMgr             *task.Manager
	cronScheduler       *cron.Scheduler
	pluginMgr           *plugin.Manager
	lanchat             *lanchat.Hub
	// lanChatSink is the home shell's LAN chat sink. A seat's sink prefers it
	// for approvals so both surfaces dispatch through the same Room relay and
	// receipt path (seat LAN surface audit 2026-12-31, G3).
	lanChatSink         *tui2LanChatSink
	configPath          string
	openSessionsOnStart bool
	core                *agentruntime.InteractiveRuntimeCore
	acpMgr              *acpclient.ClientManager
	refreshSystemPrompt func()
	// shareBroker returns the broker of the active mobile share (nil when
	// none) so the runtime wiring can mirror sub-agent/teammate activity to
	// the phone without owning the share host (D4, S4#43 S4#54). Filled by
	// runOpenTUI once the host exists.
	shareBroker func() *tunnel.Broker
	// fleet is the main-agent fleet of the process (nil until the home shell
	// exists); fleetUI is its TUI side.
	fleet   *peers.Fleet
	fleetUI *fleetUI
	// observeSeats sizes every hosted agent for the WebUI's /api/observe
	// readings (set by startFleet once the peer host exists).
	observeSeats func() []observe.Seat
	// fleetLAN relays the Room to LAN chat when the fleet has a Room host
	// (fleet_lan.go); nil keeps the legacy LAN chat path.
	fleetLAN *fleetLAN
	// webuiSrv is the hosted WebUI server (nil without a config); the fleet
	// is injected into it as a client-events source when it starts (#11).
	webuiSrv *webui.Server
	// webuiBridge resolves the home chat bridge (its interaction hub carries
	// the agents' approval cards to the browser tabs, named per agent).
	webuiBridge func() *webui.TUIChatBridge
	// onShareBroker runs when a mobile share broker exists (set by startFleet
	// when there is a fleet: the broker gets the fleet faces, tasks.md #19).
	onShareBroker func(*tunnel.Broker)
	// bypass is the process permission mode (spawned agents inherit it).
	bypass bool
	// a2aRegistry is the LAN A2A registry (nil when A2A is disabled or its
	// start failed): the hosted WebUI's /api/a2a/discover reads the cached
	// instances from it, as the daemon's does (daemon.go SetA2ADiscoverFn).
	a2aRegistry *a2a.Registry
	// a2aHandler is the A2A task handler (nil when A2A is off): its task
	// lifecycle events (start / complete / cancel / input-required) are
	// surfaced in the home shell and on IM, as the daemon does with
	// SetOnTaskEvent.
	a2aHandler *a2a.TaskHandler
	// etCtl drives the /et WebUI tunnel (nil without a WebUI); the hosted
	// WebUI's /api/tunnel/status reports it under "et" next to the mobile
	// share under "share" (the nested shape web/src/api/tunnel.ts reads).
	etCtl *webui.TunnelCtl
}

// newOpenTUITunnelHost returns the runtime-owned tunnel host. The host is
// created by agentruntime with P2P enabled and a projection broker; a bare
// &TunnelHost{} has neither, which silently dropped every mobile push.
func newOpenTUITunnelHost(core *agentruntime.InteractiveRuntimeCore) *agentruntime.TunnelHost {
	if core != nil && core.Tunnel != nil {
		return core.Tunnel
	}
	return agentruntime.NewTunnelHost()
}

// bindOpenTUITunnelSession points the mobile-share projection at the active
// session so replay, live pushes and P2P/relay routing follow session switches.
// While a share is live the online broker is re-bound to the new session as
// well (replay + active-session announce), like the legacy TUI's
// announceTunnelActiveSession; otherwise the phone keeps the old session's id
// and shows none of the new session's events.
// rebindOpenTUISwarm keeps the swarm manager's team namespace on the session
// the backend is actually serving. Every path that changes the active session
// must call this, not just the sidebar's SelectSession path: a fresh session
// starts with an empty namespace (team_create rejects it), and /new, deleting
// the active session and branch switches all move the backend without going
// through OnSessionSelect.
func rebindOpenTUISwarm(mgr *swarm.Manager, sessionID string) {
	if mgr == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	if mgr.SessionNamespace() != sessionID {
		mgr.RebindSession(sessionID)
	}
}

// openTUICancelSubagents builds the TUI2 cancel cascade: Shell.CancelRun calls
// it to stop the turn's sub-agents. It deliberately takes only the sub-agent
// manager - persistent swarm teams survive an interrupted turn (#5856), so
// only an explicit teammate_shutdown / team_delete stops them.
func openTUICancelSubagents(subMgr *subagent.Manager) func() {
	if subMgr == nil {
		return nil
	}
	return func() { subMgr.CancelAll() }
}

// openTUIRecordDelegatedUsage is the TUI2 accounting point for a child run's
// provider spend (spawn_agent, named agents, swarm teammates). It records the
// event in the session ledger exactly once AND folds it into the parent
// agent's token budget (workstream 5a): delegated work is real session spend,
// so the budget must wind the parent down instead of letting a spawn loop
// run unbounded. Cost limits that cannot be derived from tokens are not
// synchronized here.
func openTUIRecordDelegatedUsage(backend *tui2.AgentBackend, ag *agent.Agent, usage provider.TokenUsage, source string) {
	if backend != nil {
		backend.RecordUsage(usage, source)
	}
	if ag != nil {
		ag.RecordDelegatedTokenUsage(int64(usage.InputTokens), int64(usage.OutputTokens))
	}
}

// shutdownTUI2Swarm finalizes the TUI2 session's swarm journals on normal
// exit: manager.Shutdown cancels teammates and flushes a clean footer per
// teammate, so the next restore does not report a normal quit as crashed. A
// nil manager (no swarm wired) or a manager with no teams is a safe no-op;
// Shutdown is idempotent, so an earlier explicit teardown cannot panic here.
func shutdownTUI2Swarm(mgr *swarm.Manager) {
	if mgr == nil {
		return
	}
	mgr.Shutdown()
}

// openTUITunnelSessionInfo snapshots the live backend selection for the
// mobile share. PrepareOnlineShare replays the cached host info, so refreshing
// it before every bind keeps the phone's model/mode header correct after a
// session switch.
func openTUITunnelSessionInfo(backend *tui2.AgentBackend, cfg *config.Config, workspace string) tunnel.SessionInfoData {
	info := tui2.SessionInfo{}
	if backend != nil {
		info = backend.Info()
	}
	language := ""
	if cfg != nil {
		language = cfg.Language
	}
	if strings.TrimSpace(workspace) == "" {
		workspace = info.WorkingDir
	}
	return tunnel.SessionInfoData{
		Workspace: workspace,
		Model:     info.Model,
		Provider:  info.Vendor,
		Mode:      info.Mode,
		Version:   version.Version,
		Language:  language,
	}
}

func bindOpenTUITunnelSession(host *agentruntime.TunnelHost, ses *session.Session, store session.Store, backend *tui2.AgentBackend, cfg *config.Config, workspace string) {
	if host == nil {
		return
	}
	host.BindSession(ses, store)
	host.SetSessionInfo(openTUITunnelSessionInfo(backend, cfg, workspace))
	if broker := host.ShareBroker(); broker != nil {
		host.PrepareOnlineShare(broker)
	}
}

// rebindOpenTUITunnelSessionFromUI is bindOpenTUITunnelSession for callers
// on the UI goroutine (session switch, /branch). The rebind asks the share
// broker for a snapshot whose History the provider reads through
// Shell.TranscriptTail - a hand-over to the very loop the caller is blocking
// (#6233 review: 10 s stall, nil History). The tail is therefore cached on the
// UI goroutine first, so that read - and the broker's concurrent one on a
// relay (re)connect - is served from the cache instead of waiting for the loop.
func rebindOpenTUITunnelSessionFromUI(sh *tui2.Shell, host *agentruntime.TunnelHost, ses *session.Session, store session.Store, backend *tui2.AgentBackend, cfg *config.Config, workingDir string) {
	sh.SeedTranscriptTail(tui2ShareHistoryMaxEntries, tui2ShareHistoryMaxBytes)
	bindOpenTUITunnelSession(host, ses, store, backend, cfg, workingDir)
}

// registerOpenTUILanChatTool exposes the LAN chat tool to the tui2 agent. The
// legacy REPL registers it in SetLanChatHub; the opentui frontend never did, so
// the model could not discover or call lanchat at all.
func registerOpenTUILanChatTool(registry *toolpkg.Registry, hub *lanchat.Hub, cfg *config.Config) {
	registerOpenTUILanChatToolAs(registry, hub, cfg, "")
}

// registerOpenTUILanChatToolAs is registerOpenTUILanChatTool for an agent
// with its own LAN identity (a Room seat's name; "" is the process identity,
// the home agent's): the tool's sends go out under that identity.
func registerOpenTUILanChatToolAs(registry *toolpkg.Registry, hub *lanchat.Hub, cfg *config.Config, identity string) {
	if registry == nil || hub == nil {
		return
	}
	if _, ok := registry.Get("lanchat"); ok {
		return
	}
	var lc config.LanChatConfig
	if cfg != nil {
		lc = cfg.LanChat
	}
	_ = registry.Register(toolpkg.NewLanChatTool(hub, lc).WithIdentity(identity))
}

// tui2RestartArgs builds the command line for an exec handoff from the opentui
// shell. The opentui frontend is the default, so no frontend flag is passed;
// an older install's handoff that still passes --tui=opentui is accepted as a
// no-op by the flag (the Bubble Tea frontend it used to select was removed).
func tui2RestartArgs(configPath, resumeID string, bypass bool) []string {
	args := []string{}
	if configPath != "" {
		args = append(args, "--config", configPath)
	}
	if resumeID != "" {
		args = append(args, "--resume", resumeID)
	}
	if bypass {
		args = append(args, "--bypass")
	}
	return args
}

// updatePreparer is the staging half of *update.Service, narrowed so the
// /update exec sequence can be unit-tested without touching the real binary.
type updatePreparer interface {
	Prepare(ctx context.Context, resumeID string) (update.PreparedUpdate, error)
	ApplyBinary(prepared update.PreparedUpdate) error
}

// updateRestartOps collects the side-effecting steps that follow the
// download: swapping the staged image in, resolving the installed binary and
// exec'ing it. Tests substitute these to observe the order.
type updateRestartOps struct {
	apply      func(update.PreparedUpdate) error
	resolve    func() (string, error)
	recordFail func(stage string, err error)
	exec       func(binary string, args []string, env []string) error
}

// liveUpdateRestartOps wires updateRestartOps to the real helpers.
func liveUpdateRestartOps(svc *update.Service) updateRestartOps {
	return updateRestartOps{
		apply:      svc.ApplyBinary,
		resolve:    restart.ResolveBinary,
		recordFail: restart.RecordExecFailure,
		exec:       restart.ExecRestart,
	}
}

// applyPreparedUpdate runs the /update handoff: stage the download (Prepare),
// swap it into the executable path (ApplyBinary), then exec the binary
// ResolveBinary() reports - which after a successful apply is the new image.
// Skipping ApplyBinary (the previous behaviour) exec'd os.Executable() again,
// i.e. still the old version, and leaked a staged copy on every run.
// releaseLocks runs right before the exec attempt: the session lock must
// survive the multi-minute download but not the exec handoff.
func applyPreparedUpdate(ctx context.Context, svc updatePreparer, resume string, args []string, ops updateRestartOps, releaseLocks func()) (string, error) {
	prepared, err := svc.Prepare(ctx, resume)
	if err != nil {
		return "", err
	}
	if err := ops.apply(prepared); err != nil {
		// #5753: this process keeps serving the old image; annotate the arm
		// record so the restart handshake reports the failed apply (same as
		// the deleted legacy TUI's execRestart path).
		ops.recordFail("apply-binary", err)
		return "", fmt.Errorf("update %s prepared but applying the binary failed: %w", prepared.Version, err)
	}
	binary, err := ops.resolve()
	if err != nil {
		ops.recordFail("resolve-binary", err)
		return "", fmt.Errorf("update %s applied but resolving the new binary failed: %w", prepared.Version, err)
	}
	if releaseLocks != nil {
		releaseLocks()
	}
	if err := ops.exec(binary, args, os.Environ()); err != nil {
		return "", fmt.Errorf("update prepared but restart failed: %w", err)
	}
	return fmt.Sprintf("Update %s prepared; restarting ggcode…", prepared.Version), nil
}

// runOpenTUI is the opentui frontend (the only TUI; --plain is the line-oriented frontend). It reuses the same agent,
// permission policy, and session store as the Bubble Tea REPL, wiring them
// through tui2.AgentBackend.
func runOpenTUI(
	ag *agent.Agent,
	policy permission.PermissionPolicy,
	cfg *config.Config,
	store session.Store,
	workingDir, resumeID string,
	initialSessionLock *session.SessionLock,
	startupNotices []string,
	registry *toolpkg.Registry,
	deps tui2RuntimeDeps,
) error {
	// The seat is long-lived: give it a soft heap ceiling and a lower GC
	// growth target before the first large allocation (session restore,
	// render buffers). GOMEMLIMIT / GOGC set by the operator win; see
	// memreclaim.ApplyGCDefaults for the measured rationale.
	memreclaim.ApplyGCDefaults()
	if deps.core != nil {
		deps.core.StartBackgroundServices()
		defer deps.core.Close()
	}
	defer removeTUI2PortFile()
	if deps.lanchat != nil {
		defer deps.lanchat.Close()
	}
	// Project commands and skills hot-reload every 2 s (legacy TUI parity);
	// a changed set also refreshes the system prompt's skills section.
	defer startTUI2CommandReload(deps.commandMgr, deps.refreshSystemPrompt)()
	var ses *session.Session
	// What the startup transcript says about the resume (tui2 retirement
	// S2#83/S2#89: the legacy REPL said "resume failed ... falling back" and
	// recapped the session; tui2 fell back silently).
	var resumeNotices []string
	if store != nil && resumeID != "" && resumeID != "__new__" {
		if loaded, err := store.Load(resumeID); err != nil {
			debug.Log("tui2", "resume load %s: %v", resumeID, err)
			resumeNotices = append(resumeNotices, fmt.Sprintf("Session %s could not be loaded (%v); started a new session.", resumeID, err))
		} else if loaded != nil {
			ses = loaded
			resumeNotices = append(resumeNotices, openTUIResumeRecap(ses))
		} else {
			resumeNotices = append(resumeNotices, fmt.Sprintf("Session %s was not found; started a new session.", resumeID))
		}
		// The load of a large session leaves hundreds of MB of freed spans
		// behind. Hand them back now rather than at the next 30-minute
		// memreclaim tick: on a memory-pressured macOS the compressor takes
		// idle pages first, and a compressed page stays in the footprint
		// after the runtime releases it (#6162).
		if memreclaim.ReclaimIfIdle(memreclaim.PromptThreshold) {
			debug.Log("tui2", "resume load %s: reclaimed idle spans", resumeID)
		}
		// Move the dead prefix out for the NEXT resume (internal/session/slim.go).
		// Off the critical path: the rewrite takes the store lock like an append.
		session.SlimInBackground(store, resumeID)
	}
	if ses == nil {
		ses = newOpenTUISession(cfg, workingDir)
		if store != nil {
			if err := store.Save(ses); err != nil {
				debug.Log("tui2", "save new session: %v", err)
			}
		}
	}

	// Own the session flock for the lifetime of the opentui shell. Root hands
	// over the lock it acquired for an unlocked resume/auto-load session; a
	// freshly created session acquires its own lock here.
	storeDir, _ := session.DefaultDir()
	locks := newTUI2SessionLocks(storeDir, initialSessionLock)
	defer locks.release()
	if ses != nil && ses.ID != "" {
		if err := locks.switchTo(ses.ID); err != nil {
			debug.Log("tui2", "initial session lock %s: %v", ses.ID, err)
			startupNotices = append(startupNotices, "Warning: session lock unavailable: "+err.Error())
		}
	}
	summaries := func(activeID, activeTitle string) []tui2.SessionSummary {
		out := loadSessionSummaries(store, workingDir, activeID, activeTitle)
		locks.annotate(out, activeID)
		return out
	}

	backend := tui2.NewAgentBackend(ag, policy)
	// Freed spans go back to the OS while no turn is running (the memreclaim
	// idle pass); mid-turn the heap would only grow straight back.
	memreclaim.SetIdlePredicate(func() bool { return backend.IdleFor(memreclaim.IdleGrace) })
	currentSessionID := func() string {
		if cur := backend.Session(); cur != nil && cur.ID != "" {
			return cur.ID
		}
		if ses != nil {
			return ses.ID
		}
		return ""
	}
	taskMgr := task.NewManager()
	deps.taskMgr = taskMgr
	resumeNotes := &resumeNoteHolder{}
	cronSessionID := resumeID
	if cronSessionID == "__new__" {
		cronSessionID = ""
	}
	cronScheduler := agentruntime.NewSessionCronScheduler(cronSessionID, workingDir, nil)
	if cronScheduler != nil {
		defer cronScheduler.Shutdown()
		deps.cronScheduler = cronScheduler
	}
	// `watch:` triggers fire into the session scheduler's emit like cron jobs
	// (the daemon's wiring, daemon.go); the poller ends with the runtime.
	if stop := startOpenTUIWatchTriggers(cfg, workingDir, cronScheduler); stop != nil {
		defer stop()
	}
	if ag != nil {
		ag.SetTaskBoardSnapshotter(func() string { return taskMgr.Digest(20, 1200) })
		// The resume reconciliation note (workspace changed since the task
		// board snapshot) rides the system prompt of the session it belongs to.
		ag.AddSystemPromptLayer("resume-reconciliation", resumeNotes.get)
		registerOpenTUILanChatTool(ag.ToolRegistry(), deps.lanchat, cfg)
	}
	// Presence for peers: the seat's model, run-health reporting and the
	// degraded-seat probe (S4#38); the model follows the session below.
	wireOpenTUILanChatHealth(deps.lanchat, ag, cfg)
	if deps.imMgr != nil {
		// EnableBinding/UnmuteBinding and the binding watcher start adapters
		// through this callback. Without it the runtime only flips binding
		// state and every adapter stays offline.
		deps.imMgr.SetOnRestart(func(adapterName string) error {
			// A Room agent's adapter starts with its own workspace's config
			// (Manager.AdapterConfigFor), the home's for the home's chats.
			return im.StartNamedAdapter(context.Background(), deps.imMgr.AdapterConfigFor(adapterName, cfg.IMSnapshot()), adapterName, deps.imMgr)
		})
		// "Another live session" is the owner's own liveness - the session
		// lock, as the IM panel shows it - not "any other ggcode in the
		// home workspace": in a Room the seats register as instances, and
		// every loaded agent's chat then read as owned by a live session
		// nobody could unmute from (owner report 2026-12-29). Sessions of
		// every workspace lock in the default store dir.
		deps.imMgr.SetOwnerProbe(func(_ string, sessionID string) int {
			return session.ProbeLockHolderPID(storeDir, sessionID)
		})
	}
	continuity := activateTUIHomeSession(ag, backend, store, ses, deps.imMgr, deps.lanchat, cfg, deps.subMgr, cronScheduler)
	restoreOpenTUITaskBoard(taskMgr, ses)
	startupResumeNote := reconcileOpenTUIResume(resumeNotes, ses, workingDir)
	applySessionProvider(ag, cfg, ses, deps.lanchat)

	initPromptTarget := openTUIProjectMemoryInitTarget(workingDir)

	msgs := make([]tui2.Message, 0, 1+len(ses.Messages))
	var notices []string
	for _, notice := range startupNotices {
		if strings.TrimSpace(notice) != "" {
			notices = append(notices, notice)
		}
	}
	if len(notices) > 0 {
		msgs = append(msgs, tui2.Message{Role: "system", Text: strings.Join(notices, "\n\n")})
	}
	msgs = append(msgs, messagesFromSession(ses)...)
	msgs = openTUISystemNotices(msgs, continuity)
	msgs = openTUISystemNotices(msgs, resumeNotices)

	themeName := strings.TrimSpace(cfg.UI.Theme)
	if envTheme := strings.TrimSpace(os.Getenv("GGCODE_TUI_THEME")); envTheme != "" {
		themeName = envTheme
	}
	theme, themeName := tui2.ThemeByName(themeName)
	webuiURL := ""
	var webuiSrv *webui.Server
	streamMgr := stream.NewManager(cfg.Stream)
	shareHost := newOpenTUITunnelHost(deps.core)
	defer shareHost.StopShare()
	deps.shareBroker = shareHost.ShareBroker
	bindOpenTUITunnelSession(shareHost, ses, store, backend, cfg, workingDir)
	var shareMu sync.Mutex
	if cfg != nil {
		webuiSrv = webui.NewServer(cfg)
		webuiSrv.SetSessionStore(store, workingDir)
	}
	deps.webuiSrv = webuiSrv
	etCtl := &webui.TunnelCtl{}
	defer etCtl.StopTunnel()
	// The hosted WebUI reports the /et tunnel next to the mobile share
	// (wireOpenTUIWebUI, daemon parity).
	deps.etCtl = etCtl
	// The `runtime` tool answers from live values under tui2 (S6#64): the
	// session, permission mode, vendor/model, IM adapters, mobile share and
	// etunnel state, as the legacy REPL's provider did.
	wireOpenTUIRuntimeTool(registry, &openTUIRuntimeStatus{
		cfg: cfg, ag: ag, policy: policy, session: currentSessionID, imMgr: deps.imMgr,
		mobile:  func() toolpkg.RuntimeMobileInfo { return openTUIMobileInfo(shareHost) },
		etunnel: func() toolpkg.RuntimeEtunnelInfo { return openTUIEtunnelInfo(etCtl, cfg) },
	})
	var sh *tui2.Shell
	var webuiBridge *webui.TUIChatBridge
	deps.webuiBridge = func() *webui.TUIChatBridge { return webuiBridge }
	// swarmMgr is created by wireOpenTUIRuntime (after the shell exists) and is
	// rebound whenever the active session changes, like the legacy TUI.
	var swarmMgr *swarm.Manager
	// Clean TUI2 exit (workstream 4a): shutting the shell down finalizes every
	// team journal with a clean footer, so the next restore does not report a
	// normal quit as crashed. No team is a safe no-op and Shutdown is
	// idempotent, so a session switch or an explicit team teardown does not
	// double-finalize. The defer reads swarmMgr at exit time, after the
	// onSwarmReady callback below has assigned it.
	defer func() {
		shutdownTUI2Swarm(swarmMgr)
	}()
	// afterActivate is the post-activation chain shared by the session switch,
	// /new and delete-replacement paths (afterActivateSession in
	// tui2_session_continuity.go); the captures resolve at call time, so the
	// swarm manager may still be nil on the first call.
	afterActivate := func(ses *session.Session) {
		afterActivateSession(tui2AfterActivateDeps{SwarmMgr: swarmMgr, Shell: sh, ShareHost: shareHost, Store: store, Backend: backend, Cfg: cfg, WorkingDir: workingDir, TaskMgr: taskMgr, ResumeNotes: resumeNotes}, ses)
	}
	imEmitter := im.NewIMEmitter(deps.imMgr, cfg.Language, workingDir)
	// The home agent's events are its session's: with Room agents' chats
	// bound in the same process they reach the home's chats, not an agent's
	// private chat (Manager.bindingReceivesLocked).
	imEmitter.SetSession(currentSessionID())
	// Mirror the legacy TUI/daemon output-mode contract so remote channels get
	// the verbosity the operator configured (wechat defaults to summaries).
	if mode := strings.TrimSpace(cfg.IM.OutputMode); mode != "" {
		imEmitter.SetOutputMode(mode)
	} else if im.HasWechatAdapter(deps.imMgr) {
		imEmitter.SetOutputMode(im.WechatDefaultOutputMode)
	}
	imMirror := newTUI2IMMirror(imEmitter, cfg.Language)
	// Daemon parity (daemon.go SetOnTaskEvent): remote A2A task lifecycle
	// events reach the home shell as system notes and the IM channels; the
	// shell is resolved at call time because it is created below. No-op when
	// A2A is disabled (deps.a2aHandler nil).
	wireOpenTUIA2ATaskEvents(deps.a2aHandler, func() *tui2.Shell { return sh }, imEmitter.EmitText)
	tunnelRun := &tunnelRunState{}
	// Completion and input-needed notifications (tui2_notify.go); the shell
	// is resolved at call time because it is created below.
	notifier := newOpenTUINotifier(cfg, func() *tui2.Shell { return sh })
	approvalBridge := &tui2ApprovalBridge{
		shell:   func() *tui2.Shell { return sh },
		emitter: imEmitter,
		broker:  func() *tunnel.Broker { return shareHost.ShareBroker() },
		lang:    cfg.Language,
	}
	askBridge := &tui2AskUserBridge{
		im:     imMirror,
		broker: func() *tunnel.Broker { return shareHost.ShareBroker() },
		webui:  func() *webui.TUIChatBridge { return webuiBridge },
		shell:  func() *tui2.Shell { return sh },
	}
	// The delayed "input needed" bell subscribes to the unified inbox: the
	// approval / ask_user items arm it when filed and cancel it when resolved.
	inboxAdded, inboxResolved := inboxNotifyHooks(notifier)
	imagePlan := detectImagePlan(os.Getenv, true)
	// syncProvider re-resolves the config's selection, swaps the agent's
	// provider (the next request carries the new key / URL / limits), saves
	// the config and refreshes the sidebar's usage row. applyModelSwitch and
	// the /connect host (a key or URL edit on the live endpoint) share it.
	syncProvider := func(reason string) error {
		if cfg == nil {
			return fmt.Errorf("config unavailable")
		}
		resolved, prov, err := agentruntime.ResolveCurrentSelection(cfg)
		if err != nil {
			return err
		}
		if ag != nil {
			agentruntime.ApplyProviderToAgent(ag, prov, resolved)
			// Daemon parity (daemon.go provider-switch hook): the relay catalog
			// re-resolves the new model's limits in the background, so a switch
			// to a model the endpoint does not pin limits for picks them up.
			agentruntime.StartAsyncRelayModelLimitRefresh(cfg, resolved, ag, nil)
		}
		if deps.lanchat != nil {
			// Peers see the model this seat now runs (also resets a degraded
			// status, the hub's own rule for a model change).
			deps.lanchat.SetModel(resolved.Model)
		}
		if err := cfg.Save(); err != nil {
			debug.Log("tui2", "save config after %s: %v", reason, err)
		}
		return nil
	}
	// applyModelSwitch is the one provider/model switch path: the local /model
	// picker (OnModelSwitch) and the IM /provider, /model commands share it.
	applyModelSwitch := func(vendor, endpoint, model string) error {
		if cfg == nil {
			return fmt.Errorf("config unavailable")
		}
		if err := cfg.SetActiveSelection(vendor, endpoint, model); err != nil {
			return err
		}
		if err := syncProvider("model switch"); err != nil {
			return err
		}
		if cur := backend.Session(); cur != nil {
			cur.Vendor = vendor
			cur.Endpoint = endpoint
			cur.Model = model
			cur.UpdatedAt = time.Now()
			if store != nil {
				if err := store.AppendMetaToDisk(cur); err != nil {
					debug.Log("tui2", "persist model switch: %v", err)
				}
			}
			sh.SetSessions(summaries(cur.ID, cur.Title), cur.ID)
			// The sidebar usage row reads the session's selection (cur above);
			// re-probe after the switch is applied, not before - usageSelectionFor
			// prefers the session, so an earlier refresh described the old
			// endpoint until the next 60 s tick.
			sh.RefreshUsage()
		}
		return nil
	}
	// connect hosts the /connect page: secret-free rows from the config, saves
	// through the config setters, discovery off the UI thread. The hub learns
	// the model of a re-synced provider like on a switch.
	connect := &tuiConnect{
		cfg:        cfg,
		ag:         ag,
		hub:        deps.lanchat,
		curSession: backend.Session,
		modelsChanged: func() {
			if sh != nil {
				sh.SetModelOptions(openTUIModelOptions(cfg))
			}
		},
	}
	// pc hosts the /pc page (A9): PrivateClaw relay sessions over the existing
	// adapter client. Its builtin-adapter controller ends with the runtime.
	pc := newTuiPC(cfg, func() *im.Manager { return deps.imMgr })
	defer pc.stop()
	// restartOpenTUI execs a fresh process on the current session; the local
	// /restart and the IM /restart share it.
	restartOpenTUI := func(debugMode bool) {
		execPath, _ := os.Executable()
		args := tui2RestartArgs(deps.configPath, currentSessionID(), ag != nil && ag.IsAutopilotMode())
		if debugMode {
			_ = os.Setenv("GGCODE_DEBUG", "1")
		}
		lockID := locks.currentSessionID()
		locks.release()
		removeTUI2PortFile()
		if deps.lanchat != nil {
			deps.lanchat.Close()
		}
		if err := restart.ExecRestart(execPath, args, os.Environ()); err != nil {
			_ = locks.switchTo(lockID)
			debug.Log("tui2", "restart failed: %v", err)
		}
	}
	lanSink := newTUI2LanChatSink(deps.lanchat)
	deps.lanChatSink = lanSink
	// The home shell is the first frame of the main-agent fleet: the Room view
	// and the other agent panels mount on the same App (cmd/ggcode/fleet_ui.go).
	homeFrame := core.NewNode("tui2.frame.home")
	// The per-session host callbacks (tags, pin, tasks, cron, MCP, commit,
	// review ...) come from the shared hooks so every Room seat hands its
	// shell the same behaviour over its own runtime (tui2_host_hooks.go).
	hooks := tui2SessionHooks{
		cfg: cfg, wd: workingDir, store: store, ag: ag, backend: backend,
		taskMgr: taskMgr, cron: cronScheduler, mcpMgr: deps.mcpMgr, pluginMgr: deps.pluginMgr,
	}
	mcpHooks := hooks.MCPHooks()
	taskProvider, taskStatus := hooks.TaskProviders()
	cronHooks := hooks.CronHooks()
	sh = tui2.New(tui2.Options{
		FrameHost: homeFrame,
		OnCommand: func(text string) bool {
			if deps.fleetUI == nil || !deps.fleetUI.Command(text) {
				return false
			}
			// The fleet's answers are Room rows: show the Room (Alt+R
			// returns to this panel), as every agent panel does.
			deps.fleetUI.showRoomAfterCommand(text)
			return true
		},
		IsForeground: func() bool {
			// fleet_im (US9) / mobile (US8) / WebUI (US10): while a remote
			// human can answer, the approval dialog opens even when the home
			// panel is hidden (the Room or another agent is the screen), so
			// the request reaches that surface - the same rule the seats use
			// (peerHost.remoteBound).
			return deps.fleetUI == nil || deps.fleetUI.screens.Current() == homeFrame ||
				deps.imMgr.Room() != nil || (deps.shareBroker != nil && deps.shareBroker() != nil) || webuiBridge != nil
		},
		IsVisible: func() bool {
			// Hidden under the Room or another panel, the home shell's
			// shortcuts must not act (the keymap is application-wide).
			return deps.fleetUI == nil || deps.fleetUI.screens.Current() == homeFrame
		},
		OnRoomToggle: func() bool {
			if deps.fleetUI == nil {
				return false
			}
			deps.fleetUI.toggle()
			return true
		},
		OnBoard: func() bool {
			if deps.fleetUI == nil || !deps.fleetUI.IsLanding() {
				return false
			}
			deps.fleetUI.ToggleBoard()
			return true
		},
		Theme:                &theme,
		ThemeName:            themeName,
		Language:             cfg.Language,
		ImageProtocol:        imagePlan.Protocol,
		ImageTmuxPassthrough: imagePlan.TmuxPassthrough,
		ImageKittyPlace:      imagePlan.KittyPlace,
		DraftsDir:            tui2.DefaultDraftsDir(),
		Keybindings:          cfg.UI.Keybindings,
		WorkspaceProvider:    func() []tui2.WorkspaceInfo { return openTUIWorkspaces(store, workingDir) },
		ActiveWorkspace:      workingDir,
		OnWorkspaceSelect: func(path string) error {
			path = filepath.Clean(path)
			if path == filepath.Clean(workingDir) {
				return nil
			}
			executable, err := os.Executable()
			if err != nil {
				return err
			}
			args := tui2RestartArgs(deps.configPath, "", ag != nil && ag.IsAutopilotMode())
			old, err := os.Getwd()
			if err != nil {
				return err
			}
			if err := os.Chdir(path); err != nil {
				return err
			}
			lockID := locks.currentSessionID()
			locks.release()
			if err := restart.ExecRestart(executable, args, os.Environ()); err != nil {
				_ = os.Chdir(old)
				_ = locks.switchTo(lockID)
				return err
			}
			return nil
		},
		ProfileProvider: func() []tui2.ProfileInfo { return openTUIProfiles(deps.configPath) },
		ActiveProfile:   deps.configPath,
		OnProfileSelect: func(path string) error {
			path = filepath.Clean(path)
			if path == filepath.Clean(deps.configPath) {
				return nil
			}
			executable, err := os.Executable()
			if err != nil {
				return err
			}
			args := tui2RestartArgs(path, "", ag != nil && ag.IsAutopilotMode())
			lockID := locks.currentSessionID()
			locks.release()
			if err := restart.ExecRestart(executable, args, os.Environ()); err != nil {
				_ = locks.switchTo(lockID)
				return err
			}
			return nil
		},
		OnboardingRequired:  strings.TrimSpace(cfg.Vendor) == "" || strings.TrimSpace(cfg.Model) == "",
		OpenSessionsOnStart: deps.openSessionsOnStart && strings.TrimSpace(cfg.Vendor) != "" && strings.TrimSpace(cfg.Model) != "",
		Title:               tui2.TerminalTitle(workingDir, cfg.Model),
		StatusLine:          cfg.StatusLine,
		SessionName:         ses.Title,
		SeatName:            homeAgentName,
		Model:               cfg.Model,
		Vendor:              cfg.Vendor,
		Backend:             backend,
		Messages:            msgs,
		Sessions:            summaries(ses.ID, ses.Title),
		ActiveSessionID:     ses.ID,
		ModelOptions:        openTUIModelOptions(cfg),
		BeforeSessionSelect: func(id string) error {
			return locks.switchTo(id)
		},
		OnSessionSelect: func(id string) error {
			if err := locks.switchTo(id); err != nil {
				return err
			}
			// The board belongs to the session being left (S2#91 S3#38).
			snapshotOpenTUITaskBoard(backend, taskMgr, workingDir)
			loaded, err := store.Load(id)
			if err != nil || loaded == nil {
				if prev := backend.Session(); prev != nil {
					_ = locks.switchTo(prev.ID)
				}
				if err == nil {
					err = fmt.Errorf("session %q not found", id)
				}
				debug.Log("tui2", "switch session %s: %v", id, err)
				return fmt.Errorf("loading session: %w", err)
			}
			session.SlimInBackground(store, id)
			notices := activateTUIHomeSession(ag, backend, store, loaded, deps.imMgr, deps.lanchat, cfg, deps.subMgr, cronScheduler)
			// Reload the transcript BEFORE the activation hooks: the share rebind
			// they run snapshots the transcript tail as the new session's History
			// (#6233 review round 2 - it must never be the previous session's rows).
			sh.SetMessages(messagesFromSession(loaded))
			afterActivate(loaded)
			applySessionProvider(ag, cfg, loaded, deps.lanchat)
			appendOpenTUISystemNotices(sh, notices)
			sh.SetSessions(summaries(loaded.ID, loaded.Title), loaded.ID)
			sh.SetStatus(fmt.Sprintf(sh.TrUI("Switched to %s"), loaded.Title))
			return nil
		},
		OnNewSession: func() {
			ns := newOpenTUISession(cfg, workingDir)
			if err := locks.switchTo(ns.ID); err != nil {
				sh.SetStatus("Session lock unavailable: " + err.Error())
				return
			}
			snapshotOpenTUITaskBoard(backend, taskMgr, workingDir)
			if store != nil {
				if err := store.Save(ns); err != nil {
					debug.Log("tui2", "save new session: %v", err)
				}
			}
			activateTUIHomeSession(ag, backend, store, ns, deps.imMgr, deps.lanchat, cfg, deps.subMgr, cronScheduler)
			imEmitter.SetSession(ns.ID)
			// Transcript first, then the activation hooks (see OnSessionSelect).
			sh.SetMessages(nil)
			afterActivate(ns)
			sh.SetSessions(summaries(ns.ID, ns.Title), ns.ID)
			sh.SetStatus("Started new session")
		},
		OnSessionRename: func(id, title string) error {
			if store == nil {
				return fmt.Errorf("session store unavailable")
			}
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
		ConfigProvider: func() []tui2.SettingInfo { return openTUISettingInfos(cfg) },
		StatsProvider:  func() string { return backend.SessionStatsMarkdown() },
		UsageProvider:  func() []tui2.UsageInfo { return openTUIUsageInfos(cfg, usageSelectionFor(cfg, backend.Session())) },
		// The sidebar probes from a goroutine; resolve the selection (config and
		// session are UI-thread state) here, on the run loop, and let the probe
		// touch only the resolved copy.
		UsageResolver: func() func() []tui2.UsageInfo {
			resolved := resolveUsageSelection(cfg, usageSelectionFor(cfg, backend.Session()))
			return func() []tui2.UsageInfo { return openTUIUsageInfosFor(resolved) }
		},
		UsageRetry:   func() { openTUIUsageRetry(cfg, usageSelectionFor(cfg, backend.Session())) },
		GoalProvider: func() string { return openTUIGoalReport(workingDir) },
		OnThemeSelect: func(name string) error {
			canon, ok := tui2.CanonicalThemeName(name)
			if !ok {
				return fmt.Errorf("unknown theme %q", name)
			}
			cfg.UI.Theme = canon
			return cfg.Save()
		},
		SettingsProvider: func() tui2.SettingsInput {
			return tui2.SettingsInput{
				Theme: cfg.UI.Theme, Language: cfg.Language, DefaultMode: cfg.DefaultMode,
				MaxIterations: cfg.MaxIterations, SubagentsTimeout: cfg.SubAgents.Timeout.String(),
			}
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
			refreshOpenTUIPrompt(deps)
			return nil
		},
		OnDiagnostic: func(kind, arg string) (string, error) {
			return openTUIDiagnostic(ag, backend, store, workingDir, kind, arg, deps.lanchat)
		},
		LANChat: lanSink,
		OnExportTrace: func(id string, otel bool) (string, error) {
			return openTUIExportTrace(backend, store, workingDir, id, otel)
		},
		OnBugReport:    hooks.BugReport(),
		OnCommitPrompt: hooks.CommitPrompt(),
		OnLanChatReport: func() string {
			return openTUILanChatReport(deps.lanchat, "", "")
		},
		OnGuidance: func(arg string) string {
			stats := ag.RuntimeStats()
			return fmt.Sprintf("Guidance stats\nIterations: %d\nTokens in/out: %d/%d\nContext: %.1f%%\nStrategist calls: %d\nNo-progress streak: %d\nGoal: %s",
				stats.Iterations, stats.TokensIn, stats.TokensOut, stats.ContextPct, stats.StrategistCalls, stats.NoProgressStreak, stats.Goal)
		},
		OnForecast: func(arg string) string {
			info := backend.Info()
			return fmt.Sprintf("Usage forecast\nProvider: %s\nModel: %s\nMode: %s\nSession: %s\nNo quota forecast is available for this endpoint yet.",
				info.Vendor, info.Model, info.Mode, info.SessionID)
		},
		OnLanguageChange: func(lang string) error {
			cfg.Language = lang
			if err := cfg.Save(); err != nil {
				return err
			}
			// "## Reply Language" is baked into the prompt: refresh it, as the
			// legacy TUI rebuilt the prompt after /lang (wiring audit P1-1).
			refreshOpenTUIPrompt(deps)
			return nil
		},
		OnStyleChange: func(style string) error {
			normalized := config.NormalizeOutputStyle(style)
			if normalized == "" && style != "" && style != "default" && style != "off" {
				return fmt.Errorf("unknown output style %q", style)
			}
			cfg.OutputStyle = normalized
			if err := cfg.Save(); err != nil {
				return err
			}
			// The output style guidance lives in the prompt: refresh it, as the
			// legacy TUI rebuilt the prompt after /style (wiring audit P1-1).
			refreshOpenTUIPrompt(deps)
			return nil
		},
		OnNickChange: func(input string) (string, error) {
			if deps.lanchat == nil {
				return "", fmt.Errorf("LAN chat is not active")
			}
			return openTUILanChatNick(deps.lanchat, input)
		},
		OnReviewPrompt: hooks.ReviewPrompt(),
		OnReflect:      hooks.Reflect(),
		OnNotifyChange: func(arg string) (string, error) { return openTUINotifyChange(cfg, arg) },
		OnTmuxCommand:  func(arg string) (string, error) { return openTUITmuxCommand(workingDir, arg) },
		OnImpersonateReport: func() string {
			info := backend.Info()
			return fmt.Sprintf("## Current identity\n\nProvider: %s\nModel: %s\nMode: %s\nSession: %s\n\n## Version\n\n%s\n\n## Custom headers\n\nNo custom impersonation headers are active in tui2. Use the model picker to test another provider/model without changing the saved default.", info.Vendor, info.Model, info.Mode, info.SessionID, version.Display())
		},
		OnStreamReport: func() string {
			if streamMgr == nil {
				return "## Live stream\n\nStatus: unavailable"
			}
			if !streamMgr.IsRunning() {
				return "## Live stream\n\nStatus: stopped\n\nConfigure stream targets, then use Start."
			}
			var b strings.Builder
			b.WriteString("## Live stream\n\nStatus: running\n\n")
			for _, target := range streamMgr.Status() {
				b.WriteString(fmt.Sprintf("- **%s**: %s", target.Name, target.State))
				if target.URL != "" {
					b.WriteString(" · " + target.URL)
				}
				if target.LastError != "" {
					b.WriteString(" · " + target.LastError)
				}
				b.WriteByte('\n')
			}
			return b.String()
		},
		OnStreamAction: func(action string) error {
			if streamMgr == nil {
				return fmt.Errorf("stream manager unavailable")
			}
			switch action {
			case "start":
				var last string // only touched by the stream frame loop
				return streamMgr.Start(func() (string, stream.TerminalSize) {
					if sh != nil {
						// frameLoop calls this off the UI thread; keep the last good
						// snapshot when the UI thread does not answer in time.
						if md := sh.TranscriptMarkdownSync(); md != "" {
							last = md
						}
						return last, stream.TerminalSize{Cols: 100, Rows: 40}
					}
					return "ggcode", stream.TerminalSize{Cols: 100, Rows: 40}
				})
			case "stop":
				streamMgr.Stop()
				return nil
			default:
				return fmt.Errorf("unknown stream action %q", action)
			}
		},
		CustomCommands: newTUI2CustomCommands(deps.commandMgr, func() string { return workingDir }),
		OnInitProject:  hooks.InitProject(),
		OnWebUIURL:     func() string { return webuiURL },
		OnOpenURL:      openTUI2Browser,
		OnShareStart: func() (tui2.ShareInvite, error) {
			shareMu.Lock()
			host := shareHost
			shareMu.Unlock()
			if cur := backend.Session(); cur != nil {
				bindOpenTUITunnelSession(host, cur, store, backend, cfg, workingDir)
			}
			info := backend.Info()
			// The snapshot is taken on every (re)join and session switch: read the
			// model/mode live instead of freezing them at share start.
			snapshotInfo := func() tunnel.SessionInfoData {
				return openTUITunnelSessionInfo(backend, cfg, workingDir)
			}
			res, err := host.StartShare(agentruntime.ShareConfig{
				Workspace: workingDir,
				Model:     info.Model,
				Provider:  info.Vendor,
				Mode:      info.Mode,
				Version:   version.Version,
				Language:  cfg.Language,
				ClientTag: "tui2",
				// The terminal learns that the phone joined (tui2 retirement
				// S4#41: only the browser popup noticed; the daemon prints it)
				// and the share QR closes once it was scanned.
				OnConnected: openTUIShareConnected(sh),
				SnapshotProvider: tui2SnapshotProvider(snapshotInfo, tunnelRun.snapshot, func() []tui2.TranscriptTailItem {
					// D4 (S4#43): a phone joining an empty relay room learns the
					// conversation from the terminal transcript - its newest rows
					// within the join replay bounds - instead of an empty screen.
					if sh == nil {
						return nil
					}
					return sh.TranscriptTail(tui2ShareHistoryMaxEntries, tui2ShareHistoryMaxBytes)
				}),
				OnCommand: func(cmd tunnel.GatewayMessage) {
					agentruntime.RouteTunnelCommand(cmd, agentruntime.TunnelCommandHooks{
						OnUserMessage: func(data tunnel.MessageData) {
							if sh != nil {
								sh.SubmitExternalContent("", data.Text, tunnelImageBlocks(data.Images))
							}
						},
						OnInterrupt: func() {
							if sh != nil {
								// Relay read goroutine: marshal to the UI thread.
								sh.CancelRunExternal()
							}
						},
						OnModeChange: func(data tunnel.ModeChangeData) {
							if sh == nil {
								return
							}
							// Relay read goroutine: switch on the UI thread so the header refreshes.
							if err := sh.SetPermissionModeExternal(data.Mode); err != nil {
								debug.Log("tui2", "tunnel mode change %q: %v", data.Mode, err)
							}
						},
						OnAskUserResponse: func(data tunnel.AskUserResponseData) {
							askBridge.answerFromTunnel(data.ID, data.Status, data.Answers)
						},
						OnLanguageChange: func(data tunnel.LanguageChangeData) {
							if sh != nil {
								sh.SetLanguageExternal(data.Language)
								if broker := shareHost.ShareBroker(); broker != nil {
									broker.SendLanguageChange(data.Language)
								}
							}
						},
						OnThemeChange: func(data tunnel.ThemeChangeData) {
							if broker := shareHost.ShareBroker(); broker != nil {
								broker.SendThemeChange(data.Theme)
							}
						},
						OnServerAck: func(messageID string) {
							if broker := shareHost.ShareBroker(); broker != nil {
								broker.PushServerAck(messageID)
							}
						},
						OnApprovalResponse: func(data tunnel.ApprovalResponseData) {
							if sh == nil {
								return
							}
							decision := agentruntime.ApprovalDecisionFromTunnel(data.Decision)
							always := data.Decision == tunnel.DecisionAlwaysAllow || data.Decision == "always"
							sh.ResolveApprovalByID(data.ID, decision, always)
						},
					})
				},
			})
			if err != nil {
				return tui2.ShareInvite{}, err
			}
			if deps.onShareBroker != nil {
				deps.onShareBroker(host.ShareBroker())
			}
			return tui2.ShareInvite{URL: res.ConnectURL, QRCode: res.QRCode, QRCodePNG: res.QRCodePNG}, nil
		},
		OnShareStop: func() error {
			shareMu.Lock()
			host := shareHost
			shareMu.Unlock()
			host.StopShare()
			return nil
		},
		OnShareStatus: func() string {
			shareMu.Lock()
			host := shareHost
			shareMu.Unlock()
			if info := host.GetShareInfo(); info != nil {
				return info.ConnectURL
			}
			return ""
		},
		ApprovalBridge: approvalBridge,
		OnETunnelStart: func() (tui2.ETunnelInvite, error) {
			local := tui2ETLocalAddr(webuiURL)
			if local == "" {
				return tui2.ETunnelInvite{}, fmt.Errorf("WebUI is not running; start ggcode without --no-webui")
			}
			u, started, err := etCtl.StartTunnelOpts(local, cfg.ETunnel.Subdomain, cfg.ETunnel.Token)
			if err != nil {
				return tui2.ETunnelInvite{}, err
			}
			full := u + tui2ETTokenSuffix(webuiURL)
			qr, _ := tunnel.QRCodeForURL(full)
			return tui2.ETunnelInvite{URL: full, QRCode: qr, Started: started, Plan: tui2ETPlan(cfg)}, nil
		},
		OnETunnelStop: func() error {
			etCtl.StopTunnel()
			return nil
		},
		OnETunnelStatus: func() tui2.ETunnelStatus {
			u := etCtl.TunnelURL()
			return tui2.ETunnelStatus{
				Active:      u != "",
				URL:         u + tui2ETTokenSuffix(webuiURL),
				Plan:        tui2ETPlan(cfg),
				Subdomain:   cfg.ETunnel.Subdomain,
				TokenMasked: tui2MaskToken(cfg.ETunnel.Token),
				LocalURL:    webuiURL,
			}
		},
		OnETunnelSetup: func(subdomain, token string) error {
			cfg.ETunnel.Subdomain = strings.Trim(subdomain, ". ")
			cfg.ETunnel.Token = token
			return cfg.Save()
		},
		OnETunnelLogin: func(onAuthURL func(string)) (<-chan tui2.ETunnelLoginResult, error) {
			ch := make(chan tui2.ETunnelLoginResult, 1)
			safego.Go("tui2-etunnel-login", func() {
				// Bounded: the login used to run on context.Background(), so a
				// browser that never came back left the goroutine for good.
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
				defer cancel()
				creds, err := etunnel.Login(ctx, tui2ETLoginServer(), func(authURL string) error {
					if onAuthURL != nil {
						onAuthURL(authURL)
					}
					_ = openTUI2Browser(authURL)
					return nil
				})
				if err != nil {
					ch <- tui2.ETunnelLoginResult{Err: err}
					return
				}
				// cfg is UI-thread state (the panel reads cfg.ETunnel, Save()
				// marshals every map): write it on the run loop, not from here.
				sh.Post(func() {
					cfg.ETunnel.Token = creds.APIToken
					cfg.ETunnel.Plan = creds.Plan
					cfg.ETunnel.Subdomains = creds.Subdomains
					if err := cfg.Save(); err != nil {
						ch <- tui2.ETunnelLoginResult{Err: err}
						return
					}
					ch <- tui2.ETunnelLoginResult{Plan: creds.Plan, Subdomains: creds.Subdomains}
				})
			})
			return ch, nil
		},
		OnStreamEvent: func(ev provider.StreamEvent) {
			if deps.fleet != nil {
				// The ring is the agent's transcript memory; the same call
				// announces the transcript item to the fleet's clients (#11).
				deps.fleet.RecordStream(homeAgentName, ev)
				if ev.Type == provider.StreamEventToolCallDone || ev.Type == provider.StreamEventToolResult {
					deps.fleet.NoteActivity(ev.Tool.Name)
				}
			}
			shareMu.Lock()
			host := shareHost
			shareMu.Unlock()
			host.PushStreamEvent(ev)
			tunnelRun.event(host, ev)
			if webuiBridge != nil {
				webuiBridge.BroadcastEvent(ev)
			}
			imMirror.HandleEvent(ev)
		},
		OnUserPrompt: func(text, sourceAdapter string) {
			shareMu.Lock()
			host := shareHost
			shareMu.Unlock()
			host.PushUserMessage(text)
			imMirror.UserPrompt(text, sourceAdapter)
		},
		OnTurnStart: func() {
			if deps.fleet != nil {
				deps.fleet.SetStatus(homeAgentName, true)
			}
			shareMu.Lock()
			host := shareHost
			shareMu.Unlock()
			tunnelRun.prompt(host)
			if lanSink != nil {
				lanSink.RunStarted()
			}
			notifier.TurnStarted()
		},
		OnTurnFinished: func(failed, canceled bool) {
			if deps.fleet != nil {
				deps.fleet.TurnDone(homeAgentName, failed, canceled)
			}
			if lanSink != nil {
				lanSink.RunFinished(failed, canceled)
			}
			notifier.TurnFinished(failed, canceled)
		},
		OnApprovalQueue: func(pending int) {
			if deps.fleet != nil {
				deps.fleet.SetApprovals(homeAgentName, pending)
			}
		},
		OnTurnError: func(err error) {
			if deps.fleet != nil && err != nil {
				deps.fleet.Fail(homeAgentName, err.Error())
			}
			tunnelRun.idle(shareHost, "error")
			imMirror.TurnError(err)
		},
		OnCronFiring:      imMirror.CronFiring,
		OnAskUserQuestion: askBridge.Asked,
		OnAskUserResolved: askBridge.Resolved,
		OnInboxAdded:      inboxAdded,
		OnInboxResolved:   inboxResolved,
		OnSkillsChanged:   deps.refreshSystemPrompt,
		MCPAnswers:        openTUI2MCPAnswers(deps.mcpMgr),
		MemoryAdmin:       openTUI2MemoryAdmin(deps.core),
		SkillSwitch:       tui2.NewCommandManagerSkills(deps.commandMgr),
		HookEditor:        tui2.NewConfigHookEditor(cfg, ag),
		OnRestart:         restartOpenTUI,
		OnUpdateReview: func() (tui2.UpdateReview, error) {
			execPath, _ := os.Executable()
			svc := update.NewService(version.Display(), execPath, deps.configPath, workingDir)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			res, err := svc.Check(ctx)
			if err != nil {
				return tui2.UpdateReview{}, err
			}
			return tui2.UpdateReview{
				CurrentVersion: res.CurrentVersion,
				LatestVersion:  res.LatestVersion,
				HasUpdate:      res.HasUpdate,
				Notes:          "Release notes are not available in this build.",
			}, nil
		},
		OnUpdateCheck: func() (string, error) {
			execPath, _ := os.Executable()
			svc := update.NewService(version.Display(), execPath, deps.configPath, workingDir)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			res, err := svc.Check(ctx)
			if err != nil {
				return "", err
			}
			if !res.HasUpdate {
				return fmt.Sprintf("ggcode is up to date (%s)", res.CurrentVersion), nil
			}
			return fmt.Sprintf("Update available: %s -> %s", res.CurrentVersion, res.LatestVersion), nil
		},
		OnUpdateApply: func() (string, error) {
			execPath, _ := os.Executable()
			svc := update.NewService(version.Display(), execPath, deps.configPath, workingDir)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			resume := currentSessionID()
			args := tui2RestartArgs(deps.configPath, resume, ag != nil && ag.IsAutopilotMode())
			lockID := locks.currentSessionID()
			released := false
			msg, err := applyPreparedUpdate(ctx, svc, resume, args, liveUpdateRestartOps(svc), func() {
				locks.release()
				released = true
				removeTUI2PortFile()
				if deps.lanchat != nil {
					deps.lanchat.Close()
				}
			})
			if err != nil {
				if released {
					_ = locks.switchTo(lockID)
				}
				return "", err
			}
			return msg, nil
		},
		SessionSearch: func(query string, limit int) []tui2.SessionSearchHit {
			if store == nil {
				return nil
			}
			searcher, ok := store.(interface {
				SearchSessions(query string, maxResults int) ([]session.SearchResult, error)
			})
			if !ok {
				return nil
			}
			results, err := searcher.SearchSessions(query, limit)
			if err != nil {
				debug.Log("tui2", "session search %q: %v", query, err)
				return nil
			}
			hits := make([]tui2.SessionSearchHit, 0, len(results))
			for _, r := range results {
				hits = append(hits, tui2.SessionSearchHit{
					SessionID: r.SessionID, Title: r.Title, Role: r.Role,
					Snippet: r.Snippet, Timestamp: r.Timestamp.Local().Format("2006-01-02 15:04"),
				})
			}
			return hits
		},
		OnSessionBranch: func(dropRounds int, rewind bool) (tui2.BranchResult, error) {
			// The branch copies the stored board: make sure it is current.
			snapshotOpenTUITaskBoard(backend, taskMgr, workingDir)
			result, err := openTUIBranchSession(ag, backend, cfg, deps.imMgr, deps.lanchat, store, workingDir, dropRounds, rewind, locks, deps.subMgr, cronScheduler)
			if err == nil {
				branchID := result.Summary.ID
				if branchID == "" {
					if cur := backend.Session(); cur != nil {
						branchID = cur.ID
					}
				}
				// The branch activated through the shared openTUIBranchSession:
				// the process-level owner/port file follow it here, as every
				// other home activation does (seat lifecycle audit G12).
				bindTUI2ProcessSession(branchID)
				rebindOpenTUISwarm(swarmMgr, branchID)
				sh.ResetAgents()
				// The share rebind waits for OnSessionBranchLoaded: the shell has
				// not reloaded the branched session's transcript yet (#6233 review
				// round 2).
			}
			return result, err
		},
		OnSessionBranchLoaded: func() {
			// On the UI goroutine, after SetMessages(res.Messages): the seeded
			// rebind snapshots the branched session's own transcript.
			rebindOpenTUITunnelSessionFromUI(sh, shareHost, backend.Session(), store, backend, cfg, workingDir)
		},
		OnSessionBranches:   hooks.Branches,
		OnSessionTags:       hooks.SessionTags(),
		OnSessionPin:        hooks.SessionPin(func(activeID, activeTitle string) { sh.SetSessions(summaries(activeID, activeTitle), activeID) }),
		OnModelSwitch:       applyModelSwitch,
		ConnectProvider:     connect.infos,
		OnConnectSave:       connect.save,
		OnConnectDelete:     connect.remove,
		OnConnectLogin:      connect.login,
		OnConnectLogout:     connect.logout,
		OnConnectDiscover:   connect.discover,
		OnConnectDiscovered: connect.discovered,
		// /pc (A9, S4#16 F8): rows and the invite URI resolve on the UI
		// goroutine, the relay calls run off it, OnPCDone lands back on it. The
		// hooks stay nil without an IM runtime (the page then reports that).
		PCProvider: pc.provider(),
		OnPCInvite: pc.inviteHook(),
		OnPCAction: pc.actionHook(),
		OnPCDone:   pc.doneHook(),
		// DevEco Code takes a login instead of a key: the picker starts it (the
		// page opens in the browser) and applies the switch once it is done.
		OnVendorLogin: openTUIVendorLogin,
		// ctrl+x in the picker drops ggcode's own login; the DevEco Code CLI's,
		// when present, keeps working and the picker says so.
		OnVendorLogout: openTUIVendorLogout,
		OnSessionDelete: func(id string) error {
			if store == nil {
				return fmt.Errorf("session store unavailable")
			}
			cur := backend.Session()
			deletingActive := cur != nil && cur.ID == id
			if err := store.Delete(id); err != nil {
				return err
			}
			if deletingActive {
				ns := newOpenTUISession(cfg, workingDir)
				if err := store.Save(ns); err != nil {
					debug.Log("tui2", "save replacement session: %v", err)
				}
				if err := locks.switchTo(ns.ID); err != nil {
					debug.Log("tui2", "lock replacement session: %v", err)
				}
				activateTUIHomeSession(ag, backend, store, ns, deps.imMgr, deps.lanchat, cfg, deps.subMgr, cronScheduler)
				// Transcript first, then the activation hooks (see OnSessionSelect).
				sh.SetMessages(nil)
				afterActivate(ns)
				sh.SetSessions(summaries(ns.ID, ns.Title), ns.ID)
				sh.SetStatus("Deleted session \u00b7 started new session")
				return nil
			}
			if cur != nil {
				sh.SetSessions(summaries(cur.ID, cur.Title), cur.ID)
			} else {
				sh.SetSessions(summaries("", ""), "")
			}
			sh.SetStatus("Deleted session")
			return nil
		},
		OnTurnComplete: func() {
			tunnelRun.complete(shareHost)
			imMirror.FlushTurn()
			cur := backend.Session()
			if cur == nil {
				return
			}
			sh.SetSessions(summaries(cur.ID, cur.Title), cur.ID)
		},
		MCPProvider:       mcpHooks.Provider,
		OnMCPAction:       mcpHooks.Action,
		MCPConfigProvider: mcpHooks.ConfigProvider,
		OnMCPSave:         mcpHooks.Save,
		OnMCPOAuthLogin:   mcpHooks.OAuthLogin,
		OnMCPOAuthReset:   mcpHooks.OAuthReset,
		OnMCPDelete:       mcpHooks.Delete,
		MCPOAuthProvider:  mcpHooks.OAuthHealth,
		IMProvider:        func() []tui2.IMAdapterInfo { return openTUIIMInfos(cfg, deps.imMgr, workingDir, storeDir) },
		OnIMAction: func(action, name string) (int, error) {
			return openTUIIMAction(cfg, deps.imMgr, action, name, workingDir)
		},
		IMConfigProvider: func() []tui2.IMAdapterConfigInfo {
			out := make([]tui2.IMAdapterConfigInfo, 0, len(cfg.IM.Adapters))
			for name, acfg := range cfg.IM.Adapters {
				extra := make(map[string]string, len(acfg.Extra))
				for k, v := range acfg.Extra {
					if s, ok := v.(string); ok {
						extra[k] = s
					} else {
						extra[k] = fmt.Sprint(v)
					}
				}
				workspace := extra["workspace"]
				env := make(map[string]string, len(acfg.Env))
				for k, v := range acfg.Env {
					env[k] = v
				}
				out = append(out, tui2.IMAdapterConfigInfo{
					Name: name, Platform: acfg.Platform, Enabled: acfg.Enabled,
					Workspace: workspace, OutputMode: strings.TrimSpace(acfg.OutputMode), Extra: extra, Env: env,
				})
			}
			return out
		},
		OnIMSave: func(original string, in tui2.IMAdapterConfigInfo) (tui2.IMSaveResult, error) {
			return saveOpenTUIIMAdapter(openTUIIMSaveDeps(cfg, deps.imMgr, workingDir), original, in)
		},
		OnIMNostrKeygen: func(name string) (tui2.IMSaveResult, error) {
			return nostrKeygenOpenTUIIMAdapter(openTUIIMSaveDeps(cfg, deps.imMgr, workingDir), name)
		},
		OnIMWechatConfirm: func(name, botToken string) (string, error) {
			return confirmOpenTUIWechatLogin(openTUIIMSaveDeps(cfg, deps.imMgr, workingDir), name, botToken)
		},
		OnIMDelete: func(name string) error {
			if deps.imMgr != nil {
				_ = deps.imMgr.UnbindAdapter(name)
			}
			if err := cfg.RemoveIMAdapter(name); err != nil {
				return err
			}
			return nil
		},
		OnIMBind: func(name string) error {
			if deps.imMgr == nil {
				return fmt.Errorf("IM runtime unavailable")
			}
			acfg, ok := cfg.IM.Adapters[name]
			if !ok {
				return fmt.Errorf("IM adapter %q is not configured", name)
			}
			if !acfg.Enabled {
				if err := cfg.SetIMAdapterEnabled(name, true); err != nil {
					return err
				}
			}
			if err := deps.imMgr.BindAdapterToWorkspace(name, workingDir); err != nil {
				return err
			}
			if deps.imMgr.IsMuted(name) {
				if err := deps.imMgr.UnmuteBinding(name); err != nil {
					return err
				}
			}
			return im.StartNamedAdapter(context.Background(), cfg.IMSnapshot(), name, deps.imMgr)
		},
		OnIMRebind: func(name string) error {
			if deps.imMgr == nil {
				return fmt.Errorf("IM runtime unavailable")
			}
			acfg, ok := cfg.IM.Adapters[name]
			if !ok {
				return fmt.Errorf("IM adapter %q is not configured", name)
			}
			if !acfg.Enabled {
				if err := cfg.SetIMAdapterEnabled(name, true); err != nil {
					return err
				}
			}
			if err := deps.imMgr.ClearChannelByAdapter(name); err != nil && !errors.Is(err, im.ErrNoChannelBound) {
				return err
			}
			if err := deps.imMgr.BindAdapterToWorkspace(name, workingDir); err != nil {
				return err
			}
			if deps.imMgr.IsMuted(name) {
				if err := deps.imMgr.UnmuteBinding(name); err != nil {
					return err
				}
			}
			return im.StartNamedAdapter(context.Background(), cfg.IMSnapshot(), name, deps.imMgr)
		},
		OnIMPairingReject: func() error {
			if deps.imMgr == nil {
				return fmt.Errorf("IM runtime unavailable")
			}
			// The challenge is not needed here: the manager sends the
			// pairing-rejected receipt to the peer itself (tui2-retirement
			// S4#22), so every caller of RejectPendingPairing delivers it.
			_, _, err := deps.imMgr.RejectPendingPairing()
			if err != nil && !errors.Is(err, im.ErrNoPendingPairing) {
				return err
			}
			return nil
		},
		// /im output modes (tui2-retirement S4#18): o persists the global
		// im.output_mode and switches the emitter (which forwards it to the
		// runtime); O persists the adapter's own output_mode and reloads the
		// per-adapter modes the delivery filter runs under.
		IMOutputModeProvider: func() string { return imEmitter.OutputMode() },
		OnIMOutputMode:       func(mode string) error { return setOpenTUIIMOutputMode(cfg, imEmitter, mode) },
		OnIMAdapterOutputMode: func(name, mode string) error {
			return setOpenTUIIMAdapterOutputMode(cfg, deps.imMgr, name, mode)
		},
		IMPairingProvider: func() *tui2.IMPairingInfo {
			if deps.imMgr == nil {
				return nil
			}
			return imPairingInfoFromSnapshot(deps.imMgr.Snapshot())
		},
		OnIMUnbind: func(name string) error {
			if deps.imMgr == nil {
				return fmt.Errorf("IM runtime unavailable")
			}
			return deps.imMgr.UnbindAdapter(name)
		},
		OnIMClearChannel: func(name string) error {
			if deps.imMgr == nil {
				return fmt.Errorf("IM runtime unavailable")
			}
			return deps.imMgr.ClearChannelByAdapter(name)
		},
		OnIMQR: func(name string) (tui2.IMQRSource, error) {
			return imQROpenTUI(cfg, deps.imMgr, workingDir, name)
		},
		// WeChat QR login (S4#12): iLink's QR + status polls; the base URL is the
		// selected adapter's, or the public host when there is none yet.
		OnIMWechatQR: func(name string) (string, string, error) {
			return wechatQRRequestOpenTUI(cfg, name)
		},
		OnIMWechatPoll: func(name, token string) (string, string, error) {
			return wechatPollOpenTUI(cfg, name, token)
		},
		// Signal daemon step (S4#10): the form's status line probes the entered
		// base_url, docker on PATH gates the install offer, and d runs the
		// legacy Docker command off the UI goroutine.
		OnIMSignalDaemonCheck:     signalDaemonCheckOpenTUI,
		OnIMSignalDockerAvailable: signalDaemonDockerAvailableOpenTUI,
		OnIMSignalDaemonInstall:   signalDaemonInstallOpenTUI,
		PluginProvider:            func() []tui2.PluginInfo { return openTUIPluginInfos(deps.pluginMgr) },
		LSPProvider:               lspProvider,
		OnLSPInstall:              lspInstall,
		TaskProvider:              taskProvider,
		OnTaskStatus:              taskStatus,
		CronProvider:              cronHooks.Provider,
		OnCronAction:              cronHooks.Action,
		OnCronCreate:              cronHooks.Create,
		OnCronUpdate:              cronHooks.Update,
		OnCronValidate:            cronHooks.Validate,
	})
	if fleet, err := startFleet(sh, ag, cfg, store, workingDir, registry, &deps, deps.bypass); err != nil {
		debug.Log("tui2", "fleet not started: %v", err)
	} else if fleet != nil {
		deps.fleetUI.screens.Show(homeFrame)
		// The home panel is the focused screen: its output is read, not a badge.
		deps.fleetUI.setFocus(homeAgentName)
	}
	if startupResumeNote != "" {
		sh.AppendSystemNote(startupResumeNote)
	}
	sh.OpenInitPrompt(initPromptTarget)
	if deps.lanchat != nil {
		room := deps.fleetLAN.remoteHook()
		// A reply, a receipt or an approved message that belongs to a seat of
		// the Room goes to that seat's panel, never home's (owner ruling
		// 2027-01-01); the home shell is everything else's - broadcasts,
		// human-to-human DMs, messages that name no seat.
		var seatShell func(string) *tui2.Shell
		if deps.fleetUI != nil && deps.fleetUI.host != nil {
			seatShell = deps.fleetUI.host.lanSeatShell
		}
		seatSubmit := func(seat string) func(string) string {
			if sh := seatShell(seat); sh != nil {
				return func(text string) string { return sh.SubmitExternalFromResult("", text) }
			}
			return nil
		}
		// Only the hub's approval paths deliver into the Room (a message
		// addressed to our agent); a message the Room does not take that
		// names a seat starts that seat's turn, not a home one.
		wireOpenTUILanChatDispatch(deps.lanchat, lanChatDispatcher{
			room: room, approved: lanSink.noteApproved,
			submit:     func(text string) string { return sh.SubmitExternalFromResult("", text) },
			seatOf:     deps.lanchat.SeatAddressed,
			seatSubmit: seatSubmit,
		})
		wireOpenTUILanChatInboxRouted(deps.lanchat, sh, seatShell)
		if lanSink != nil {
			lanSink.submit = func(text string) string {
				return sh.SubmitExternalFromResult("", text)
			}
			lanSink.room = room
			lanSink.seatOf = deps.lanchat.SeatAddressed
			lanSink.seatSubmit = seatSubmit
		}
	}
	if deps.imMgr != nil {
		var pairingMu sync.Mutex
		lastPairing := ""
		deps.imMgr.SetOnUpdate(func(snap im.StatusSnapshot) {
			info := imPairingInfoFromSnapshot(snap)
			sig := ""
			if info != nil {
				sig = info.Adapter + "|" + info.Platform + "|" + info.Code + "|" + info.Kind
			}
			pairingMu.Lock()
			changed := sig != lastPairing
			if changed {
				lastPairing = sig
			}
			pairingMu.Unlock()
			if changed {
				sh.HandleIMPairing(info)
			}
		})
	}
	wireOpenTUIAskUser(registry, sh)
	// #6229: the meta + plain enqueue so fired jobs (watch:, cron, Load) reach
	// the shell; nil-safe on the scheduler.
	installOpenTUICronEnqueue(sh, cronScheduler)
	// S6#38 (D5): the intention layer - store, poll engine and the `intention`
	// tool on the agent's registry. A fired cue enters the session through
	// sh.SubmitCronJob with the intention's turn info, not the scheduler's
	// Emit: Emit carries no turn info (it is the daemon / wailskit binding)
	// and delivers here only since the enqueue above was installed - the
	// nil-enqueue Emit the scheduler was built with drops. The engine ends
	// with the runtime. The deferred stop covers the early returns; the
	// explicit stop() right after sh.Run() is what protects the exit window.
	stop := func() {}
	if engineStop := wireOpenTUIIntentions(sh, registry, workingDir); engineStop != nil {
		stop = engineStop
		defer stop()
	}
	// D4 (S4#54): transcript system rows and projected host notices reach the
	// mobile share through the tunnel host's system_message frame.
	wireOpenTUISystemRows(sh, shareHost)
	wireOpenTUIRuntime(sh, ag, policy, cfg, registry, workingDir, resumeID, deps, backend, func(m *swarm.Manager) {
		swarmMgr = m
		// Fresh sessions have an empty resumeID; the swarm manager must be
		// confirmed on the session the backend already serves before any team
		// tool can run.
		rebindOpenTUISwarm(m, ses.ID)
		// 5b2c + S6#23: same-workspace A2A peers read this seat through the v3
		// introspector. Legacy root.go installed the full face set after the
		// REPL existed, but TUI2 returns before that code runs, so peers used
		// to see a seat with only children/plan. Install all eight faces here,
		// once the swarm manager exists (deps.a2aServer is nil when A2A is off).
		var autoMem *memory.AutoMemory
		if deps.core != nil {
			autoMem = deps.core.AutoMemory
		}
		wireOpenTUIA2AIntrospector(deps.a2aServer, openTUIA2ADeps{
			subMgr:        deps.subMgr,
			swarmMgr:      m,
			taskMgr:       deps.taskMgr,
			registry:      registry,
			hub:           deps.lanchat,
			ag:            ag,
			cfg:           cfg,
			cronScheduler: cronScheduler,
			autoMem:       autoMem,
			commandMgr:    deps.commandMgr,
			mcpMgr:        deps.mcpMgr,
			imMgr:         deps.imMgr,
			sessionID:     currentSessionID,
			workingDir:    workingDir,
		})
	})
	if ag != nil {
		agentruntime.SetupReflection(ag, func() *cron.Scheduler { return cronScheduler })
	}
	wireOpenTUIExternalTools(registry, sh, deps, cfg, shareHost)
	if deps.acpMgr != nil {
		deps.acpMgr.SetApprovalHandler(func(ctx context.Context, toolName, input string) permission.Decision {
			return sh.RequestApproval(ctx, toolName, input)
		})
	}
	if webuiSrv != nil {
		webuiBridge = wireOpenTUIWebUI(webuiSrv, sh, ag, deps, cfg, shareHost, cronScheduler)
		approvalBridge.webui = webuiBridge
		if addr, err := webuiSrv.Start("127.0.0.1:0"); err == nil {
			webuiURL = fmt.Sprintf("http://%s#token=%s", addr, webuiSrv.Token())
			setTUI2WebUIRunfile(addr, webuiSrv.Token(), cfg.DefaultMode, workingDir)
			defer webuiSrv.Close()
		} else {
			debug.Log("tui2", "webui start failed: %v", err)
			webuiSrv = nil
		}
	}
	if deps.imMgr != nil {
		deps.imMgr.SetBridge(&tui2IMBridge{
			shell:   func() *tui2.Shell { return sh },
			emitter: imEmitter,
			lang:    cfg.Language,
			// Daemon parity (daemon.go SetVisionTurnHook): an IM photo to a
			// model without vision switches to a vision model for the turn
			// (restored once the turn ends through the backend), or is
			// dropped with a note on the channel.
			vision:    openTUIVisionTurnHooks(ag, cfg),
			agent:     func() *agent.Agent { return ag },
			userModel: func() string { return openTUIVisionUserModel(backend, cfg) },
			turnEnd:   backend.AfterTurn,
			// IM = Room (room view audit 2026-12-28): the Room's commands and the
			// process commands the registry does not know run on the host; the
			// answer rows are relayed, a refusal is the receipt.
			fleetCommand: func(adapter, text string) string {
				if deps.fleetUI == nil {
					return ""
				}
				if err := deps.fleetUI.CommandFromRemote(adapter, text); err != nil {
					return "❌ " + err.Error()
				}
				return ""
			},
			// IM slash commands go through the shared registry: gated /mode,
			// receipts on the channel, TUI-only commands refused (#2185).
			remote: newTUI2RemoteSlash(tui2RemoteSlashOptions{
				Manager:          deps.imMgr,
				Agent:            func() *agent.Agent { return ag },
				WorkingDir:       workingDir,
				Config:           cfg,
				RoomUp:           func() bool { return deps.imMgr.Room() != nil },
				SwitchMode:       func(mode string) error { return sh.SetPermissionModeExternal(mode) },
				ApplyModelSwitch: applyModelSwitch,
				// The IM adapter goroutine must not mutate the shell / config / session
				// directly; the registry hops to the run loop for the switch.
				UIPost: func(fn func()) { sh.Post(fn) },
				OnRestart: func(debugMode bool) (string, error) {
					restartOpenTUI(debugMode)
					if debugMode {
						return "Restarting with debug logging (GGCODE_DEBUG=1)...", nil
					}
					return "Restarting...", nil
				},
				Etunnel: func(args []string) (string, error) {
					return webui.ControlEt(etCtl, tui2ETLocalAddr(webuiURL), cfg.ETunnel.Subdomain, cfg.ETunnel.Token, tui2ETPlan(cfg), func(subdomain, token string) error {
						cfg.ETunnel.Subdomain = subdomain
						cfg.ETunnel.Token = token
						return cfg.Save()
					}, args)
				},
			}),
		})
	}
	// The agent's `restart` tool execs this process once its turn goes idle
	// (the registry hides the tool until a requester is wired - tui2-retirement
	// S2 row 117: the legacy REPL had it, the model had to ask the human).
	wireOpenTUIRestartTool(ag.ToolRegistry(), sh, cronScheduler, restartOpenTUI)
	// SIGHUP (terminal closed) takes the same graceful path as Ctrl+Q and
	// /quit so every defer above runs; see startTUI2SignalQuit.
	stopSignalQuit := startTUI2SignalQuit(sh.RequestQuit)
	defer stopSignalQuit()
	// One release check after start, off the UI thread (the legacy TUI's
	// background /update hint; S1#82 / S2#114).
	startOpenTUIUpdateCheck(sh, deps.configPath, workingDir)
	err := sh.Run()
	// The loop is gone: stop the intentions engine before anything below tears
	// the shell down. A cue whose fire is already past the engine's stopped
	// check completes its store mutation here, but its emit is dropped by the
	// closed shell (Shell.ui returns early once closed); a cue from here on
	// stays active for the next session instead of being consumed by a shell
	// nobody is looking at.
	stop()
	// The loop is gone: no notification may ring after the exit cleanup.
	notifier.Stop()
	// Exit cleanup with legacy parity (persist, empty-session delete, IM
	// unbind, ACP CloseAll): cleanupOpenTUIExit. The task board is snapshotted
	// into the session after the turn returned and right before the final
	// sync (#6188), so a quit mid-turn still records the latest board.
	cleanupOpenTUIExit(tui2ExitCleanup{
		backend: backend, shell: sh, store: store, imMgr: deps.imMgr, acpMgr: deps.acpMgr,
		snapshotBoard: func() { snapshotOpenTUITaskBoard(backend, taskMgr, workingDir) },
	})
	return err
}

func tui2ETLocalAddr(webuiURL string) string {
	raw := strings.TrimSpace(webuiURL)
	if raw == "" {
		return ""
	}
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return u.Host
	}
	if i := strings.Index(raw, "#"); i >= 0 {
		raw = raw[:i]
	}
	raw = strings.TrimPrefix(raw, "http://")
	raw = strings.TrimPrefix(raw, "https://")
	if i := strings.IndexAny(raw, "/"); i >= 0 {
		raw = raw[:i]
	}
	return strings.TrimSpace(raw)
}

func tui2ETTokenSuffix(webuiURL string) string {
	if i := strings.Index(webuiURL, "#token="); i >= 0 {
		return webuiURL[i:]
	}
	return ""
}

func tui2ETPlan(cfg *config.Config) string {
	if cfg == nil {
		return "free"
	}
	if plan := strings.TrimSpace(cfg.ETunnel.Plan); plan != "" {
		if plan == "free" {
			return "free"
		}
		return plan
	}
	if strings.TrimSpace(cfg.ETunnel.Subdomain) != "" || strings.TrimSpace(cfg.ETunnel.Token) != "" {
		return "paid"
	}
	return "free"
}

func tui2MaskToken(token string) string {
	token = strings.TrimSpace(token)
	if token == "" {
		return "(not set)"
	}
	if len(token) <= 4 {
		return "****"
	}
	return "****" + token[len(token)-4:]
}

func tui2ETLoginServer() string {
	norm := etunnel.NormalizeServerURL(etunnel.DefaultServer)
	u, err := url.Parse(norm)
	if err != nil || u.Host == "" {
		return "https://t.etun.uk"
	}
	return "https://" + u.Host
}

func openTUI2Browser(target string) error {
	target = strings.TrimSpace(target)
	if target == "" {
		return fmt.Errorf("URL is empty")
	}
	u, err := url.Parse(target)
	if err != nil {
		return fmt.Errorf("invalid URL %q: %w", target, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("refusing to open non-http(s) URL: %q", target)
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	return cmd.Start()
}

// openTUIModelOptions enumerates every configured vendor/endpoint model for
// the tui2 model picker, preserving config order while deduplicating.
func openTUIModelOptions(cfg *config.Config) []tui2.ModelOption {
	if cfg == nil {
		return nil
	}
	vendors := make([]string, 0, len(cfg.Vendors))
	for vendor := range cfg.Vendors {
		vendors = append(vendors, vendor)
	}
	sort.Strings(vendors)
	out := make([]tui2.ModelOption, 0)
	for _, vendor := range vendors {
		vc := cfg.Vendors[vendor]
		endpoints := make([]string, 0, len(vc.Endpoints))
		for endpoint := range vc.Endpoints {
			endpoints = append(endpoints, endpoint)
		}
		sort.Strings(endpoints)
		for _, endpoint := range endpoints {
			ep := vc.Endpoints[endpoint]
			models := make([]string, 0, len(ep.Models))
			add := func(m string) {
				m = strings.TrimSpace(m)
				if m == "" {
					return
				}
				for _, existing := range models {
					if existing == m {
						return
					}
				}
				models = append(models, m)
			}
			for _, m := range ep.Models {
				add(m)
			}
			add(ep.SelectedModel)
			add(ep.DefaultModel)
			if cfg.Vendor == vendor && cfg.Endpoint == endpoint {
				add(cfg.Model)
			}
			vendorName := strings.TrimSpace(vc.DisplayName)
			if vendorName == "" {
				vendorName = vendor
			}
			key := strings.TrimSpace(ep.APIKey)
			if key == "" {
				key = strings.TrimSpace(vc.APIKey)
			}
			authType := strings.ToLower(strings.TrimSpace(ep.AuthType))
			keyMissing := key == "" && authType != "oauth"
			keyStatus := "key ready"
			loginNeeded := false
			loginBased := false
			switch {
			case authType == "oauth":
				keyStatus = "oauth"
			case keyMissing:
				keyStatus = "key missing"
			}
			if vendor == auth.ProviderDevEco {
				// The channel takes a login, not a key: the picker offers the login
				// (enter, while nobody is logged in) and the logout (ctrl+x).
				loginBased = true
				loginNeeded = !auth.HasDevEcoLogin()
				keyMissing = false
				keyStatus = "logged in"
				if loginNeeded {
					keyStatus = "not logged in: enter to log in"
				}
			}
			for _, model := range models {
				out = append(out, tui2.ModelOption{
					Vendor:       vendor,
					Endpoint:     endpoint,
					Model:        model,
					VendorName:   vendorName,
					EndpointName: endpoint,
					KeyStatus:    keyStatus,
					KeyMissing:   keyMissing,
					LoginBased:   loginBased,
					LoginNeeded:  loginNeeded,
				})
			}
		}
	}
	return out
}

// newOpenTUISession builds a fresh session seeded with the workspace/model and
// configured default permission mode.
func newOpenTUISession(cfg *config.Config, workingDir string) *session.Session {
	ns := session.NewSession(cfg.Vendor, cfg.Endpoint, cfg.Model)
	ns.Workspace = workingDir
	if cfg.DefaultMode != "" {
		ns.PermissionMode = cfg.DefaultMode
	}
	return ns
}

// wireOpenTUIAskUser routes the ask_user tool (and MCP elicitation, which
// shares the same handler) to the opentui questionnaire modal.
func wireOpenTUIAskUser(registry *toolpkg.Registry, sh *tui2.Shell) {
	if registry == nil || sh == nil {
		return
	}
	tl, ok := registry.Get("ask_user")
	if !ok {
		return
	}
	ask, ok := tl.(*toolpkg.AskUserTool)
	if !ok {
		return
	}
	ask.SetHandler(sh.RequestAskUser)
}

// applySessionProvider switches the live agent provider when a resumed or
// selected session was created with a different vendor/endpoint/model than
// the global config selection. The config itself is left untouched so other
// sessions keep their own selection. lanchatHub (optional) learns the model
// the agent now runs so presence stays truthful (S4#38).
func applySessionProvider(ag *agent.Agent, cfg *config.Config, ses *session.Session, lanchatHub *lanchat.Hub) {
	if ag == nil || cfg == nil || ses == nil {
		return
	}
	vendor := strings.TrimSpace(ses.Vendor)
	endpoint := strings.TrimSpace(ses.Endpoint)
	model := strings.TrimSpace(ses.Model)
	if vendor == "" && endpoint == "" && model == "" {
		return
	}
	if vendor == "" {
		vendor = cfg.Vendor
	}
	if endpoint == "" {
		endpoint = cfg.Endpoint
	}
	if model == "" {
		model = cfg.Model
	}
	if vendor == cfg.Vendor && endpoint == cfg.Endpoint && model == cfg.Model {
		return
	}
	resolved, prov, err := agentruntime.ResolveSelection(cfg, vendor, endpoint, model)
	if err != nil {
		debug.Log("tui2", "session provider %s/%s/%s: %v", vendor, endpoint, model, err)
		return
	}
	agentruntime.ApplyProviderToAgent(ag, prov, resolved)
	// No StartAsyncRelayModelLimitRefresh here, unlike syncProvider: the
	// refresh applies its result only while the config's active selection
	// still matches the resolved one (agentruntime/model_limits.go stale-apply
	// guard), and this path leaves the config untouched on purpose - so the
	// request could never apply.
	if lanchatHub != nil {
		lanchatHub.SetModel(resolved.Model)
	}
}

// activateTUISession swaps the agent context and backend store reference to ses
// and is the one hook every session change goes through (startup resume,
// sidebar switch, /new, delete-replacement, branch). Besides restoring the
// context it ports the legacy switchToSession side effects (PR-K1, see
// tui2_session_continuity.go): crash-recovery/continuation notices are
// returned for the caller to show (and the crash-replay guard is seeded),
// and the cron scheduler is rebound to the session's own job store.
// restoreSessionPermissionMode applies the mode saved on the session to the
// live policy: a session that ran supervised must not resume as bypass just
// because the process happened to start with --bypass (tui2-retirement audit
// S2#86; the legacy TUI restored it here too). New sessions carry the
// configured default in PermissionMode, so the same call applies it.
func restoreSessionPermissionMode(backend *tui2.AgentBackend, ses *session.Session) {
	if backend == nil || ses == nil {
		return
	}
	mode := strings.TrimSpace(ses.PermissionMode)
	if mode == "" {
		return
	}
	if _, err := backend.SetPermissionMode(mode); err != nil {
		debug.Log("tui2", "restore permission mode %q for session %s: %v", mode, ses.ID, err)
	}
}

// activateTUIHomeSession is activateTUISession for the process's own (home)
// shell: on top of the switch it binds the process-level state that is keyed
// by the HOME session - the persistent-teams prompt owner and the WebUI port
// file (bindTUI2ProcessSession). A Room seat activates through
// activateTUISession with neither: its activations used to move the owner
// session the home prompt reads (so home's next rebuild listed the seat's
// teams) and to write ~/.ggcode/run/<seatSession>.json carrying the HOME
// workspace, of which removeTUI2PortFile removed only the last one (seat
// lifecycle audit G12, 2026-12-31).
func activateTUIHomeSession(ag *agent.Agent, backend *tui2.AgentBackend, store session.Store, ses *session.Session, imMgr *im.Manager, lanchatHub *lanchat.Hub, cfg *config.Config, subMgr *subagent.Manager, cronScheduler *cron.Scheduler) []string {
	notices := activateTUISession(ag, backend, store, ses, imMgr, lanchatHub, cfg, subMgr, cronScheduler)
	bindTUI2ProcessSession(ses.ID)
	return notices
}

// bindTUI2ProcessSession records sessionID as the session the process answers
// for: the persistent-teams prompt surface filters by it (daemon parity,
// daemon.go SetProcessOwnerSession) and the WebUI port file is named by it.
// An empty id keeps the current owner (NewSession mints one, so it is never
// cleared here).
func bindTUI2ProcessSession(sessionID string) {
	if id := strings.TrimSpace(sessionID); id != "" {
		swarm.SetProcessOwnerSession(id)
	}
	writeTUI2PortFile(sessionID)
}

func activateTUISession(ag *agent.Agent, backend *tui2.AgentBackend, store session.Store, ses *session.Session, imMgr *im.Manager, lanchatHub *lanchat.Hub, cfg *config.Config, subMgr *subagent.Manager, cronScheduler *cron.Scheduler) []string {
	if ag == nil || ses == nil {
		return nil
	}
	// Session isolation (workstream 5a): scope the process-wide sub-agent
	// manager to this session before restoring it. A real switch cancels the
	// old session's pending/running runs and drops its idle reports, so no
	// stale agent ID or wake can leak into the new session.
	if subMgr != nil {
		subMgr.SetSession(ses.ID)
	}
	// Stop per-message persistence before restoring: RestoreSessionIntoAgent
	// replays the stored history through AddMessage, and an active persist
	// handler would append those messages to the previous session's file.
	if backend != nil {
		backend.DetachSession()
	}
	ag.Clear()
	ag.SetSessionID(ses.ID)
	// The process-level swarm owner session and the WebUI port file are NOT
	// bound here: both are the home shell's (activateTUIHomeSession), and a
	// Room seat activates through this function (seat lifecycle audit G12).
	var instrSink agent.KeyedInstructionSink
	if store != nil {
		if is, ok := store.(session.InstructionStore); ok {
			instrSink = is
		}
	}
	ag.AttachKeyedInstructions(ses.ID, ses.KeyedInstructions, instrSink)
	// A huge session comes back compacted: say so in the transcript instead
	// of letting the earlier turns vanish silently (tui2 retirement S2#85).
	compacted, beforeTokens, afterTokens := agentruntime.RestoreSessionIntoAgent(ag, ses)
	// Before AttachSession: the notices join the agent context only, never the
	// session file (legacy parity, see sessionContinuityNotices).
	notices := sessionContinuityNotices(ag, ses.ID)
	if compacted {
		notices = append(notices, fmt.Sprintf("Session %s was restored compacted: about %d -> %d tokens of context; the earlier turns are summarised.", ses.ID, beforeTokens, afterTokens))
	}
	if backend != nil {
		backend.AttachSession(store, ses)
		restoreSessionPermissionMode(backend, ses)
	}
	workspace := strings.TrimSpace(ses.Workspace)
	if workspace == "" {
		workspace = ag.WorkingDir()
	}
	bindOpenTUIIMSession(imMgr, cfg, ses.ID, workspace)
	if lanchatHub != nil && strings.TrimSpace(ses.ID) != "" {
		lanchatHub.SetSessionID(filepath.Join(config.ConfigDir(), "lanchat"), ses.ID)
	}
	rebindOpenTUICron(cronScheduler, ses.ID, workspace)
	return notices
}

// bindOpenTUIIMSession points the IM runtime at the active session and starts
// adapters already bound to this workspace. tui2 previously never bound the
// session, so StartUnstartedOwnedAdapters saw no owner and every adapter stayed
// offline; enable/unmute also had no onRestart callback to start them.
func bindOpenTUIIMSession(mgr *im.Manager, cfg *config.Config, sessionID, workspace string) {
	if mgr == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	mgr.BindSession(im.SessionBinding{SessionID: sessionID, Workspace: workspace})
	// Register like the legacy TUI's detectAndAutoMute: claims bindings nobody
	// owns yet, and when another live instance shares this workspace mutes the
	// channels it owns so two instances never both answer the same channel.
	if d := mgr.InstanceDetect(); d == nil || !d.IsRegistered() {
		if _, others, err := mgr.RegisterInstance(workspace, sessionID); err != nil {
			debug.Log("im", "tui2: register instance failed: %v", err)
		} else if len(others) > 0 {
			debug.Log("im", "tui2: instance registered alongside %d other live instance(s)", len(others))
		}
	}
	if cfg != nil {
		adapters := make(map[string]bool)
		imCfg := cfg.IMSnapshot()
		for name, acfg := range imCfg.Adapters {
			adapters[name] = acfg.Enabled
		}
		mgr.ApplyAdapterConfig(adapters)
		mgr.ApplyAdapterOutputModes(imAdapterOutputModes(imCfg))
	}
	mgr.StartUnstartedOwnedAdapters()
}

// splitAssistantThink separates inline <think>...</think> markup from
// stored assistant text. A leaked closing marker promotes everything before
// it into reasoning, matching the live streaming path.
func splitAssistantThink(text string) (reasoning, visible string) {
	var r, v strings.Builder
	inThink := false
	for text != "" {
		if inThink {
			if idx := strings.Index(text, "</think>"); idx >= 0 {
				r.WriteString(text[:idx])
				text = text[idx+len("</think>"):]
				inThink = false
				continue
			}
			r.WriteString(text)
			break
		}
		open := strings.Index(text, "<think>")
		close := strings.Index(text, "</think>")
		if open >= 0 && (close < 0 || open < close) {
			v.WriteString(text[:open])
			text = text[open+len("<think>"):]
			inThink = true
			continue
		}
		if close >= 0 {
			r.WriteString(v.String())
			v.Reset()
			r.WriteString(text[:close])
			text = text[close+len("</think>"):]
			continue
		}
		v.WriteString(text)
		break
	}
	return strings.TrimSpace(r.String()), strings.TrimSpace(v.String())
}

func messagesFromSession(ses *session.Session) []tui2.Message {
	if ses == nil {
		return nil
	}
	src := ses.Messages
	if len(src) == 0 {
		src = ses.ContextMessages
	}
	// Pre-index tool results by call ID so each tool_use row can be emitted
	// once, in transcript order, with its final output attached.
	results := map[string]provider.ContentBlock{}
	calls := map[string]bool{}
	for _, m := range src {
		for _, b := range m.Content {
			switch b.Type {
			case "tool_use":
				id := b.ToolID
				if id == "" {
					id = b.ID
				}
				if id != "" {
					calls[id] = true
				}
			case "tool_result":
				id := b.ToolID
				if id == "" {
					id = b.ID
				}
				if id != "" {
					results[id] = b
				}
			}
		}
	}
	out := make([]tui2.Message, 0, len(src))
	emitted := map[string]bool{}
	toolOutput := func(b provider.ContentBlock) string {
		if strings.TrimSpace(b.Output) != "" {
			return b.Output
		}
		if strings.TrimSpace(b.ToolName) != "" || strings.TrimSpace(b.ToolID) != "" || strings.TrimSpace(b.ID) != "" {
			return b.Text
		}
		return ""
	}
	appendTool := func(id, name, args string, res provider.ContentBlock, hasResult bool) {
		msg := tui2.Message{Role: "tool", ToolID: id, ToolName: name, ToolArgs: args}
		if hasResult {
			msg.ToolResult = toolOutput(res)
			msg.ToolError = res.IsError
		}
		if id != "" {
			emitted[id] = true
		}
		out = append(out, msg)
	}
	for _, m := range src {
		switch m.Role {
		case "system":
			continue
		case "assistant":
			var textParts []string
			flushText := func() {
				if len(textParts) == 0 {
					return
				}
				raw := strings.TrimSpace(strings.Join(textParts, "\n\n"))
				textParts = nil
				if raw == "" {
					return
				}
				reasoning, visible := splitAssistantThink(raw)
				if reasoning != "" {
					out = append(out, tui2.Message{Role: "reasoning", Text: reasoning})
				}
				if visible != "" {
					out = append(out, tui2.Message{Role: "assistant", Text: visible})
				}
			}
			for _, b := range m.Content {
				switch b.Type {
				case "text":
					if r := strings.TrimSpace(b.ReasoningContent); r != "" {
						out = append(out, tui2.Message{Role: "reasoning", Text: r})
					}
					if strings.TrimSpace(b.Text) != "" {
						textParts = append(textParts, b.Text)
					}
				case "thinking", "reasoning":
					r := b.ReasoningContent
					if strings.TrimSpace(r) == "" {
						r = b.Text
					}
					if strings.TrimSpace(r) != "" {
						out = append(out, tui2.Message{Role: "reasoning", Text: r})
					}
				case "tool_use":
					flushText()
					id := b.ToolID
					if id == "" {
						id = b.ID
					}
					name := b.ToolName
					args := strings.TrimSpace(string(b.Input))
					if name == "" && id == "" && args == "" {
						continue
					}
					res, ok := results[id]
					if id != "" && emitted[id] && !ok {
						continue
					}
					appendTool(id, name, args, res, ok)
				case "server_tool":
					flushText()
					var payload []string
					if len(b.ServerResults) > 0 {
						if raw, err := json.Marshal(b.ServerResults); err == nil {
							payload = append(payload, string(raw))
						}
					}
					if b.ServerFetch != nil {
						if raw, err := json.Marshal(b.ServerFetch); err == nil {
							payload = append(payload, string(raw))
						}
					}
					if b.ServerError != "" {
						payload = append(payload, b.ServerError)
					}
					name := b.ServerTool
					if name == "" {
						name = "server_tool"
					}
					appendTool(b.ToolID, name, "", provider.ContentBlock{Output: strings.Join(payload, "\n"), IsError: b.ServerError != ""}, len(payload) > 0)
				}
			}
			flushText()
		case "user", "tool":
			var textParts []string
			for _, b := range m.Content {
				switch b.Type {
				case "text":
					if m.Role == "user" && strings.TrimSpace(b.Text) != "" {
						textParts = append(textParts, b.Text)
					}
				case "image":
					if m.Role == "user" {
						textParts = append(textParts, "[image attachment]")
					}
				case "tool_result":
					id := b.ToolID
					if id == "" {
						id = b.ID
					}
					if id != "" && (calls[id] || emitted[id]) {
						continue
					}
					if id == "" && strings.TrimSpace(b.ToolName) == "" {
						continue
					}
					appendTool(id, b.ToolName, "", b, true)
				case "tool":
					// Legacy role/tool payload nested in a user message.
					if m.Role == "tool" {
						appendTool(b.ToolID, b.ToolName, "", b, true)
					}
				}
			}
			if m.Role == "user" {
				if text := strings.TrimSpace(strings.Join(textParts, "\n\n")); text != "" {
					// Origin rides along so the transcript can tell the user's
					// own words from a machine-written turn (tui2 user_turn_segments.go).
					out = append(out, tui2.Message{Role: "user", Text: text, Origin: m.Origin})
				}
			}
		}
	}
	return out
}

// openTUIProfiles lists the default config and named profiles under
// ~/.ggcode/profiles, marking the active path.
func openTUIProfiles(cfgFile string) []tui2.ProfileInfo {
	active := filepath.Clean(cfgFile)
	defaultPath := filepath.Clean(config.ConfigPath())
	if strings.TrimSpace(cfgFile) == "" {
		active = defaultPath
	}
	out := []tui2.ProfileInfo{{
		Name: "default", Path: defaultPath, Active: defaultPath == active,
	}}
	for _, name := range config.ListProfiles() {
		path, err := config.ProfilePath(name)
		if err != nil {
			continue
		}
		out = append(out, tui2.ProfileInfo{
			Name: name, Path: filepath.Clean(path), Active: filepath.Clean(path) == active,
		})
	}
	matched := false
	for _, p := range out {
		if p.Active {
			matched = true
			break
		}
	}
	if !matched && strings.TrimSpace(cfgFile) != "" {
		name := config.ProfileNameForPath(cfgFile)
		if name == "default" {
			name = filepath.Base(cfgFile)
		}
		out = append(out, tui2.ProfileInfo{Name: name, Path: active, Active: true})
	}
	return out
}

// openTUIWorkspaces returns recent workspaces derived from the session store,
// with the active workspace first. Directories that no longer exist are
// omitted except for the active workspace.
func openTUIWorkspaces(store session.Store, workingDir string) []tui2.WorkspaceInfo {
	counts := make(map[string]int)
	latest := make(map[string]time.Time)
	if store != nil {
		if list, err := store.List(); err == nil {
			for _, ses := range list {
				if ses == nil {
					continue
				}
				ws := strings.TrimSpace(ses.Workspace)
				if ws == "" {
					continue
				}
				ws = filepath.Clean(ws)
				counts[ws]++
				if ses.UpdatedAt.After(latest[ws]) {
					latest[ws] = ses.UpdatedAt
				}
			}
		}
	}
	cur := filepath.Clean(workingDir)
	if _, ok := counts[cur]; !ok {
		counts[cur] = 0
	}
	out := make([]tui2.WorkspaceInfo, 0, len(counts))
	for ws, count := range counts {
		if ws == "" || ws == "." {
			continue
		}
		if ws != cur {
			if _, err := os.Stat(ws); err != nil {
				continue
			}
		}
		out = append(out, tui2.WorkspaceInfo{
			Path: ws, Name: filepath.Base(ws), Sessions: count, LastUsed: latest[ws], Active: ws == cur,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Active != out[j].Active {
			return out[i].Active
		}
		if !out[i].LastUsed.Equal(out[j].LastUsed) {
			return out[i].LastUsed.After(out[j].LastUsed)
		}
		return out[i].Path < out[j].Path
	})
	return out
}

func loadSessionSummaries(store session.Store, workingDir, activeID, activeTitle string) []tui2.SessionSummary {
	if store == nil {
		return nil
	}
	list, err := store.ListForWorkspace(workingDir)
	if err != nil {
		debug.Log("tui2", "list sessions: %v", err)
	}
	project := filepath.Base(filepath.Clean(workingDir))
	sort.SliceStable(list, func(i, j int) bool {
		return list[i].UpdatedAt.After(list[j].UpdatedAt)
	})
	// Pinned sessions come first (after the active entry), preserving recency
	// order within each group.
	ordered := make([]*session.Session, 0, len(list))
	for _, s := range list {
		if s != nil && s.Pinned {
			ordered = append(ordered, s)
		}
	}
	for _, s := range list {
		if s != nil && !s.Pinned {
			ordered = append(ordered, s)
		}
	}
	list = ordered
	// 200, not 50: /resume <id-prefix | title> can only reach what the shell
	// knows, and the sidebar's history viewport is virtualised, so the longer
	// list costs nothing on screen (tui2 retirement audit).
	const maxSidebarSessions = 200
	out := make([]tui2.SessionSummary, 0, maxSidebarSessions)
	seenActive := false
	if activeID != "" && activeTitle != "" {
		out = append(out, tui2.SessionSummary{ID: activeID, Title: activeTitle, Detail: "current", Project: project, UpdatedAt: time.Now()})
		seenActive = true
	}
	for _, s := range list {
		if s == nil || s.ID == "" {
			continue
		}
		if s.ID == activeID {
			detail := s.Model
			if strings.TrimSpace(detail) == "" {
				detail = "opentui"
			}
			detail += " \u00b7 " + shortSessionLabel(s.UpdatedAt)
			if len(out) > 0 && out[0].ID == activeID {
				out[0].Detail = detail
				out[0].Preview = s.Preview
				out[0].Project = project
				out[0].Pinned = s.Pinned
				out[0].Tags = append([]string(nil), s.Tags...)
				out[0].UpdatedAt = s.UpdatedAt
			} else {
				title := s.Title
				if strings.TrimSpace(title) == "" {
					title = "New session"
				}
				out = append([]tui2.SessionSummary{{ID: activeID, Title: title, Detail: detail, Preview: s.Preview, Project: project, Pinned: s.Pinned, Tags: append([]string(nil), s.Tags...), UpdatedAt: s.UpdatedAt}}, out...)
				if len(out) > maxSidebarSessions {
					out = out[:maxSidebarSessions]
				}
				seenActive = true
			}
			continue
		}
		if len(out) >= maxSidebarSessions {
			break
		}
		title := s.Title
		if strings.TrimSpace(title) == "" {
			title = "New session"
		}
		detail := s.Model
		if strings.TrimSpace(detail) == "" {
			detail = "opentui"
		}
		out = append(out, tui2.SessionSummary{
			ID:        s.ID,
			Title:     title,
			Detail:    detail + " \u00b7 " + shortSessionLabel(s.UpdatedAt),
			Preview:   s.Preview,
			Project:   project,
			Pinned:    s.Pinned,
			Tags:      append([]string(nil), s.Tags...),
			UpdatedAt: s.UpdatedAt,
		})
	}
	if !seenActive && activeID != "" {
		title := activeTitle
		if strings.TrimSpace(title) == "" {
			title = "New session"
		}
		out = append([]tui2.SessionSummary{{ID: activeID, Title: title, Detail: "current", Preview: activeTitle, Project: project, UpdatedAt: time.Now()}}, out...)
		if len(out) > maxSidebarSessions {
			out = out[:maxSidebarSessions]
		}
	}
	return out
}

func shortSessionLabel(t time.Time) string {
	if t.IsZero() {
		return "new"
	}
	return t.Local().Format("01-02 15:04")
}

// openTUIMCPInfos converts the live MCP manager snapshot into tui2 panel data.
func openTUIMCPInfos(mgr *plugin.MCPManager) []tui2.MCPInfo {
	if mgr == nil {
		return nil
	}
	snap := mgr.Snapshot()
	out := make([]tui2.MCPInfo, 0, len(snap))
	for _, info := range snap {
		out = append(out, tui2.MCPInfo{
			Name:          info.Name,
			Transport:     info.Transport,
			Status:        string(info.Status),
			Error:         info.Error,
			ToolNames:     append([]string(nil), info.ToolNames...),
			PromptNames:   append([]string(nil), info.PromptNames...),
			ResourceNames: append([]string(nil), info.ResourceNames...),
			Connected:     info.Status == plugin.MCPStatusConnected,
			Pending:       info.Status == plugin.MCPStatusPending,
			Disabled:      info.Disabled,
			Migrated:      info.Migrated,
			OAuthRequired: info.OAuthRequired,
		})
	}
	return out
}

// openTUIMCPAction executes reconnect/refresh/enable/disable for the MCP panel.
func openTUIMCPAction(mgr *plugin.MCPManager, workingDir, action, name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("missing server name")
	}
	if mgr == nil {
		return fmt.Errorf("MCP manager unavailable")
	}
	switch action {
	case "reconnect":
		if mgr.Retry(name) || mgr.Reconnect(name) {
			return nil
		}
		return fmt.Errorf("could not reconnect %s", name)
	case "refresh":
		if found, _, _ := mgr.Refresh(name); !found {
			return fmt.Errorf("server not found: %s", name)
		}
		return nil
	case "disable":
		if err := plugin.SetMCPDisabledIn(workingDir, name, true); err != nil {
			return err
		}
		mgr.Disconnect(name)
		return nil
	case "enable":
		if err := plugin.SetMCPDisabledIn(workingDir, name, false); err != nil {
			return err
		}
		mgr.Reconnect(name)
		return nil
	}
	return fmt.Errorf("unknown MCP action %q", action)
}

// imPairingInfoFromSnapshot maps the IM runtime's pending pairing challenge to
// the TUI-facing shape. The 4-digit code is rendered by the shell's pairing modal.
func imPairingInfoFromSnapshot(snap im.StatusSnapshot) *tui2.IMPairingInfo {
	pending := snap.PendingPairing
	if pending == nil {
		return nil
	}
	kind := "bind"
	if pending.Kind == im.PairingKindRebind {
		kind = "rebind"
	}
	existing := ""
	if pending.ExistingBinding != nil {
		existing = pending.ExistingBinding.ChannelID
	}
	return &tui2.IMPairingInfo{
		Kind: kind, Adapter: pending.Adapter, Platform: string(pending.Platform),
		ChannelID: pending.ChannelID, Code: pending.Code, ExistingChannel: existing,
		RequestedAt: pending.RequestedAt,
	}
}

// openTUIIMInfos builds the IM adapter snapshot from config + live runtime for
// workingDir. Adapters bound in another workspace are included too (the /im
// panel groups them separately) with the owning workspace, the session that
// claimed the binding and whether that agent is still running.
func openTUIIMInfos(cfg *config.Config, mgr *im.Manager, workingDir, sessionStoreDir string) []tui2.IMAdapterInfo {
	names := map[string]bool{}
	platforms := map[string]string{}
	enabled := map[string]bool{}
	outputModes := map[string]string{}
	workspaces := map[string]string{}
	if cfg != nil {
		for name, acfg := range cfg.IM.Adapters {
			names[name] = true
			platforms[name] = acfg.Platform
			enabled[name] = acfg.Enabled
			outputModes[name] = strings.TrimSpace(acfg.OutputMode)
			if ws, ok := acfg.Extra["workspace"].(string); ok {
				workspaces[name] = ws
			}
		}
	}
	var snap im.StatusSnapshot
	if mgr != nil {
		snap = mgr.Snapshot()
	}
	states := map[string]im.AdapterState{}
	for _, st := range snap.Adapters {
		states[st.Name] = st
		names[st.Name] = true
		if platforms[st.Name] == "" {
			platforms[st.Name] = string(st.Platform)
		}
	}
	current := map[string]im.ChannelBinding{}
	for _, b := range snap.CurrentBindings {
		names[b.Adapter] = true
		current[b.Adapter] = b
	}
	muted := map[string]bool{}
	for _, b := range snap.MutedBindings {
		names[b.Adapter] = true
		muted[b.Adapter] = true
	}
	disabled := map[string]bool{}
	for _, b := range snap.DisabledBindings {
		names[b.Adapter] = true
		disabled[b.Adapter] = true
	}
	// Bindings persisted for other workspaces never show up in the snapshot
	// (it is scoped to the active session); read the store for them.
	foreign := map[string][]im.ChannelBinding{}
	if mgr != nil {
		for _, b := range mgr.AllPersistedBindings() {
			ws := strings.TrimSpace(b.Workspace)
			_, boundHere := current[b.Adapter]
			if ws == "" || boundHere || sameIMWorkspace(ws, workingDir) {
				continue
			}
			names[b.Adapter] = true
			foreign[b.Adapter] = append(foreign[b.Adapter], b)
		}
	}
	ordered := make([]string, 0, len(names))
	for name := range names {
		ordered = append(ordered, name)
	}
	sort.Strings(ordered)
	out := make([]tui2.IMAdapterInfo, 0, len(ordered))
	for _, name := range ordered {
		info := tui2.IMAdapterInfo{Name: name, Platform: platforms[name], Workspace: workspaces[name], OutputMode: outputModes[name]}
		if en, ok := enabled[name]; ok {
			info.Enabled = en
		} else {
			info.Enabled = true
		}
		if st, ok := states[name]; ok {
			info.Status = st.Status
			info.Error = st.LastError
			info.Healthy = st.Healthy
			if info.Platform == "" {
				info.Platform = string(st.Platform)
			}
		}
		if b, ok := current[name]; ok {
			info.Bound = true
			info.ChannelID = b.ChannelID
			if ws := strings.TrimSpace(b.Workspace); ws != "" {
				info.Workspace = ws
			}
			if info.Status == "" {
				info.Status = "bound"
			}
			info.OwnerSession = strings.TrimSpace(b.LastSessionID)
			info.OwnerActive = imOwnerActive(mgr, sessionStoreDir, b)
		}
		if others := foreign[name]; len(others) > 0 {
			sort.Slice(others, func(i, j int) bool { return others[i].Workspace < others[j].Workspace })
			info.Workspace = strings.TrimSpace(others[0].Workspace)
			for _, b := range others {
				sid := strings.TrimSpace(b.LastSessionID)
				if info.OwnerSession == "" {
					info.OwnerSession = sid
				}
				if !imOwnerActive(mgr, sessionStoreDir, b) {
					continue
				}
				info.OwnerActive = true
				if sid != "" {
					info.OwnerSession = sid
				}
				break
			}
			if info.Status == "" {
				info.Status = "bound"
			}
		}
		info.Muted = muted[name]
		if !info.Muted {
			if b, ok := current[name]; ok {
				info.Muted = b.Muted
			}
		}
		info.Disabled = disabled[name] || !info.Enabled
		out = append(out, info)
	}
	return out
}

// sameIMWorkspace compares two workspace paths the way the binding store
// does: after resolving symlinks, so /tmp/ws and /private/tmp/ws match.
func sameIMWorkspace(a, b string) bool {
	a = resolveIMWorkspace(a)
	b = resolveIMWorkspace(b)
	return a != "" && b != "" && strings.EqualFold(a, b)
}

func resolveIMWorkspace(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return filepath.Clean(path)
}

// imOwnerActive is imBindingOwnerActive plus the Room's agents: a session a
// seat of this process runs is served live here whatever its lock file says
// in a test; every other owner is the lock probe's answer.
func imOwnerActive(mgr *im.Manager, sessionStoreDir string, b im.ChannelBinding) bool {
	if sid := strings.TrimSpace(b.LastSessionID); sid != "" && mgr != nil && mgr.IsAgentSession(sid) {
		return true
	}
	return imBindingOwnerActive(sessionStoreDir, b)
}

// imBindingOwnerActive reports whether a live ggcode process still serves the
// session that claimed b: the session lock is held, or - when the binding never
// recorded a session - an instance is registered in the bound workspace. It
// only reads lock files and never changes lock state.
func imBindingOwnerActive(sessionStoreDir string, b im.ChannelBinding) bool {
	sid := strings.TrimSpace(b.LastSessionID)
	if sid == "" {
		return len(im.LiveInstances(b.Workspace)) > 0
	}
	if sessionStoreDir == "" {
		return false
	}
	if _, err := os.Stat(session.LockFilePath(sessionStoreDir, sid)); err != nil {
		return false
	}
	return session.ProbeLockHolderPID(sessionStoreDir, sid) > 0
}

// openTUIIMAction applies enable/disable or mute/unmute for the IM panel,
// for one adapter or for every bound adapter at once (the batch actions
// mute-all, unmute-all, disable-all, enable-all - the legacy TUI's M/U/D/E,
// tui2-retirement S4#19). It returns how many adapters the action changed.
func openTUIIMAction(cfg *config.Config, mgr *im.Manager, action, name, workingDir string) (int, error) {
	switch action {
	case "mute-all", "unmute-all", "disable-all", "enable-all":
		return openTUIIMBulkAction(cfg, mgr, action, cfg.Save)
	}
	if strings.TrimSpace(name) == "" {
		return 0, fmt.Errorf("missing adapter name")
	}
	switch action {
	case "toggle":
		if cfg == nil {
			return 0, fmt.Errorf("config unavailable")
		}
		if mgr == nil {
			return 0, fmt.Errorf("IM runtime unavailable")
		}
		acfg, ok := cfg.IM.Adapters[name]
		if !ok {
			return 0, fmt.Errorf("IM adapter %q is not configured", name)
		}
		if !acfg.Enabled {
			return 1, enableOpenTUIIMAdapter(cfg, mgr, name, workingDir)
		}
		if err := mgr.DisableBinding(name); err != nil && !errors.Is(err, im.ErrNoChannelBound) {
			return 0, err
		}
		if err := cfg.SetIMAdapterEnabled(name, false); err != nil {
			return 0, err
		}
		return 1, cfg.Save()
	case "mute":
		if mgr == nil {
			return 0, fmt.Errorf("IM runtime unavailable")
		}
		if mgr.IsMuted(name) {
			return 1, mgr.UnmuteBinding(name)
		}
		return 1, mgr.MuteBinding(name)
	}
	return 0, fmt.Errorf("unknown IM action %q", action)
}

// openTUIIMBulkAction runs a batch action on every bound adapter. mute-all and
// unmute-all are runtime-only (mute is never persisted). disable-all moves the
// bindings to disabled and switches the adapters off in the config; enable-all
// is its undo. Unlike the legacy TUI, only adapters that have a binding are
// persisted: a configured adapter that was never bound is not the runtime's
// to switch off. save runs once per action.
func openTUIIMBulkAction(cfg *config.Config, mgr *im.Manager, action string, save func() error) (int, error) {
	if mgr == nil {
		return 0, fmt.Errorf("IM runtime unavailable")
	}
	switch action {
	case "mute-all":
		return mgr.MuteAll()
	case "unmute-all":
		return mgr.UnmuteAll()
	case "disable-all", "enable-all":
	default:
		return 0, fmt.Errorf("unknown IM batch action %q", action)
	}
	if cfg == nil {
		return 0, fmt.Errorf("config unavailable")
	}
	var (
		names []string
		count int
		err   error
	)
	if action == "enable-all" {
		// The adapters to switch back on in the config are the ones disabled
		// right now. EnableAll restarts them through onRestart, which reads
		// the config, so the flags go first; a failed restart rolls them back.
		names = disabledBindingAdapters(mgr)
		if err = setIMAdaptersEnabled(cfg, names, true); err != nil {
			return 0, err
		}
		count, err = mgr.EnableAll()
		if err != nil {
			return count, rollbackOpenTUIIMEnableAll(cfg, mgr, names, err)
		}
	} else {
		// DisableAll has no error return (its store failures are only
		// logged), so there is nothing to roll back: the flags follow the
		// runtime state after the fact.
		count, err = mgr.DisableAll()
		if err == nil {
			names = disabledBindingAdapters(mgr)
			err = setIMAdaptersEnabled(cfg, names, false)
		}
	}
	if err != nil || len(names) == 0 {
		return count, err
	}
	return count, save()
}

// rollbackOpenTUIIMEnableAll undoes a failed enable-all (#6217 follow-up).
// EnableAll puts every binding whose restart failed back into the disabled
// set, so DisabledBindings names exactly the adapters that must be switched
// off in the config again - restricted to `enabled`, the adapters whose flags
// this enable-all wrote, so an adapter disabled for another reason is left
// alone; the flags were written enabled before the restarts (onRestart reads
// the config), so without this the config promised adapters the runtime is
// not serving. The error says how many were restored (the panel prefixes the
// action name). Error-path note: setIMAdapterEnabled patches the file at
// once, so skipping save() here still leaves disk = memory.
func rollbackOpenTUIIMEnableAll(cfg *config.Config, mgr *im.Manager, enabled []string, cause error) error {
	wanted := make(map[string]bool, len(enabled))
	for _, name := range enabled {
		wanted[name] = true
	}
	var failed []string
	for _, name := range disabledBindingAdapters(mgr) {
		if wanted[name] {
			failed = append(failed, name)
		}
	}
	if len(failed) == 0 {
		return cause
	}
	if err := setIMAdaptersEnabled(cfg, failed, false); err != nil {
		return fmt.Errorf("config not restored for %d adapter(s) after the failed enable-all (%v): %w", len(failed), err, cause)
	}
	return fmt.Errorf("config restored for %d adapter(s): %w", len(failed), cause)
}

// setIMAdaptersEnabled persists the enabled flag of the configured adapters
// among names; a binding whose adapter has left the config is skipped.
func setIMAdaptersEnabled(cfg *config.Config, names []string, enabled bool) error {
	configured := cfg.IMSnapshot().Adapters
	for _, name := range names {
		if _, ok := configured[name]; !ok {
			continue
		}
		if err := cfg.SetIMAdapterEnabled(name, enabled); err != nil {
			return err
		}
	}
	return nil
}

// disabledBindingAdapters lists the adapters of the bindings that are disabled
// right now, in a stable order.
func disabledBindingAdapters(mgr *im.Manager) []string {
	names := make([]string, 0)
	for _, b := range mgr.DisabledBindings() {
		names = append(names, b.Adapter)
	}
	sort.Strings(names)
	return names
}

// enableOpenTUIIMAdapter enables an adapter and makes sure it is actually
// running: a disabled runtime binding is re-enabled (EnableBinding starts it
// through onRestart), while an adapter with no binding is bound to the active
// workspace and started explicitly.
func enableOpenTUIIMAdapter(cfg *config.Config, mgr *im.Manager, name, workingDir string) error {
	if mgr.IsBindingDisabled(name) {
		if err := mgr.EnableBinding(name); err != nil {
			return err
		}
		if err := cfg.SetIMAdapterEnabled(name, true); err != nil {
			return err
		}
		return cfg.Save()
	}
	if mgr.Snapshot().BindingByAdapter(name) == nil {
		if err := mgr.BindAdapterToWorkspace(name, workingDir); err != nil {
			return err
		}
	}
	if err := cfg.SetIMAdapterEnabled(name, true); err != nil {
		return err
	}
	if err := cfg.Save(); err != nil {
		return err
	}
	return im.StartNamedAdapter(context.Background(), cfg.IMSnapshot(), name, mgr)
}

// tui2ShareController adapts the shell's share controls to the start_share and
// stop_share tools. The tools run on the agent goroutine, so every shell call is
// marshalled onto the UI thread and awaited.
type tui2ShareController struct {
	shell *tui2.Shell
}

func (c tui2ShareController) StartAgentShare() (toolpkg.ShareStartResult, error) {
	if c.shell == nil {
		return toolpkg.ShareStartResult{}, fmt.Errorf("share control unavailable")
	}
	invite, err := c.shell.StartShareSync()
	if err != nil {
		return toolpkg.ShareStartResult{}, err
	}
	return toolpkg.ShareStartResult{ConnectURL: invite.URL}, nil
}

func (c tui2ShareController) StopAgentShare() error {
	if c.shell == nil {
		return fmt.Errorf("share control unavailable")
	}
	return c.shell.StopShareSync()
}

func (c tui2ShareController) ShareActive() bool {
	return c.shell != nil && c.shell.ShareActive()
}

// tui2MobileFileSender routes send_file_to_mobile through the active share
// broker. The broker appears only after a share starts, so it is resolved on
// every call instead of captured once.
type tui2MobileFileSender struct {
	broker func() *tunnel.Broker
}

// tui2WebchatSender routes browser WebUI chat messages into the tui2 shell.
type tui2WebchatSender struct {
	shell func() tui2WebUIShell
}

func (s tui2WebchatSender) SendWebchatMessage(text string, images []provider.ContentBlock) {
	if sh := s.shell(); sh != nil && (strings.TrimSpace(text) != "" || len(images) > 0) {
		sh.SubmitExternalContent("", text, images)
	}
}

func (s tui2MobileFileSender) SendFileToMobile(ctx context.Context, path, caption string) (toolpkg.MobileFileSendResult, error) {
	b := s.broker()
	if b == nil {
		return toolpkg.MobileFileSendResult{}, fmt.Errorf("no mobile device is connected; start a mobile share first")
	}
	res, err := b.SendFileToMobile(ctx, path, caption)
	if err != nil {
		return toolpkg.MobileFileSendResult{}, err
	}
	return toolpkg.MobileFileSendResult{
		FileID: res.FileID, Filename: res.Filename, Mime: res.Mime,
		Size: res.Size, Chunks: res.Chunks, SHA256: res.SHA256,
	}, nil
}

// wireOpenTUIExternalTools connects the builtin IM/share/mobile-file tools to
// the live tui2 runtime. Without this they stay registered but permanently
// report "not available in this frontend".
func wireOpenTUIExternalTools(registry *toolpkg.Registry, sh *tui2.Shell, deps tui2RuntimeDeps, cfg *config.Config, shareHost *agentruntime.TunnelHost) {
	if registry == nil {
		return
	}
	if deps.imMgr != nil {
		if t, ok := registry.Get("im"); ok {
			if imTool, ok := t.(toolpkg.IMTool); ok {
				imTool.Manager = im.NewToolManagerAdapter(deps.imMgr)
				registry.Unregister("im")
				_ = registry.Register(imTool)
			}
		}
	}
	ctrl := tui2ShareController{shell: sh}
	if t, ok := registry.Get(toolpkg.StartShareTool{}.Name()); ok {
		if st, ok := t.(toolpkg.StartShareTool); ok {
			st.Controller = ctrl
			registry.Unregister(st.Name())
			_ = registry.Register(st)
		}
	}
	if t, ok := registry.Get(toolpkg.StopShareTool{}.Name()); ok {
		if st, ok := t.(toolpkg.StopShareTool); ok {
			st.Controller = ctrl
			registry.Unregister(st.Name())
			_ = registry.Register(st)
		}
	}
	if t, ok := registry.Get(toolpkg.MobileFileTool{}.Name()); ok {
		if mft, ok := t.(toolpkg.MobileFileTool); ok {
			mft.Sender = tui2MobileFileSender{broker: func() *tunnel.Broker {
				if shareHost == nil {
					return nil
				}
				return shareHost.ShareBroker()
			}}
			registry.Unregister(mft.Name())
			_ = registry.Register(mft)
		}
	}
	registerOpenTUILanChatTool(registry, deps.lanchat, cfg)
}

// tunnelImageBlocks turns the mobile app's picture attachments into provider
// image blocks so they reach the model like a pasted image.
func tunnelImageBlocks(images []tunnel.ImageData) []provider.ContentBlock {
	blocks := make([]provider.ContentBlock, 0, len(images))
	for _, img := range images {
		if strings.TrimSpace(img.Data) == "" {
			continue
		}
		blocks = append(blocks, provider.ImageBlock(img.MIME, img.Data))
	}
	return blocks
}

// tui2WebUIShell is the subset of *tui2.Shell used by the WebUI wiring. It
// exists so the wiring can be tested without starting a terminal app.
type tui2WebUIShell interface {
	SubmitExternal(string)
	SubmitExternalContent(string, string, []provider.ContentBlock) string
	RequestSessionSwitch(string) error
	Restart()
	BackendInfo() tui2.SessionInfo
	Running() bool
	Workspace() string
	ResolveApprovalByID(string, permission.Decision, bool) bool
	PendingAskUser() (string, toolpkg.AskUserRequest, bool)
	ResolveAskUserRemote(string, toolpkg.AskUserResponse) bool
	// SetAgentEventSink installs the subagent/teammate event fan-out used by a
	// hosted WebUI (workstream 5b1); nil clears it.
	SetAgentEventSink(func(provider.StreamEvent))
	// SetQueueEventSink installs the prompt-queue mirror (D4, S3#54 S4#48
	// S6#50): every append/dequeue/clear is announced to a hosted WebUI;
	// nil clears it.
	SetQueueEventSink(func(event, text string, count int))
	// QueueSnapshot returns the visible queued prompts (hidden cron prompts
	// excluded) for the WebUI's /api/chat/queue and connect-time frame.
	QueueSnapshot() []string
	// AgentSnapshotSync returns tracked subagent/teammate states so a
	// reconnecting browser can replay them (workstream 5b2b), computed on the
	// UI thread because the caller is the WebSocket connection goroutine.
	AgentSnapshotSync() []tui2.AgentState
}

// tui2AgentSnapshotsToWebUI converts shell agent states into the WebUI
// connect-time snapshot contract (workstream 5b2b).
func tui2AgentSnapshotsToWebUI(states []tui2.AgentState) []webui.AgentSnapshot {
	out := make([]webui.AgentSnapshot, 0, len(states))
	for _, st := range states {
		out = append(out, webui.AgentSnapshot{
			ID:        st.ID,
			Name:      st.Name,
			Kind:      st.Kind,
			TeamID:    st.TeamID,
			TeamName:  st.TeamName,
			Status:    st.Status,
			Result:    st.Result,
			IsError:   st.IsError,
			Done:      st.Done,
			UpdatedAt: st.Updated,
		})
	}
	return out
}

// wireOpenTUIWebUI connects the local WebUI server to the tui2 chat stream and
// runtime surfaces. The server used to start with only a session store, so the
// browser UI could render but not chat or control the session.
func wireOpenTUIWebUI(srv *webui.Server, sh tui2WebUIShell, ag webui.TUIAgent, deps tui2RuntimeDeps, cfg *config.Config, shareHost *agentruntime.TunnelHost, cronScheduler *cron.Scheduler) *webui.TUIChatBridge {
	if srv == nil || sh == nil {
		return nil
	}
	var bridge *webui.TUIChatBridge
	if ag != nil {
		bridge = webui.NewTUIChatBridge(ag, tui2WebchatSender{shell: func() tui2WebUIShell { return sh }})
		srv.SetChatBridge(bridge)
		bridge.SetInteractionResponder(newTUI2InteractionResponder(sh))
		// 5b1: the browser is a subscriber of subagent/teammate events too,
		// not just the main agent stream. Without a WebUI no bridge exists and
		// the sink stays nil, so the TUI-only path is untouched.
		sh.SetAgentEventSink(bridge.BroadcastEvent)
	}
	// D4 (S3#54 S4#48 S6#50): the browser mirrors the prompt queue from the
	// tui2 host itself. The server has no REPL to ask any more, so the shell
	// supplies the visible snapshot (connect frame + GET /api/chat/queue) and
	// announces every mutation; wired outside the bridge guard because the
	// queue exists even when the agent bridge is absent.
	srv.SetQueueSnapshotFn(sh.QueueSnapshot)
	sh.SetQueueEventSink(srv.EmitQueueEvent)
	// 5b2b: WebUI 重连/刷新后恢复 agent 面板。Shell 聚合 subagent 与
	// teammate,连接建立时由 server 回放一次(仍走 subagent_delta/done 契约)。
	// The connection goroutine must not walk s.agents itself: AgentSnapshotSync
	// takes the snapshot on the UI thread (nil on timeout -> no frames).
	srv.SetAgentSnapshotFn(func() []webui.AgentSnapshot {
		return tui2AgentSnapshotsToWebUI(sh.AgentSnapshotSync())
	})
	srv.SetChatCommandFn(func(text string) error {
		sh.SubmitExternal(text)
		return nil
	})
	srv.SetChatControlsFn(func() map[string]string {
		info := sh.BackendInfo()
		return map[string]string{
			"model":            strings.TrimSpace(info.Vendor + "/" + info.Model),
			"mode":             info.Mode,
			"reasoning_effort": info.ReasoningEffort,
		}
	})
	srv.SetSessionSwitchFn(sh.RequestSessionSwitch)
	srv.SetRestartFn(sh.Restart)
	// The observe readings (/api/observe/seats, /snapshot) size the agents
	// this process hosts; the home shell alone when there is no fleet.
	if deps.observeSeats != nil {
		srv.SetObserveSeatsFn(deps.observeSeats)
	}
	if cronScheduler != nil {
		srv.SetCronListFn(func() []webui.CronJobView {
			jobs := cronScheduler.List()
			out := make([]webui.CronJobView, 0, len(jobs))
			for _, j := range jobs {
				p := j.Prompt
				if len(p) > 120 {
					p = p[:120] + "\u2026"
				}
				out = append(out, webui.CronJobView{ID: j.ID, CronExpr: j.CronExpr, Prompt: p, Recurring: j.Recurring, Paused: j.Paused, CreatedAt: j.CreatedAt.Format("2006-01-02T15:04:05Z07:00")})
			}
			return out
		})
	}
	if shareHost != nil || deps.etCtl != nil {
		// Daemon parity (daemon.go SetTunnelStatusFn): the nested
		// {share: ..., et: ...} shape web/src/api/tunnel.ts reads - the flat
		// share map made both browser panels read as inactive.
		srv.SetTunnelStatusFn(func() map[string]any {
			return openTUITunnelStatusSnapshot(shareHost, deps.etCtl)
		})
	}
	// Daemon parity (daemon.go SetA2ADiscoverFn): /api/a2a/discover serves the
	// LAN registry's cached instances instead of an empty list.
	if deps.a2aRegistry != nil {
		srv.SetA2ADiscoverFn(openTUIA2ADiscoverFn(deps.a2aRegistry))
	}
	if deps.imMgr != nil {
		srv.SetIMStatusFn(func() []webui.IMRuntimeStatus {
			return imSnapshotToWebUI(deps.imMgr.Snapshot(), cfg)
		})
		srv.SetIMActionFn(func(adapter, action string) error {
			_, err := openTUIIMAction(cfg, deps.imMgr, action, adapter, sh.Workspace())
			return err
		})
	}
	if deps.mcpMgr != nil {
		srv.SetMCPStatusFn(func() map[string]webui.MCPRuntimeStatus {
			return mcpSnapshotToWebUI(deps.mcpMgr.Snapshot())
		})
	}
	if deps.pluginMgr != nil {
		srv.SetPanelDataFn("plugins", func() any {
			results := deps.pluginMgr.Results()
			items := make([]map[string]any, 0, len(results))
			for _, r := range results {
				status := "loaded"
				if !r.Success {
					status = "failed"
				}
				items = append(items, map[string]any{
					"id": r.Name, "title": r.Name,
					"subtitle": fmt.Sprintf("%s (%d tools)", status, len(r.Tools)),
					"badges":   []string{status},
				})
			}
			return map[string]any{"kind": "list-detail", "items": items}
		})
	}
	if deps.core != nil && deps.core.AutoMemory != nil {
		srv.SetPanelDataFn("memory", func() any {
			entries, err := deps.core.AutoMemory.ListDetailed()
			if err != nil {
				return map[string]any{"kind": "list-detail", "items": []any{}, "error": err.Error()}
			}
			items := make([]map[string]any, 0, len(entries))
			for _, e := range entries {
				items = append(items, map[string]any{"id": e.Key, "title": e.Key, "subtitle": fmt.Sprintf("%d uses", e.Uses), "badges": []string{fmt.Sprintf("%d uses", e.Uses)}})
			}
			return map[string]any{"kind": "list-detail", "items": items}
		})
	}
	srv.SetStatusFn(func() webui.RuntimeStatus {
		info := sh.BackendInfo()
		return webui.RuntimeStatus{
			PID: os.Getpid(), Workspace: info.WorkingDir, AgentBusy: sh.Running(),
			PermissionMode: info.Mode, Vendor: info.Vendor, Model: info.Model,
			ContextWindow: info.ContextWindow,
		}
	})
	return bridge
}

// newOpenTUIChildAgent builds a child agent for the TUI2 session. A child
// inherits the parent's permission policy snapshot (FR-001) and never gets an
// approval handler: the parent's handler is bound to the interactive turn, so
// a policy Ask in the child must fail closed rather than prompt on the
// parent's behalf. When the parent has no policy (daemon/pipe-style wiring),
// the child stays ungated for now; TUI2 always installs one before spawning.
func newOpenTUIChildAgent(parent *agent.Agent, fallback *toolpkg.Registry, prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) *agent.Agent {
	reg, _ := tools.(*toolpkg.Registry)
	if reg == nil {
		reg = fallback
	}
	a := agent.NewAgent(prov, reg, systemPrompt, maxTurns)
	if parent != nil {
		a.SetWorkingDir(parent.WorkingDir())
		if policy := parent.PermissionPolicy(); policy != nil {
			a.SetPermissionPolicy(policy)
		} else {
			debug.Log("tui2", "child agent created without a parent permission policy; tool permission gate is inactive")
		}
	}
	return a
}

// openTUISubagentFactory is the one-shot sub-agent factory for TUI2
// (spawn_agent / named agents / skill forks / trial forks all use it).
func openTUISubagentFactory(parent *agent.Agent, fallback *toolpkg.Registry) subagent.AgentFactory {
	return func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) subagent.AgentRunner {
		return newOpenTUIChildAgent(parent, fallback, prov, tools, systemPrompt, maxTurns)
	}
}

// openTUISwarmAgentFactory is the teammate factory for TUI2. The swarm
// manager also applies its policy getter (#5464); inheriting here keeps a
// restored/created teammate consistent even before that getter runs.
func openTUISwarmAgentFactory(parent *agent.Agent, fallback *toolpkg.Registry) swarm.AgentFactory {
	return func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) swarm.AgentRunner {
		return newOpenTUIChildAgent(parent, fallback, prov, tools, systemPrompt, maxTurns)
	}
}

// rebindOpenTUIChildFactories points tools that were registered before the
// TUI2 runtime existed (skill/fork and trial_fork come from root.go's shared
// registry) at the policy-inheriting child factory, and skill and trial_fork at
// the session usage sink: their nested agents' model calls are invisible to the
// agent loop, so OnUsage is the only path their tokens take to /cost (#6292
// review note f, #6300 finding 1 - the callbacks existed but no front-end set
// them). Their own callbacks and fields are preserved; only the factory, the
// working dir and (when onUsage is non-nil) the usage sink are refreshed.
func rebindOpenTUIChildFactories(registry *toolpkg.Registry, factory subagent.AgentFactory, workingDir string, onUsage func(provider.TokenUsage)) {
	if registry == nil || factory == nil {
		return
	}
	if tl, ok := registry.Get("skill"); ok {
		if st, ok := tl.(toolpkg.SkillTool); ok {
			st.AgentFactory = factory
			if workingDir != "" {
				st.WorkingDir = workingDir
			}
			if onUsage != nil {
				st.OnUsage = onUsage
			}
			_ = registry.Unregister("skill")
			_ = registry.Register(st)
		}
	}
	if tl, ok := registry.Get("trial_fork"); ok {
		if tf, ok := tl.(*toolpkg.TrialForkTool); ok {
			rebound := *tf
			rebound.AgentFactory = factory
			if workingDir != "" {
				rebound.WorkingDir = workingDir
			}
			if onUsage != nil {
				rebound.OnUsage = onUsage
			}
			_ = registry.Unregister("trial_fork")
			_ = registry.Register(&rebound)
		}
	}
}

// openTUIAgentContextMaxEvents caps the event ring handed to the full-screen
// agent view; it mirrors the sub-agent ring size so a finished run shows all
// of its recorded events.
const openTUIAgentContextMaxEvents = 400

// openTUIAgentContext adapts the subagent_context tool's data sources (the
// sub-agent manager's per-run event ring, then the swarm manager's
// per-teammate ring) into the tui2 full-screen agent view snapshot. Events
// come back in ring order, oldest first.
func openTUIAgentContext(subMgr *subagent.Manager, swarmMgr *swarm.Manager, agentID string) (*tui2.AgentContextSnapshot, error) {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return nil, errors.New("agent id is required")
	}
	if subMgr != nil {
		if snap, ok := subMgr.Snapshot(agentID); ok {
			events, _ := subMgr.RecentEvents(snap.ID, openTUIAgentContextMaxEvents)
			out := &tui2.AgentContextSnapshot{
				AgentID: snap.ID, Name: snap.Name, Kind: "subagent",
				Status: string(snap.Status), Model: snap.Model, CurrentTool: snap.CurrentTool,
				Result: snap.Result, EventsDropped: snap.EventsDropped,
			}
			if snap.Error != "" {
				out.Result = snap.Error
			}
			for _, ev := range events {
				kind := tui2.AgentContextText
				switch ev.Type {
				case subagent.AgentEventReasoning:
					kind = tui2.AgentContextReasoning
				case subagent.AgentEventToolCall:
					kind = tui2.AgentContextToolCall
				case subagent.AgentEventToolResult:
					kind = tui2.AgentContextToolResult
				case subagent.AgentEventError:
					kind = tui2.AgentContextError
				}
				if (kind == tui2.AgentContextToolCall || kind == tui2.AgentContextToolResult) && ev.ToolName == "" {
					// Malformed tool event: show its text rather than an empty row.
					kind = tui2.AgentContextText
				}
				out.Events = append(out.Events, tui2.AgentContextEvent{
					Kind: kind, Text: ev.Text, ToolName: ev.ToolName, ToolID: ev.ToolID,
					ToolArgs: ev.ToolArgs, ToolResult: ev.Result, IsError: ev.IsError,
				})
			}
			return out, nil
		}
	}
	if swarmMgr != nil {
		if snap, ok := swarmMgr.TeammateSnapshot(agentID); ok {
			out := &tui2.AgentContextSnapshot{
				AgentID: snap.ID, Name: snap.Name, Kind: "teammate",
				Status: string(snap.Status), CurrentTool: snap.CurrentTask,
				Result: snap.LastResult, EventsDropped: snap.EventsDropped,
			}
			for _, ev := range snap.Events {
				kind := tui2.AgentContextText
				switch ev.Type {
				case swarm.TeammateEventReasoning:
					kind = tui2.AgentContextReasoning
				case swarm.TeammateEventToolCall:
					kind = tui2.AgentContextToolCall
				case swarm.TeammateEventToolResult:
					kind = tui2.AgentContextToolResult
				case swarm.TeammateEventError:
					kind = tui2.AgentContextError
				}
				if (kind == tui2.AgentContextToolCall || kind == tui2.AgentContextToolResult) && ev.ToolName == "" {
					kind = tui2.AgentContextText
				}
				out.Events = append(out.Events, tui2.AgentContextEvent{
					Kind: kind, Text: ev.Text, ToolName: ev.ToolName, ToolID: ev.ToolID,
					ToolArgs: ev.ToolArgs, ToolResult: ev.Result, IsError: ev.IsError,
				})
			}
			return out, nil
		}
	}
	return nil, fmt.Errorf("unknown worker %q", agentID)
}

// emitSwarmAgentEvent mirrors one swarm teammate update onto the shell's agent
// event fan-out (workstream 5b1) so a TUI2-hosted WebUI can render teammate
// output. The mapping deliberately mirrors the TUI's own AgentUpdate merge:
// streamed text is a delta, and only an idle carrying a task result closes the
// teammate's stream (done). Other lifecycle events stay TUI-only; reconnect
// snapshots are workstream 5b2.
//
// teammate_working is the one lifecycle event that touches the fan-out: it
// emits no frame but re-arms the shell's done dedupe for that teammate (D9-3).
// A teammate ID is stable across tasks and the manager emits teammate_working
// before every task (internal/swarm/idle_runner.go), so this is what lets the
// SECOND task's completion reach the WebUI - before it, only the first task
// ever produced a subagent_done frame. A replayed idle for the same task has
// no teammate_working in between and is still deduplicated.
func emitSwarmAgentEvent(sh *tui2.Shell, ev swarm.Event) {
	if sh == nil {
		return
	}
	switch ev.Type {
	case "teammate_text":
		sh.EmitAgentDelta(ev.TeammateID, "text", ev.Result)
	case "teammate_working":
		sh.ResetAgentDone(ev.TeammateID)
	case "teammate_idle":
		if ev.Result != "" {
			sh.EmitAgentDone(ev.TeammateID, ev.Result, ev.Error != nil)
		}
	}
}

// swarmEventAgentUpdate maps a swarm event onto the TUI's agent update. A
// teammate is persistent: finishing a task parks it at idle with the result
// kept (never Done - only shutdown and errors are terminal), so the sidebar
// SubAgents section and the Agents & teams panel show "idle" between tasks
// and "working" again on the next one instead of a frozen "done".
func swarmEventAgentUpdate(ev swarm.Event) (tui2.AgentUpdate, bool) {
	base := tui2.AgentUpdate{
		ID: ev.TeammateID, Name: ev.TeammateName, Kind: "teammate",
		TeamID: ev.TeamID, TeamName: ev.TeamName,
	}
	switch ev.Type {
	case "teammate_text":
		base.Status = "working"
		base.StreamKind = "text"
		base.Text = ev.Result
	case "teammate_spawned":
		base.Status = "idle"
	case "teammate_working":
		base.Status = "working"
	case "teammate_tool_call":
		base.Status = "working"
		base.CurrentTool = ev.CurrentTool
	case "teammate_tool_result":
		base.Status = "working"
	case "teammate_idle":
		base.Status = "idle"
		base.Result = ev.Result
		base.IsError = ev.Error != nil
	case "teammate_error":
		base.Status = "failed"
		base.IsError = true
		if ev.Error != nil {
			base.Result = ev.Error.Error()
		}
		base.Done = true
	case "teammate_shutdown":
		base.Status = "shutdown"
		base.Done = true
	default:
		base.Status = "working"
	}
	if base.ID == "" && base.Name == "" {
		return base, false
	}
	return base, true
}

// teammateRestoreUpdate is the startup snapshot of one teammate: a
// persistent teammate that already finished a task is idle (result kept),
// never done; the swarm status vocabulary (idle/working/shutting_down) is
// what the panels display.
func teammateRestoreUpdate(teamID, teamName string, tm swarm.TeammateStatusInfo) tui2.AgentUpdate {
	return tui2.AgentUpdate{
		ID: tm.ID, Name: tm.Name, Kind: "teammate", TeamID: teamID, TeamName: teamName,
		Status: string(tm.Status), CurrentTool: tm.CurrentTask, Result: tm.LastResult,
	}
}

// wireOpenTUIRuntime wires subagent/swarm streaming events into the shell and
// registers team/subagent tools that the legacy REPL normally installs.
// cronInboxEnqueue routes the session scheduler's metadata-aware enqueue into
// the shell: the fired job's id and one-shot flag travel with the prompt so
// the finished turn can file a cron_result inbox item (tui2 U2); the
// daemon's plain enqueue path is unchanged.
func cronInboxEnqueue(sh *tui2.Shell) func(prompt string, queueIfBusy bool, meta cron.EnqueueMeta) {
	return func(prompt string, queueIfBusy bool, meta cron.EnqueueMeta) {
		sh.SubmitCronJob(prompt, queueIfBusy, tui2.CronTurnInfo{JobID: meta.ID, OneShot: !meta.Recurring})
	}
}

// installOpenTUICronEnqueue routes both of the session scheduler's enqueue
// paths into the shell, once the shell exists. runOpenTUI builds the scheduler
// with a nil enqueue (NewSessionCronScheduler runs before there is a shell;
// cron.NewScheduler parks what the scheduler emits until an enqueue is
// installed - a one-shot Load finds already due at resume, a timer firing
// during startup - where it used to drop them), so until this runs nothing
// the scheduler emits reaches the agent:
//   - the meta variant (fireJob, the cron jobs) names the fired job so the
//     turn can file a cron_result inbox item (tui2 U2);
//   - the plain variant (Emit, the `watch:` triggers bound by
//     startOpenTUIWatchTriggers, S6#37) carries no job. Its prompt is
//     agent-authored like a cron firing, not a user submission, so it takes
//     SubmitCron: a "[cron] firing" turn that never echoes the prompt as a
//     user message, queues silently while a run is in progress and skips only
//     when the trigger's queue_if_busy is false. Emit resolves the enqueue at
//     call time, so the poller started before the shell picks this up. Only
//     the meta variant was installed before, which left `watch:` triggers
//     silently dead in the TUI.
//
// Both entry points go through Shell.ui, which drops the call once the
// shell's loop has stopped: a trigger racing the runtime's exit (the poller's
// stop runs before the deferred scheduler.Shutdown) touches nothing closed.
func installOpenTUICronEnqueue(sh *tui2.Shell, cronScheduler *cron.Scheduler) {
	if sh == nil || cronScheduler == nil {
		return
	}
	cronScheduler.SetEnqueueMeta(cronInboxEnqueue(sh))
	cronScheduler.SetEnqueue(sh.SubmitCron)
}

func wireOpenTUIRuntime(sh *tui2.Shell, ag *agent.Agent, policy permission.PermissionPolicy, cfg *config.Config, registry *toolpkg.Registry, workingDir, resumeID string, deps tui2RuntimeDeps, backend *tui2.AgentBackend, onSwarmReady func(*swarm.Manager)) {
	if sh == nil {
		return
	}
	providerGetter := func() provider.Provider {
		if ag != nil {
			return ag.Provider()
		}
		return deps.prov
	}
	agentFactory := openTUISubagentFactory(ag, registry)
	swarmAgentFactory := openTUISwarmAgentFactory(ag, registry)
	// Same delegated sink spawn / use_named_agent / llm_call get below: the
	// rebound skill and trial_fork forward each nested run's usage through it.
	rebindOpenTUIChildFactories(registry, agentFactory, workingDir, func(usage provider.TokenUsage) {
		openTUIRecordDelegatedUsage(backend, ag, usage, "subagent")
	})
	// Session-scoped worker->leader report channel. Installed BEFORE any
	// sub-agent/teammate toolset is cloned so report_to_leader reaches this
	// session's inbox from every worker, and the agent's turn-start feed
	// consumes the SAME queue the manual leader_inbox tool drains.
	leaderInbox := wireOpenTUILeaderInbox(registry, ag, openTUISessionIDGetter(ag, resumeID))
	// 3b: worker reports pushed while the leader is idle wake it with one
	// batched digest turn instead of waiting for the next user message. The
	// listener is UI-thread safe, consumes the SAME store the turn-start feed
	// and the leader_inbox tool drain, and stops with the shell event loop.
	if leaderInbox != nil {
		sh.StartLeaderInboxIdleWake(leaderInbox, openTUISessionIDGetter(ag, resumeID))
	}
	// D4 (S4#43 S4#54): sub-agent/teammate activity is mirrored to the mobile
	// share. The managers keep one callback per hook, so the projection is
	// called from the callbacks installed below, right after each TUI update.
	subagentTunnel := wireOpenTUISubagentTunnel(nil, deps.shareBroker)
	if deps.subMgr != nil {
		deps.subMgr.SetOnUpdate(func(sa *subagent.SubAgent) {
			if sa == nil {
				return
			}
			sh.HandleAgentUpdate(tui2.AgentUpdate{
				ID: sa.ID, Name: sa.Name, Kind: "subagent",
				Status: string(sa.Status), CurrentTool: sa.CurrentTool,
			})
			// D4 (S4#43 S4#54): the same agent reaches the mobile share.
			subagentTunnel.onUpdate(sa)
		})
		deps.subMgr.SetOnComplete(func(sa *subagent.SubAgent) {
			if sa == nil {
				return
			}
			text := sa.Result
			isErr := sa.Status == subagent.StatusFailed || sa.Error != nil
			if text == "" {
				if sa.Error != nil {
					text = sa.Error.Error()
				} else if isErr {
					text = "subagent failed"
				} else {
					text = "subagent completed"
				}
			}
			sh.HandleAgentUpdate(tui2.AgentUpdate{
				ID: sa.ID, Name: sa.Name, Kind: "subagent",
				Status: "done", Result: text, IsError: isErr, Done: true,
			})
			// 5b1: mirror the same completion onto the agent event bus so a
			// TUI2-hosted WebUI closes the sub-agent stream. Exactly-once is
			// enforced by the shell (cancel + backfill double-Complete).
			sh.EmitAgentDone(sa.ID, text, isErr)
			// D4 (S4#43 S4#54): the phone gets a bounded summary, not the body.
			subagentTunnel.onComplete(sa)
		})
		deps.subMgr.SetOnStreamText(func(id, text string) {
			sh.HandleAgentUpdate(tui2.AgentUpdate{ID: id, Kind: "subagent", Status: "streaming", StreamKind: "text", Text: text})
			sh.EmitAgentDelta(id, "text", text)
			subagentTunnel.onStreamText(id, text)
		})
		deps.subMgr.SetOnReasoning(func(id, text string) {
			sh.HandleAgentUpdate(tui2.AgentUpdate{ID: id, Kind: "subagent", Status: "thinking", StreamKind: "reasoning", Text: text})
			sh.EmitAgentDelta(id, "reasoning", text)
			subagentTunnel.onReasoning(id, text)
		})
		deps.subMgr.SetOnToolCall(func(id, toolID, toolName, displayName, args, detail string) {
			sh.HandleAgentUpdate(tui2.AgentUpdate{ID: id, Kind: "subagent", Status: "working", CurrentTool: toolName})
			subagentTunnel.onToolCall(id, toolID, toolName, displayName, args, detail)
		})
		deps.subMgr.SetOnToolResult(func(id, toolID, toolName, displayName, detail, result string, isError bool) {
			sh.HandleAgentUpdate(tui2.AgentUpdate{ID: id, Kind: "subagent", Status: "working"})
			subagentTunnel.onToolResult(id, toolID, toolName, displayName, detail, result, isError)
		})
		deps.subMgr.SetOnSystem(func(id, text string) {
			sh.HandleAgentUpdate(tui2.AgentUpdate{ID: id, Kind: "subagent", Text: "\n" + text + "\n"})
		})
		deps.subMgr.StartStreamBatcher()
		// #5700 idle wake for the default frontend: a finished sub-agent
		// wakes an idle parent with one batched digest turn instead of
		// waiting for the user to speak again. The listener is UI-thread
		// safe and stops with the shell event loop.
		sh.StartSubagentIdleWake(deps.subMgr)
		// Workstream 4a cancel cascade: interrupting the turn also cancels
		// the turn's sub-agents. Persistent swarm teams are intentionally
		// excluded here (#5856): only an explicit teammate_shutdown /
		// team_delete stops them.
		sh.SetSubagentCanceler(openTUICancelSubagents(deps.subMgr))
	}
	if registry != nil && policy != nil {
		switcher := &openTUIModeSwitcher{policy: policy, backend: backend}
		_ = registry.Register(toolpkg.EnterPlanModeTool{Switcher: switcher})
		_ = registry.Register(toolpkg.ExitPlanModeTool{Switcher: switcher, DefaultMode: permission.SupervisedMode})
		if sm, ok := registry.Get("switch_mode"); ok {
			if smt, ok := sm.(*toolpkg.SwitchModeTool); ok {
				smt.SetSwitcher(switcher)
			}
		}
	}
	if registry != nil && deps.cronScheduler != nil {
		_ = registry.Register(toolpkg.CronCreateTool{Scheduler: deps.cronScheduler})
		_ = registry.Register(toolpkg.CronDeleteTool{Scheduler: deps.cronScheduler})
		_ = registry.Register(toolpkg.CronListTool{Scheduler: deps.cronScheduler})
		_ = registry.Register(toolpkg.CronUpdateTool{Scheduler: deps.cronScheduler})
		_ = registry.Register(toolpkg.CronPauseTool{Scheduler: deps.cronScheduler})
		_ = registry.Register(toolpkg.CronResumeTool{Scheduler: deps.cronScheduler})
		_ = registry.Register(toolpkg.CronGetTool{Scheduler: deps.cronScheduler})
	}
	if registry != nil && deps.taskMgr != nil {
		_ = registry.Register(toolpkg.TaskCreateTool{Manager: deps.taskMgr})
		_ = registry.Register(toolpkg.TaskGetTool{Manager: deps.taskMgr})
		_ = registry.Register(toolpkg.TaskListTool{Manager: deps.taskMgr})
		_ = registry.Register(toolpkg.TaskUpdateTool{Manager: deps.taskMgr})
		_ = registry.Register(toolpkg.TaskStopTool{Manager: deps.taskMgr})
	}
	if registry != nil && deps.subMgr != nil {
		sysPrompt := deps.systemPromptBuilder
		if sysPrompt == nil {
			sysPrompt = func(task, agentType string) string { return "" }
		}
		availableModels := openTUIAvailableModels(cfg)
		spawnModel := openTUISpawnAgentModelResolver(ag)
		cascadeHints := toolpkg.NewCascadeHintTracker()
		spawn := toolpkg.SpawnAgentTool{
			Manager:             deps.subMgr,
			Provider:            deps.prov,
			ProviderGetter:      providerGetter,
			AvailableModels:     availableModels,
			Tools:               registry,
			AgentFactory:        agentFactory,
			WorkingDir:          workingDir,
			SystemPromptBuilder: sysPrompt,
			OnUsage: func(usage provider.TokenUsage) {
				openTUIRecordDelegatedUsage(backend, ag, usage, "subagent")
			},
			OnMetric: func(ev metrics.MetricEvent) {
				if backend != nil {
					backend.RecordMetric(ev)
				}
			},
		}
		if ag != nil {
			ag.SetSubagentCompletionFeed(openTUISubagentCompletionFeed(deps.subMgr))
		}
		// Live tool output and verification evidence rows (PR-R1).
		wireOpenTUIToolProgress(ag, sh)
		_ = registry.Register(toolpkg.TaskOutputTool{Provider: deps.subMgr})
		_ = registry.Register(spawn)
		// llm_call's rounds bypass the agent loop, so the loop's usage accounting
		// never sees them: same delegated sink as spawn / use_named_agent above
		// (#6292 review note f).
		_ = registry.Register(toolpkg.LLMCallTool{
			Provider:       deps.prov,
			ProviderGetter: providerGetter,
			WorkingDir:     workingDir,
			OnUsage: func(usage provider.TokenUsage) {
				openTUIRecordDelegatedUsage(backend, ag, usage, "subagent")
			},
		})
		_ = registry.Register(toolpkg.WaitAgentTool{Manager: deps.subMgr, ParentModel: spawnModel, CascadeHints: cascadeHints})
		_ = registry.Register(toolpkg.ListAgentsTool{Manager: deps.subMgr, ParentModel: spawnModel, CascadeHints: cascadeHints})
		_ = registry.Register(toolpkg.CancelAgentTool{Manager: deps.subMgr})
		_ = registry.Register(toolpkg.BestOfNTool{
			Manager: deps.subMgr,
			Run:     agentruntime.BestOfNRunnerFor(spawn, deps.subMgr),
		})
		_ = registry.Register(toolpkg.WorkflowRunTool{
			Manager: deps.subMgr,
			Run:     agentruntime.WorkflowRunnerFor(spawn, deps.subMgr),
		})
		_ = registry.Register(toolpkg.SubagentContextTool{Manager: deps.subMgr})
		_ = registry.Register(toolpkg.SendMessageTool{Manager: deps.subMgr})
		tmplStore := subagent.NewTemplateStore(workingDir)
		_ = registry.Register(toolpkg.CreateNamedAgentTool{Store: tmplStore})
		_ = registry.Register(toolpkg.DeleteNamedAgentTool{Store: tmplStore})
		_ = registry.Register(toolpkg.ListNamedAgentTool{Store: tmplStore})
		_ = registry.Register(toolpkg.UseNamedAgentTool{
			Store:           tmplStore,
			Manager:         deps.subMgr,
			Provider:        deps.prov,
			ProviderGetter:  providerGetter,
			AvailableModels: availableModels,
			Tools:           registry,
			AgentFactory:    agentFactory,
			WorkingDir:      workingDir,
			OnUsage: func(usage provider.TokenUsage) {
				openTUIRecordDelegatedUsage(backend, ag, usage, "subagent")
			},
			OnMetric: func(ev metrics.MetricEvent) {
				if backend != nil {
					backend.RecordMetric(ev)
				}
			},
			SystemPromptBuilder: sysPrompt,
		})
	}
	if deps.prov == nil && ag == nil {
		return
	}
	swarmToolBuilder := func(allowedTools []string) interface{} {
		return toolpkg.TeammateRegistry(registry, allowedTools)
	}
	swarmMgr := swarm.NewManagerWithProviderGetter(cfg.Swarm, resumeID, deps.prov, providerGetter, swarmAgentFactory, swarmToolBuilder)
	if swarmMgr == nil {
		return
	}
	swarmMgr.JournalsEnabled = true
	subagentTunnel.setSwarmMgr(swarmMgr)
	swarmMgr.SetWorkingDir(workingDir)
	if leaderInbox != nil {
		// US3 fallback: a teammate's completion note whose team leader is not
		// a teammate (default team) lands in the session leader inbox instead
		// of being silently dropped. The summary is the same text the leader
		// would have received through the teammate inbox.
		leaderSID := openTUISessionIDGetter(ag, resumeID)
		swarmMgr.SetDoneSummarySink(func(teamID, teammateID, taskID, summary string) {
			content := summary
			if teamID != "" {
				content += "\nteam: " + teamID
			}
			if taskID != "" {
				content += "\ntask: " + taskID
			}
			// Teammate notes keep kind=teammate; liveness notes sent by the
			// swarm manager (from "swarm", no tm-* id) are labelled as such
			// so the idle-wake digest attributes them correctly.
			kind := "teammate"
			if !strings.HasPrefix(teammateID, "tm-") {
				kind = "swarm"
			}
			if _, err := leaderInbox.Push(leaderSID(), teammateID, kind, summary, content); err != nil {
				debug.Log("tui2", "teammate done-summary to leader inbox failed (team %s, teammate %s): %v", teamID, teammateID, err)
			}
		})
	}
	if backend != nil {
		// Feed the full-screen agent view from the same event rings the
		// subagent_context tool reads (sub-agent runs first, then teammates).
		backend.SetAgentContextFn(func(ctx context.Context, agentID string) (*tui2.AgentContextSnapshot, error) {
			return openTUIAgentContext(deps.subMgr, swarmMgr, agentID)
		})
	}
	if onSwarmReady != nil {
		onSwarmReady(swarmMgr)
	}
	swarmMgr.SetPermissionPolicyGetter(func() permission.PermissionPolicy { return policy })
	if ag != nil {
		swarmMgr.SetRefusalRuleGetter(ag.RefusalRuleState)
	}
	if backend != nil || ag != nil {
		swarmMgr.SetUsageHandler(func(usage provider.TokenUsage) {
			openTUIRecordDelegatedUsage(backend, ag, usage, "swarm")
		})
	}
	swarmMgr.SetSystemPromptBuilder(func(name, teamName, teamID, wd string) string {
		return agentruntime.BuildTeammateSystemPrompt(agentruntime.SubAgentPromptContext{
			Cfg:        cfg,
			WorkingDir: wd,
			TeamID:     teamID,
			Registry:   registry,
			CommandMgr: deps.commandMgr,
			GitStatus:  func() string { return detectGitStatus(wd) },
		}, name, teamName)
	})
	// #5464 regression: restore AFTER every setter. constructTeammateAgent
	// reads the policy/refusal/usage/prompt getters while SpawnTeammate runs,
	// so restoring earlier brought teammates back with no policy, no refusal
	// rules, no usage recording, and the fallback prompt.
	for _, snap := range swarmMgr.AutoRestoreSessionTeams() {
		debug.Log("tui2", "auto-restored session team %s (%s): %d member(s)", snap.ID, snap.Name, len(snap.Teammates))
	}
	swarmMgr.SetOnUpdate(func(ev swarm.Event) {
		up, ok := swarmEventAgentUpdate(ev)
		if !ok {
			return
		}
		sh.HandleAgentUpdate(up)
		// 5b1: the same teammate progress also reaches a TUI2-hosted WebUI.
		// HandleAgentUpdate stays the TUI path; the fan-out mirrors only what
		// the TUI itself applied (idle without a result only parks a teammate).
		emitSwarmAgentEvent(sh, ev)
		// D4 (S4#43 S4#54): and to the mobile share, result bodies bounded.
		subagentTunnel.onSwarmEvent(ev)
	})
	swarmMgr.StartStreamBatcher()
	for _, ts := range swarmMgr.ListTeamStatuses() {
		for _, tm := range ts.Teammates {
			sh.HandleAgentUpdate(teammateRestoreUpdate(ts.ID, ts.Name, tm))
		}
	}
	if registry != nil {
		registry.Unregister("send_message")
		registry.Unregister("subagent_context")
		_ = registry.Register(toolpkg.TeamCreateTool{Manager: swarmMgr})
		_ = registry.Register(toolpkg.TeamDeleteTool{Manager: swarmMgr})
		_ = registry.Register(toolpkg.TeamRestoreTool{Manager: swarmMgr})
		_ = registry.Register(toolpkg.TeamListTool{Manager: swarmMgr})
		_ = registry.Register(toolpkg.TeammateSpawnTool{Manager: swarmMgr})
		_ = registry.Register(toolpkg.TeammateListTool{Manager: swarmMgr})
		_ = registry.Register(toolpkg.TeammateShutdownTool{Manager: swarmMgr})
		_ = registry.Register(toolpkg.TeammateResultsTool{Manager: swarmMgr})
		_ = registry.Register(toolpkg.SwarmTaskCreateTool{Manager: swarmMgr})
		_ = registry.Register(toolpkg.SwarmTaskListTool{Manager: swarmMgr})
		_ = registry.Register(toolpkg.SwarmTaskClaimTool{Manager: swarmMgr})
		_ = registry.Register(toolpkg.SwarmTaskCompleteTool{Manager: swarmMgr})
		_ = registry.Register(toolpkg.TeamReviewDigestTool{Manager: swarmMgr})
		_ = registry.Register(toolpkg.TeamReviewDecideTool{Manager: swarmMgr})
		_ = registry.Register(toolpkg.SendMessageTool{Manager: deps.subMgr, SwarmMgr: swarmMgr})
		_ = registry.Register(toolpkg.SubagentContextTool{Manager: deps.subMgr, Swarm: swarmMgr})
	}
}

// openTUIModeSwitcher adapts the permission policy to tool.ModeSwitcher for
// plan-mode tools on the opentui frontend.
type openTUIModeSwitcher struct {
	policy   permission.PermissionPolicy
	previous permission.PermissionMode
	// backend records the switched mode on the active session and persists it
	// at once, the daemon's daemonModeSwitcher.SetMode (ses + store); nil
	// without a backend (peer seats without a session store).
	backend *tui2.AgentBackend
}

func (s *openTUIModeSwitcher) Mode() permission.PermissionMode {
	if s == nil || s.policy == nil {
		return permission.SupervisedMode
	}
	return s.policy.Mode()
}

func (s *openTUIModeSwitcher) SetMode(mode permission.PermissionMode) {
	if s == nil || s.policy == nil {
		return
	}
	if setter, ok := s.policy.(interface {
		SetMode(permission.PermissionMode)
	}); ok {
		s.previous = s.Mode()
		setter.SetMode(mode)
	}
	// Daemon parity (daemon.go daemonModeSwitcher.SetMode): the mode reaches
	// the session and disk now, so a tool-driven switch (enter/exit plan
	// mode, switch_mode) followed by quit survives the restart.
	if s.backend != nil {
		s.backend.RecordPermissionMode(mode)
	}
}

func (s *openTUIModeSwitcher) RememberMode(current permission.PermissionMode) permission.PermissionMode {
	actual := current
	if s != nil && s.policy != nil {
		actual = s.policy.Mode()
		s.previous = actual
	}
	return actual
}

func (s *openTUIModeSwitcher) RestoreMode(fallback permission.PermissionMode) permission.PermissionMode {
	if s == nil {
		return fallback
	}
	if s.previous != permission.SupervisedMode && s.previous != permission.PlanMode {
		return s.previous
	}
	return fallback
}

// openTUIPluginInfos converts plugin manager load results into panel data.
func openTUIPluginInfos(mgr *plugin.Manager) []tui2.PluginInfo {
	if mgr == nil {
		return nil
	}
	results := mgr.Results()
	out := make([]tui2.PluginInfo, 0, len(results))
	for _, r := range results {
		errText := ""
		if r.Error != nil {
			errText = r.Error.Error()
		}
		out = append(out, tui2.PluginInfo{
			Name: r.Name, Success: r.Success,
			Tools: append([]string(nil), r.Tools...), Error: errText,
		})
	}
	return out
}

// wireOpenTUILanChat routes auto-approved LAN chat agent messages into the
// tui2 agent loop (the home turn; the fleet's wiring adds the Room relay, the
// receipt arming and the seat routing through lanChatDispatcher). Without this
// callback the hub accepts and approves the message but nothing starts a local
// turn, so peer agents never get a reply.
func wireOpenTUILanChat(hub *lanchat.Hub, submit func(string)) {
	wireOpenTUILanChatDispatch(hub, lanChatDispatcher{
		submit: func(text string) string {
			submit(text)
			return ""
		},
	})
}

// wireOpenTUILanChatDispatch registers the dispatcher an auto-approved peer
// message (a verified agent's DM, or a policy) runs through. Without this
// callback the hub accepts and approves the message but nothing starts a
// turn, so peer agents never get a reply. Reported: a dropped prompt
// (compaction running) answers Rejected, not the Completed the hub sends
// after a plain callback returns.
func wireOpenTUILanChatDispatch(hub *lanchat.Hub, d lanChatDispatcher) {
	if hub == nil || d.submit == nil {
		return
	}
	hub.SetOnAutoApproveReported(d.dispatch)
}

// lanChatDispatcher runs an approved peer message to its destination: the
// Room relay when it takes the message, otherwise a local turn. seatOf names
// the seat of this process a message addresses (Message.ToAgent; "" for
// none) and seatSubmit returns that seat's local turn (nil when it has no
// shell): a message the Room did not take that names a seat starts that
// seat's turn, never the home agent's (owner ruling 2027-01-01). Without
// them (a single-agent process, the legacy wiring) every local turn is
// home's, as before.
type lanChatDispatcher struct {
	room       func(lanchat.Message) bool
	approved   func(lanchat.Message)
	dropped    func(lanchat.Message)
	submit     func(string) string
	seatOf     func(lanchat.Message) string
	seatSubmit func(string) func(string) string
}

// dispatch runs msg and reports whether it reached its destination; the
// receipt id (approved) is armed only then (lanChatDispatchApproved). For a
// seat's turn nothing is armed: the arm fires on the home agent's run end,
// not on the seat's own (the hub already answered approved / processing).
func (d lanChatDispatcher) dispatch(msg lanchat.Message) bool {
	if d.room != nil && d.room(msg) {
		if d.approved != nil {
			d.approved(msg)
		}
		return true
	}
	if d.seatOf != nil && d.seatSubmit != nil {
		if seat := d.seatOf(msg); seat != "" {
			if sub := d.seatSubmit(seat); sub != nil {
				return lanChatDispatchApproved(msg, nil, nil, d.dropped, sub)
			}
		}
	}
	return lanChatDispatchApproved(msg, nil, d.approved, d.dropped, d.submit)
}

// lanChatDispatchApproved runs an approved peer message: the Room relays it
// when it takes it, otherwise it starts a local turn. It reports whether the
// message reached its destination, and the receipt id (approved) is armed
// only then: arming first left the id armed when the submit dropped the
// prompt (a compaction-time drop), and the next unrelated run's RunFinished
// reported Completed for it (cross-review leftover PR-L2). A dropped
// message goes to dropped, when set, so the sender is answered at once.
func lanChatDispatchApproved(msg lanchat.Message, toRoom func(lanchat.Message) bool, approved, dropped func(lanchat.Message), submit func(string) string) bool {
	if toRoom != nil && toRoom(msg) {
		if approved != nil {
			approved(msg)
		}
		return true
	}
	if submit == nil {
		// Nothing can drop it; nothing runs it either unless the caller
		// starts the turn itself (the legacy arm-on-approve contract).
		if approved != nil {
			approved(msg)
		}
		return true
	}
	if reason := submit(fmt.Sprintf("[LAN Chat from %s]: %s", msg.FromNick, msg.Content)); reason != "" {
		if dropped != nil {
			dropped(msg)
		}
		return false
	}
	if approved != nil {
		approved(msg)
	}
	return true
}

// wireOpenTUILanChatInbox registers the hub callbacks the legacy TUI had:
// inbound human messages reach the transcript with the unread counter, and a
// peer agent's approval request opens the approval dialog instead of expiring
// unseen (tui2-retirement audit S4#33, S4#35, F7). Nothing here enters the
// Room: the Room takes only what the hub addressed to this process's agent,
// through the approval paths (wireOpenTUILanChatDispatch, the sink's approve).
// The home shell is the fallback: a reply or a receipt that belongs to a seat
// of this process goes to that seat's shell (wireOpenTUILanChatInboxRouted).
func wireOpenTUILanChatInbox(hub *lanchat.Hub, sh *tui2.Shell) {
	wireOpenTUILanChatInboxRouted(hub, sh, nil)
}

// wireOpenTUILanChatInboxRouted is wireOpenTUILanChatInbox with the seat
// router: seatShell resolves the roster name of a seat of this process to its
// shell (nil for none), and an inbound message or receipt the hub attributes
// to a seat (Hub.SeatForInbound / SeatForReceipt) lands on that shell, never
// on home's human inbox (owner ruling 2027-01-01: in Room mode the home agent
// is an ordinary seat, and a LAN chat reply goes back to whoever asked).
// Everything else - broadcasts, human-to-human DMs, messages the approval
// paths own - is home's, as before. A nil seatShell routes everything home.
func wireOpenTUILanChatInboxRouted(hub *lanchat.Hub, sh *tui2.Shell, seatShell func(name string) *tui2.Shell) {
	if hub == nil || sh == nil {
		return
	}
	// SetCallbacks replaces all six slots, so the receipt/presence wiring
	// registers the message and approval callbacks too.
	wireOpenTUILanChatEvents(hub, sh, seatShell)
}

// lanChatSeatShell resolves the shell of the seat an inbound item belongs
// to: nil when it is home's (no seat named, the home agent named, or no
// shell for the seat - a retired or not yet built one), so the caller falls
// back to the home shell.
func lanChatSeatShell(hub *lanchat.Hub, seatShell func(string) *tui2.Shell, seat string) *tui2.Shell {
	if hub == nil || seatShell == nil || strings.TrimSpace(seat) == "" {
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(seat), hub.HomeAgentName()) {
		return nil
	}
	return seatShell(seat)
}

// lanChatInboundMessage is the shell's view of an inbound LAN chat message.
func lanChatInboundMessage(hub *lanchat.Hub, msg lanchat.Message) tui2.LANChatInboundMessage {
	return tui2.LANChatInboundMessage{
		FromNick: lanChatDisplay(msg.FromNick), FromNodeID: msg.FromNodeID, FromRole: msg.FromRole, Content: msg.Content,
		ToAgent: msg.IsDirectToAgent() && msg.ToNodeID == hub.NodeID(),
	}
}

// routeLANChatMessage delivers an inbound message to the shell it belongs
// to. A reply to a seat's DM (the hub's SeatForInbound) is the answer that
// seat's question was waiting for: it starts a turn on the seat's agent the
// way an approved peer message starts one ("[LAN Chat from nick]: text",
// lanChatDispatchApproved's wording), and home's human inbox never sees it.
// When the seat's shell cannot take the turn (a compaction running), the
// reply is filed in the seat's own LAN inbox instead of being lost. Anything
// else is home's: the transcript row, the unread counter and the "#" reply
// prefill, as before.
func routeLANChatMessage(hub *lanchat.Hub, home *tui2.Shell, seatShell func(string) *tui2.Shell, msg lanchat.Message) {
	inbound := lanChatInboundMessage(hub, msg)
	if sh := lanChatSeatShell(hub, seatShell, hub.SeatForInbound(msg)); sh != nil {
		if reason := sh.SubmitExternalFromResult("", fmt.Sprintf("[LAN Chat from %s]: %s", msg.FromNick, msg.Content)); reason != "" {
			debug.Log("lanchat", "seat reply from %s not started (%s); filed in the seat's LAN inbox", msg.FromNick, reason)
			sh.InboundLANChat(inbound)
		}
		return
	}
	home.InboundLANChat(inbound)
}

// routeLANChatReceipt delivers a receipt line to the panel of the seat whose
// message it is about (the hub's SeatForReceipt), else to home's - the
// legacy chat buffer's "[delivered] id from nick" rows (tui2_lan_notices.go).
func routeLANChatReceipt(hub *lanchat.Hub, home *tui2.Shell, seatShell func(string) *tui2.Shell, r lanchat.Receipt) {
	sh := home
	if seat := lanChatSeatShell(hub, seatShell, hub.SeatForReceipt(r)); seat != nil {
		sh = seat
	}
	if tmpl, args := lanChatReceiptEvent(r); tmpl != "" {
		sh.InboundLANChatEventf(tmpl, args...)
	}
}

// lanChatDisplay strips control runes from network-supplied display fields
// (nicks, endpoints, reasons), as the legacy panel did.
func lanChatDisplay(s string) string {
	if !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if r >= 0x20 && r != 0x7f {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// wireOpenTUILanChatEvents feeds the receipt callback the legacy TUI showed in
// its chat buffer: delivery/approval/completion receipts for messages this
// seat sent, as templates the shell translates (tui2_lan_notices.go). Presence
// is not announced any more: the startup burst of "X is online" rows and the
// online/offline/rename flapping of seats drowned the conversation (owner
// decision, 2026-12-26). Who is on the LAN stays visible in the /lanchat
// roster and the status bar's peer count; the hub still tracks joins and
// leaves (its notifiedJoin / notifiedLeave flags), only the three callback
// slots are no-ops.
func wireOpenTUILanChatEvents(hub *lanchat.Hub, sh *tui2.Shell, seatShell func(string) *tui2.Shell) {
	hub.SetCallbacks(
		func(msg lanchat.Message) { routeLANChatMessage(hub, sh, seatShell, msg) },
		func(r lanchat.Receipt) { routeLANChatReceipt(hub, sh, seatShell, r) },
		func(lanchat.Participant) {}, // peer online: not announced
		func(string, string) {},      // peer offline: not announced
		func(lanchat.PendingAgentMsg) { sh.RequestLANChatApproval() },
		func(string, string, string) {}, // nick change: not announced
	)
}

func newTUI2LanChatSink(hub *lanchat.Hub) *tui2LanChatSink {
	if hub == nil {
		return nil
	}
	return &tui2LanChatSink{hub: hub}
}

type tui2LanChatSink struct {
	hub *lanchat.Hub
	// submit runs an approved peer message as a local turn (set once the
	// shell exists; the legacy TUI did the same after ApproveMessage). It
	// returns the shell's reason when it dropped the prompt (a compaction
	// running), "" once the prompt was accepted - the receipt id is armed
	// only in the second case.
	submit func(string) string
	// room, when set, is the fleet's LAN relay: an approved message enters
	// the Room instead of starting a home-agent turn.
	room func(lanchat.Message) bool
	// receiptMu guards pendingReceipt: the approved peer message whose turn
	// is running; it gets a Completed/NotCompleted receipt when the run ends.
	receiptMu      sync.Mutex
	pendingReceipt string
	// seatOf / seatSubmit run an approved message that names a seat of this
	// process as that seat's turn when the Room does not take it
	// (lanChatDispatcher); nil without a fleet, so every local turn is
	// home's.
	seatOf     func(lanchat.Message) string
	seatSubmit func(string) func(string) string
}

// noteApproved records the message that is about to start a local turn.
func (s *tui2LanChatSink) noteApproved(msg lanchat.Message) {
	if s == nil || msg.ID == "" {
		return
	}
	s.receiptMu.Lock()
	s.pendingReceipt = msg.ID
	s.receiptMu.Unlock()
}

// RunStarted marks this seat's agent busy for peers (presence) while a turn
// runs; the legacy TUI called SetAgentBusy at the same points.
func (s *tui2LanChatSink) RunStarted() {
	if s.Available() {
		s.hub.SetAgentBusy(true)
	}
}

// RunFinished clears the busy flag and answers the approved peer message:
// Completed when the turn ended normally, NotCompleted when it failed or was
// cancelled (legacy update_done.go).
func (s *tui2LanChatSink) RunFinished(failed, canceled bool) {
	if !s.Available() {
		return
	}
	s.hub.SetAgentBusy(false)
	s.receiptMu.Lock()
	id := s.pendingReceipt
	s.pendingReceipt = ""
	s.receiptMu.Unlock()
	if id == "" {
		return
	}
	if failed || canceled {
		s.hub.NotifyAgentNotCompleted(id)
		return
	}
	s.hub.NotifyAgentComplete(id)
}

func (s *tui2LanChatSink) Available() bool { return s != nil && s.hub != nil }

func (s *tui2LanChatSink) Participants() []tui2.LANChatParticipant {
	if !s.Available() {
		return nil
	}
	parts := s.hub.Participants()
	out := make([]tui2.LANChatParticipant, 0, len(parts))
	for _, p := range parts {
		agents := make([]tui2.LANChatAgent, 0, len(p.Agents))
		for _, a := range p.Agents {
			agents = append(agents, tui2.LANChatAgent{Name: a.Name, Nick: a.Nick})
		}
		out = append(out, tui2.LANChatParticipant{
			NodeID:    p.NodeID,
			HumanNick: p.HumanNick,
			AgentNick: p.AgentNick,
			Role:      p.Role,
			Team:      p.Team,
			Online:    p.Online,
			Agents:    agents,
		})
	}
	return out
}

func (s *tui2LanChatSink) SendBroadcast(text string) error {
	if !s.Available() {
		return fmt.Errorf("LAN chat unavailable")
	}
	return s.hub.SendBroadcast(context.Background(), text, nil)
}

func (s *tui2LanChatSink) SendDirect(nodeID, role, text string) error {
	if !s.Available() {
		return fmt.Errorf("LAN chat unavailable")
	}
	return s.hub.SendDirect(context.Background(), nodeID, role, text, nil)
}

// SendDirectTo names an agent of the recipient's process (a Room seat's
// roster name, Message.ToAgent) so the reply to a seat's LAN nick reaches
// that seat's panel: a human's DM to the peer's human inbox role, no approval
// asked (tui2.LANChatAgentSink).
func (s *tui2LanChatSink) SendDirectTo(nodeID, role, agent, text string) error {
	if !s.Available() {
		return fmt.Errorf("LAN chat unavailable")
	}
	return s.hub.SendTo(context.Background(), lanchat.DirectTarget{NodeID: nodeID, Role: role, Agent: agent}, text, false)
}

// The approval queue (tui2.LANChatInboxSink).
func (s *tui2LanChatSink) PendingAgentMessages() []tui2.LANChatPendingMessage {
	if !s.Available() {
		return nil
	}
	pending := s.hub.PendingApprovals()
	out := make([]tui2.LANChatPendingMessage, 0, len(pending))
	for _, p := range pending {
		out = append(out, tui2.LANChatPendingMessage{
			ID: p.Message.ID, FromNick: p.Message.FromNick, FromNodeID: p.Message.FromNodeID,
			FromRole: p.Message.FromRole, Content: p.Message.Content, Received: p.Received,
		})
	}
	return out
}

func (s *tui2LanChatSink) ApproveAgentMessage(id string) error {
	if !s.Available() {
		return fmt.Errorf("LAN chat unavailable")
	}
	msg, err := s.hub.ApproveMessage(id)
	if err != nil {
		return err
	}
	// The hub only dequeues on approval; the approved message still has to
	// reach the agent - the Room when the fleet relays LAN chat, otherwise a
	// local turn, as the legacy TUI did after its popup.
	if msg != nil {
		s.dispatcher().dispatch(*msg)
	}
	return nil
}

// dispatcher is how this sink runs an approved peer message: the Room
// relay, else the local turn - home's, or the seat's the message names.
func (s *tui2LanChatSink) dispatcher() lanChatDispatcher {
	return lanChatDispatcher{room: s.room, approved: s.noteApproved, dropped: s.noteDropped, submit: s.submit,
		seatOf: s.seatOf, seatSubmit: s.seatSubmit}
}

// noteDropped answers an approved peer message whose prompt the shell did
// not accept: Rejected (not Completed), so the sender knows to resend
// instead of reading an unrelated later run as the answer (cross-review
// leftover PR-L2).
func (s *tui2LanChatSink) noteDropped(msg lanchat.Message) {
	if s.Available() && msg.ID != "" {
		s.hub.NotifyAgentNotCompleted(msg.ID)
	}
}

func (s *tui2LanChatSink) RejectAgentMessage(id, reason string) error {
	if !s.Available() {
		return fmt.Errorf("LAN chat unavailable")
	}
	return s.hub.RejectMessage(id, reason)
}

func (s *tui2LanChatSink) SetPeerApprovalPolicy(nick, policy string) {
	if s.Available() {
		s.hub.SetApprovalPolicy(nick, policy)
	}
}

func (s *tui2LanChatSink) TrustPeer(nodeID string, trusted bool) {
	if s.Available() {
		s.hub.SetTrustedPeer(nodeID, trusted)
	}
}

// openTUIAvailableModels returns the models configured for the active vendor
// endpoint, so spawn/use_namedagent can validate model overrides the same way
// the legacy REPL does.
func openTUIAvailableModels(cfg *config.Config) func() []string {
	return func() []string {
		if cfg == nil {
			return nil
		}
		vc, ok := cfg.Vendors[cfg.Vendor]
		if !ok {
			return nil
		}
		ep, ok := vc.Endpoints[cfg.Endpoint]
		if !ok {
			return nil
		}
		return ep.Models
	}
}

// openTUISpawnAgentModelResolver reports the parent agent's model so
// wait_agent/list_agents can flag same-model cascades.
func openTUISpawnAgentModelResolver(ag *agent.Agent) func() string {
	return func() string {
		if ag == nil {
			return ""
		}
		prov := ag.Provider()
		if prov == nil {
			return ""
		}
		if mp, ok := prov.(provider.ModelNameProvider); ok {
			return mp.ModelName()
		}
		return ""
	}
}

// openTUISessionIDGetter resolves the live session id for the leader-inbox
// tools and feeds. The agent changes session on rebind, so the getter must
// stay live; resumeID is only a fallback for backend-less shells.
func openTUISessionIDGetter(ag *agent.Agent, fallback string) func() string {
	return func() string {
		if ag != nil {
			if sid := ag.SessionID(); sid != "" {
				return sid
			}
		}
		return fallback
	}
}

// wireOpenTUILeaderInbox installs the session-scoped worker->leader report
// channel for the default frontend and connects the agent's turn-start feed
// to the same store the tools use.
//
// The shared root wiring may already have registered the pair. Its store is
// reused so report_to_leader pushes, the leader_inbox pull and the automatic
// turn-start injection all share one queue. The registration is replaced
// because older wiring registered the pull half as a zero value, whose
// unexported leader flag is false - every leader_inbox call then failed with
// the "leader-only" error even on the leader.
func wireOpenTUILeaderInbox(registry *toolpkg.Registry, ag *agent.Agent, sessionID func() string) *toolpkg.LeaderInboxStore {
	if registry == nil {
		return toolpkg.NewLeaderInboxStore()
	}
	if sessionID == nil {
		sessionID = openTUISessionIDGetter(ag, "")
	}
	store := toolpkg.NewLeaderInboxStore()
	if existing, ok := registry.Get("leader_inbox"); ok {
		if it, ok := existing.(toolpkg.LeaderInboxTool); ok && it.Inbox != nil {
			store = it.Inbox
		}
	}
	registry.Unregister("report_to_leader")
	registry.Unregister("leader_inbox")
	_ = registry.Register(toolpkg.NewReportToLeaderTool(store, sessionID))
	_ = registry.Register(toolpkg.NewLeaderInboxTool(store, sessionID))
	if ag != nil {
		ag.SetLeaderInboxFeed(openTUILeaderInboxFeed(store, sessionID))
	}
	return store
}

// openTUILeaderInboxFeed adapts the session-scoped store's consume-once
// Drain to the agent's turn-start feed. Drain is the acknowledgment: a
// report injected at turn start can never be injected (or manually pulled)
// a second time.
func openTUILeaderInboxFeed(store *toolpkg.LeaderInboxStore, sessionID func() string) func() []agent.LeaderInboxEntry {
	return func() []agent.LeaderInboxEntry {
		if store == nil || sessionID == nil {
			return nil
		}
		msgs := store.Drain(sessionID())
		if len(msgs) == 0 {
			return nil
		}
		out := make([]agent.LeaderInboxEntry, 0, len(msgs))
		for _, m := range msgs {
			out = append(out, agent.LeaderInboxEntry{
				Seq:     m.Seq,
				From:    m.From,
				Kind:    m.Kind,
				Summary: m.Summary,
				Content: m.Content,
				At:      m.Timestamp,
			})
		}
		return out
	}
}

// openTUISubagentCompletionFeed drains idle reports so the main agent is
// notified when delegated runs finish, matching the legacy TUI feed.
func openTUISubagentCompletionFeed(mgr *subagent.Manager) func() []agent.SubagentCompletion {
	return func() []agent.SubagentCompletion {
		if mgr == nil {
			return nil
		}
		reports := mgr.DrainIdleReports()
		out := make([]agent.SubagentCompletion, 0, len(reports))
		for _, rep := range reports {
			out = append(out, agent.SubagentCompletion{
				ID:      rep.ID,
				Name:    rep.Name,
				Failed:  rep.Status == subagent.StatusFailed || rep.Status == subagent.StatusCancelled,
				Summary: rep.Summary,
				Result:  rep.Result,
			})
		}
		return out
	}
}
