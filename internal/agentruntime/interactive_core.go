package agentruntime

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/commands"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/lsp"
	"github.com/topcheer/ggcode/internal/mcp"
	"github.com/topcheer/ggcode/internal/memory"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/plugin"
	grpcplugin "github.com/topcheer/ggcode/internal/plugin/grpc"
	"github.com/topcheer/ggcode/internal/safego"

	"github.com/topcheer/ggcode/internal/memreclaim"
	"github.com/topcheer/ggcode/internal/metrics"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/sessionidx"
	"github.com/topcheer/ggcode/internal/sessionidxd"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tunnel"
	"github.com/topcheer/ggcode/internal/webrtc"
)

type InteractiveRuntimeCore struct {
	Registry         *tool.Registry
	MCPManager       *plugin.MCPManager
	PluginManager    *plugin.Manager
	GRPCPluginMgr    *grpcplugin.Manager
	AutoMemory       *memory.AutoMemory
	ProjectAutoMem   *memory.AutoMemory
	SaveMemoryTool   *tool.SaveMemoryTool
	DeleteMemoryTool *tool.DeleteMemoryTool
	StartupAssets    StartupAssets
	StartupNotices   []string
	CommandManager   *commands.Manager
	Tunnel           *TunnelHost
	configAccess     *configAccess
	configPath       string
	workingDir       string

	mcpCtx          context.Context
	mcpCancel       context.CancelFunc
	mcpHotReload    *MCPHotReload
	configHotReload *ConfigHotReload
	skillHotReload  *SkillHotReload

	// sessionIndex and memReclaimStop belong to this core's build, not to
	// the process: a front-end that rebuilds the core in-process must stop
	// them (ReleaseForRebuild), or every rebuild leaks their loops.
	sessionIndex *sessionidx.Manager
	// sessionIndexStarted closes once the goroutine running Start has
	// returned - i.e. after Start spawned the loop and janitor that Stop's
	// Wait covers. ReleaseForRebuild waits on it (bounded, see
	// sessionIndexStartWait) before Stop: a Stop that lands earlier sees the
	// WaitGroup at zero and returns while Start is still mutating the manager
	// (the -race between the sessionidxStart goroutine and ReleaseForRebuild).
	sessionIndexStarted chan struct{}
	memReclaimStop      func()

	samplingProvider provider.Provider

	// configAgent is the agent SetConfigAgent bound the core to, for the one
	// thing the core owes it at the process-final Close: the release of its LLM
	// record tape(s) (releaseConfigAgentLLMTape). Written at setup like
	// samplingProvider, read once at Close.
	configAgent *agent.Agent
}

// CoreOption shapes what BuildInteractiveRuntimeCore sets up beyond the tools
// and services every front-end needs.
type CoreOption func(*coreOptions)

type coreOptions struct {
	// sessionIndexHost is whether this instance may serve as the
	// machine-wide session-index host.
	sessionIndexHost bool
}

// WithoutSessionIndexHost keeps this instance out of the machine-wide
// session-index host election. It still uses the index - as a client of a
// live host, else with a local build of its own - but never serves siblings:
// a process whose lifetime another program controls (one agent per editor
// window) would otherwise win the election and take the host down with it
// when its window closes.
func WithoutSessionIndexHost() CoreOption {
	return func(o *coreOptions) { o.sessionIndexHost = false }
}

func BuildInteractiveRuntimeCore(cfg *config.Config, workingDir string, policy permission.PermissionPolicy, opts ...CoreOption) (*InteractiveRuntimeCore, error) {
	options := coreOptions{sessionIndexHost: true}
	for _, opt := range opts {
		if opt != nil {
			opt(&options)
		}
	}

	lsp.SetServerOverrides(cfg.LSPServers)

	registry := tool.NewRegistry()
	if err := tool.RegisterBuiltinTools(registry, policy, workingDir, cfg.ProtectedPaths, tool.NewSandboxPolicy(cfg.Sandbox.Enabled, cfg.Sandbox.AllowNetwork, cfg.Sandbox.ExtraWritePaths)); err != nil {
		return nil, err
	}

	mergedServers, _ := mcp.MergeStartupServersWithDeleted(workingDir, cfg.MCPServers, cfg.DeletedMCPServers)

	mergedServers, gateWarnings := applyProjectMCPGate(mergedServers, workingDir)

	// Migration diagnostics are debug-only; only project MCP gate warnings are
	// user-visible startup notices.
	notices := append([]string{}, gateWarnings...)
	for _, warning := range notices {
		debug.Log("mcp", "%s", warning)
	}

	core := &InteractiveRuntimeCore{}
	mcpMgr := plugin.NewMCPManager(mergedServers, registry, workingDir)
	_ = registry.Register(tool.ListMCPCapabilitiesTool{Runtime: mcpMgr})
	_ = registry.Register(tool.GetMCPPromptTool{Runtime: mcpMgr})
	_ = registry.Register(tool.ReadMCPResourceTool{Runtime: mcpMgr})
	mcpMgr.SetSamplingHandler(newMCPSamplingHandler(func() provider.Provider {
		return core.samplingProvider
	}, cfg.MCPSamplingDisabled))
	mcpMgr.SetElicitationHandler(newMCPElicitationHandler(registry))

	pluginMgr := plugin.NewManager()
	pluginMgr.LoadAll(cfg.Plugins)
	if err := pluginMgr.RegisterTools(registry); err != nil {
		return nil, err
	}

	grpcMgr := grpcplugin.NewManager(workingDir)
	grpcConfigs := buildGRPCPluginConfigs(cfg.Plugins)
	_ = grpcMgr.LoadAll(grpcConfigs, registry)

	autoMem := memory.NewAutoMemory()
	projectAutoMem := memory.NewProjectAutoMemory(workingDir)
	saveMemoryTool := tool.NewSaveMemoryTool(autoMem, projectAutoMem)
	_ = registry.Register(saveMemoryTool)

	deleteMemoryTool := tool.NewDeleteMemoryTool(autoMem, projectAutoMem)
	_ = registry.Register(deleteMemoryTool)

	_ = registry.Register(tool.NewListMemoryTool(autoMem, projectAutoMem))

	_ = registry.Register(tool.NewMemoryRecallTool(autoMem, projectAutoMem))

	_ = registry.Register(tool.NewRecallExperienceTool(workingDir))

	// #5446 P3: on-demand package symbols (system prompt carries counts only)
	_ = registry.Register(tool.SymbolsTool{Provider: workspaceSymbols{root: workingDir}})

	// Session-recall index: own-session writes + sibling-session read-only
	// aggregation (background prewarm; refresh cadence per manager defaults).
	var sessionIndex *sessionidx.Manager
	var sessionIndexStarted chan struct{}
	var memReclaimStop func()
	if sessDir, err := session.DefaultDir(); err == nil {
		home := filepath.Join(config.HomeDir(), ".ggcode")
		idxMgr := sessionidx.NewManager(sessDir, "")
		// ① (#5149 idx-123): when a shared host is alive, this instance is
		// a pure client - skip the local self-index heap; the host tail
		// owns every session (incl. our live one) and recall flows through
		// the socket. Host unreachable -> legacy local build at Start.
		idxMgr.SetSelfProbe(func() bool { return sessionidxd.ProbeAlive(home) })
		registry.SetSessionIndex(idxMgr)
		// Start does disk work before it spawns anything; hand the completion
		// off explicitly so ReleaseForRebuild never Stop()s a manager whose
		// Start is still in flight (see sessionIndexStarted).
		idxStarted := make(chan struct{})
		safego.Go("agentruntime.sessionidxStart", func() {
			defer close(idxStarted)
			idxMgr.Start()
		})
		sessionIndex = idxMgr
		sessionIndexStarted = idxStarted
		// #5682: return freed heap to the OS on a slow conditional cadence
		// (MADV_FREE pages otherwise pin RSS far above heap in-use).
		memReclaimStop = memreclaim.Start()

		// Shared-index host (#5149, single-binary constraint): the FIRST
		// interactive instance binds the transport and serves sibling
		// indexes in-process; everyone else stays a client (StartHost
		// returns nil,nil when a live host holds the endpoint) and falls
		// back to its local Manager when the host is unreachable.
		// Daemon home MUST be the machine-level ~/.ggcode (the parent of
		// session.DefaultDir()), NOT config.HomeDir() - HomeDir is the raw
		// user home, which would scatter idxd.sock / sessionidxd.addr into
		// $HOME and break the legacy-addr rolling upgrade (both were found
		// live at /Users/<u>/ on 2026-11-06). The host endpoint must stay
		// machine-scoped for the single-host election.
		// Under `go test` the home dir is the developer's REAL ~/.ggcode:
		// never bind the machine-wide endpoint or enumerate the live idx
		// dir from a test binary.
		if options.sessionIndexHost && !testing.Testing() {
			safego.Go("agentruntime.sessionidxHost", func() {
				stop, err := sessionidxd.StartHost(sessDir, home)
				if err != nil && !errors.Is(err, sessionidx.ErrLeaderAlive) {
					debug.Log("sessionidxd", "host start: %v", err)
					return
				}
				_ = stop // held for the process lifetime; released on exit
			})
		}
	}

	_ = registry.Register(tool.NewRecallToolFlowTool())

	cfgAccess := NewConfigAccess(cfg, workingDir)
	_ = registry.Register(tool.ConfigTool{Access: cfgAccess})
	_ = registry.Register(tool.MergePreflightTool{WorkingDir: workingDir, Access: gatesAccessAdapter{inner: cfgAccess}})

	startupAssets := LoadInteractiveStartupAssets(workingDir, autoMem)
	commandMgr := startupAssets.CommandManager
	commandMgr.SetExtraProviders(func() []*commands.Command {
		return BuildMCPSkillCommands(mcpMgr.SnapshotMCP())
	})

	th := NewTunnelHost()
	upgCfg := tunnel.DefaultUpgradeConfig()
	upgCfg.Enabled = !cfg.P2P.Disabled
	th.SetP2PEnabled(webrtc.HostPeerFactory(), upgCfg)

	*core = InteractiveRuntimeCore{
		Registry:            registry,
		MCPManager:          mcpMgr,
		PluginManager:       pluginMgr,
		GRPCPluginMgr:       grpcMgr,
		AutoMemory:          autoMem,
		ProjectAutoMem:      projectAutoMem,
		SaveMemoryTool:      saveMemoryTool,
		DeleteMemoryTool:    deleteMemoryTool,
		StartupAssets:       startupAssets,
		StartupNotices:      notices,
		CommandManager:      commandMgr,
		Tunnel:              th,
		configAccess:        cfgAccess,
		workingDir:          workingDir,
		sessionIndex:        sessionIndex,
		sessionIndexStarted: sessionIndexStarted,
		memReclaimStop:      memReclaimStop,
	}
	return core, nil
}

func (c *InteractiveRuntimeCore) SetConfigAgent(ag *agent.Agent) {
	c.configAgent = ag
	if c.configAccess != nil {
		c.configAccess.SetAgent(ag)
	}
	if ag != nil {

		c.samplingProvider = ag.Provider()
		// #5699: give following turns the deferred-answer state (pending
		// interactions + answered digests) from the shared MCP manager.
		if c.MCPManager != nil {
			ag.SetMCPInteractionStatus(c.MCPManager)
		}
	}
}

func (c *InteractiveRuntimeCore) SetConfigPath(path string) {
	c.configPath = path
}

func (c *InteractiveRuntimeCore) SetConfigUINotify(fn func()) {
	if c.configAccess != nil {
		c.configAccess.SetUINotify(fn)
	}
}

func (c *InteractiveRuntimeCore) StartBackgroundServices() {
	if c.MCPManager != nil {
		c.mcpCtx, c.mcpCancel = context.WithCancel(context.Background())
		c.MCPManager.StartBackground(c.mcpCtx)

		c.mcpHotReload = NewMCPHotReload(config.ConfigDir(), c.workingDir, c.MCPManager)
		c.mcpHotReload.Start(c.mcpCtx)
	}

	if c.CommandManager != nil {
		dirs := c.CommandManager.WatchedDirs()
		if len(dirs) > 0 {
			c.skillHotReload = NewSkillHotReload(c.CommandManager, dirs)
			c.skillHotReload.Start(c.mcpCtx)
		}
	}

	if c.configAccess != nil && c.configPath != "" {
		c.configHotReload = NewConfigHotReload(c.configPath, c.configAccess)
		c.configHotReload.Start(c.mcpCtx)
	}
}

// Close releases everything the core owns, then the agent's LLM record tape
// (the CLI front-ends' final teardown, F3 #6280 note 5), and then shuts the
// process-wide LSP sessions down. It is final: lsp.ShutdownAll is a one-shot,
// so a front-end that rebuilds the core in the same process (desktop InitAgent
// on /clear, session switch or workspace switch) must call ReleaseForRebuild
// instead.
func (c *InteractiveRuntimeCore) Close() {
	c.ReleaseForRebuild()
	c.releaseConfigAgentLLMTape()
	lsp.ShutdownAll()
}

// releaseConfigAgentLLMTape closes the record tape(s) ApplyProviderToAgent
// wrapped around the agent SetConfigAgent bound (GGCODE_LLM_TAPE=record:...):
// the current one and the ones earlier applies retired on the agent (F2 #6274
// note 3). Until this the only owner that released them was the desktop bridge
// (CloseLLMTape at ChatBridge.Close); the CLI front-ends that bind their
// agent to the core - pipe, TUI and daemon (SetConfigAgent callers: pipe.go,
// root.go, daemon.go) - defer this Close and never called CloseLLMTape, so in
// record mode the retired list grew by one provider with an open handle per
// switch for the life of the process (#6280 review note 5). The ACP
// front-end builds a core without SetConfigAgent (acp.go), so it has no
// configAgent and this release is a no-op there: one agent per session in its
// handler's loops plus the sub-agents, so a single slot does not fit, and its
// record tapes are released only by process exit (F4 #6286 note 2, documented
// in docs/guide/acp.md "Record Tapes" and pinned by internal/acp's
// zz_f4_n2_tape_lifetime_test.go). Close is the right
// owner: it is the front-end's final teardown, nothing runs on the agent after
// it, and ReleaseForRebuild has already stopped the MCP manager - the core's
// own consumer of the agent's provider (samplingProvider). A sub-agent still
// winding down at exit loses nothing but its last recorded entries:
// TapeProvider.Close is mutex-guarded and a later append returns early. Not
// in ReleaseForRebuild: the desktop rebuilds the core under a live agent
// there and keeps its bridge as the owner (idempotent on TapeProvider, so a
// double release is a no-op). Nil-safe for a core without an agent or an
// agent without a tape.
func (c *InteractiveRuntimeCore) releaseConfigAgentLLMTape() {
	CloseLLMTape(c.configAgent)
}

// ReleaseForRebuild stops the per-core background services - the MCP context
// (hot-reload watchers, connect/recovery loops), the MCP servers and gRPC
// plugins (processes included), the tunnel host, the session-index and
// memreclaim loops and every Closer tool in the registry - while leaving the
// process-global LSP sessions alone: they are keyed by workspace + server and
// shared with the next core, and lsp.ShutdownAll cannot be undone (every
// later LSP call would fail with "LSP sessions are shut down"). Safe to call
// more than once.
func (c *InteractiveRuntimeCore) ReleaseForRebuild() {
	if c.mcpCancel != nil {
		c.mcpCancel()
	}
	if c.MCPManager != nil {
		_ = c.MCPManager.Close()
	}
	if c.GRPCPluginMgr != nil {
		c.GRPCPluginMgr.Shutdown()
	}
	if c.Tunnel != nil {
		c.Tunnel.Close()
	}

	if c.Registry != nil {
		c.Registry.CloseAll()
	}

	if c.sessionIndex != nil {
		// Stop's Wait only covers goroutines Start has already spawned; wait
		// for the hand-off first, or a core released right after the build
		// would race Start's disk work against Stop / the nil write. The wait
		// is bounded (#6248 review item 1): a Start() stuck on disk work must
		// not block the rebuild path - after the bound the rebuild goes on.
		if c.sessionIndexStarted != nil && !waitForSessionIndexStart(c.sessionIndexStarted, sessionIndexStartWait) {
			debug.Log("sessionidx", "index Start did not return within %s; releasing the core anyway", sessionIndexStartWait)
		}
		c.sessionIndex.Stop()
		c.sessionIndex = nil
		c.sessionIndexStarted = nil
	}
	if c.memReclaimStop != nil {
		c.memReclaimStop()
		c.memReclaimStop = nil
	}
}

// sessionIndexStartWait bounds how long ReleaseForRebuild waits for the
// session-index hand-off (sessionIndexStarted). Start does a small amount of
// disk work (the self-index heap; seconds only on a cold network drive), so a
// wait that outlives this bound means Start is stuck - the rebuild path must
// stay live (#6248 review item 1), so the core is released anyway and the
// index manager is stopped like before (the -race window the hand-off closes
// reopens only in that stuck case).
const sessionIndexStartWait = 2 * time.Second

// waitForSessionIndexStart reports whether the sessionidxStart goroutine
// closed started before timeout elapsed.
func waitForSessionIndexStart(started <-chan struct{}, timeout time.Duration) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-started:
		return true
	case <-timer.C:
		return false
	}
}

func NewSkillTool(
	commandMgr *commands.Manager,
	mcpMgr *plugin.MCPManager,
	prov provider.Provider,
	registry *tool.Registry,
	agentFactory func(provider.Provider, interface{}, string, int) subagent.AgentRunner,
	workingDir string,
	onUsage func(provider.TokenUsage),
	onMetric func(metrics.MetricEvent),
	systemPromptBuilder func(task, agentType string) string,
) tool.SkillTool {
	return tool.SkillTool{
		Skills:              commandMgr,
		NameLister:          commandMgr,
		Runtime:             mcpMgr,
		Provider:            prov,
		Tools:               registry,
		AgentFactory:        agentFactory,
		WorkingDir:          workingDir,
		OnUsage:             onUsage,
		OnMetric:            onMetric,
		SystemPromptBuilder: systemPromptBuilder,
	}
}

func buildGRPCPluginConfigs(entries []config.PluginConfigEntry) []grpcplugin.GRPCPluginConfig {
	var out []grpcplugin.GRPCPluginConfig
	for _, e := range entries {
		if strings.ToLower(e.Type) != "grpc" {
			continue
		}
		if len(e.Command) == 0 {
			continue
		}
		out = append(out, grpcplugin.GRPCPluginConfig{
			Name:    e.Name,
			Command: e.Command,
			Env:     e.Env,
		})
	}
	return out
}
