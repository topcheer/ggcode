package agentruntime

import (
	"context"
	"path/filepath"
	"time"

	"github.com/topcheer/ggcode/internal/acpclient"
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/cron"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/intentions"
	"github.com/topcheer/ggcode/internal/memory"
	"github.com/topcheer/ggcode/internal/metrics"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/tool"
)

// User directive: default idle-maintenance window. Sleep-time compute (memory
// consolidation sweep + pre-compact check) waits for this many minutes of
// continuous inactivity before firing; overridable via idle.after_min.
const defaultIdleAfterMin = 360

func CronStorePaths(sessionID string) (sessionPath, legacyPath string) {
	base := filepath.Join(config.HomeDir(), ".ggcode")
	legacyPath = filepath.Join(base, "cron-jobs.json")
	if sessionID != "" {
		sessionPath = filepath.Join(base, "cron-jobs", sessionID+".json")
	}
	return
}

func NewSessionCronScheduler(sessionID, workingDir string, enqueue func(prompt string, queueIfBusy bool)) *cron.Scheduler {
	sessionPath, legacyPath := CronStorePaths(sessionID)
	scheduler := cron.NewScheduler(enqueue, sessionPath)

	if sessionPath != "" && workingDir != "" {
		cron.MigrateWorkspaceJobs(legacyPath, sessionPath, workingDir)
	}

	scheduler.Load()
	return scheduler
}

func ApplyIdleMaintenance(ag *agent.Agent, cfg config.IdleConfig) *agent.IdleMaintainer {
	if ag == nil || !cfg.Enabled {
		return nil
	}
	afterMin := cfg.AfterMin
	if afterMin <= 0 {
		// User directive: the old 10-minute floor fired sleep-time
		// compute after any coffee-break pause in long-lived sessions. 6
		// hours keeps it in the genuinely long-idle window; an explicit
		// after_min still overrides.
		afterMin = defaultIdleAfterMin
	}
	ratio := cfg.PrecompactRatio
	if ratio <= 0 {
		ratio = 0.6
	}
	m := agent.NewIdleMaintainer(time.Duration(afterMin)*time.Minute, ratio,
		func() float64 {
			cm := ag.ContextManager()
			if cm == nil {
				return 0
			}
			return cm.UsageRatio()
		},
		func() { ag.StartPreCompact() })
	ag.SetIdleMaintainer(m)
	m.Start()
	return m
}

func AttachIdleConsolidation(m *agent.IdleMaintainer, autoMem *memory.AutoMemory, workingDir string) {
	if m == nil || autoMem == nil {
		return
	}
	m.SetMaintenance(func() {
		report := autoMem.Consolidate(workingDir)
		if report.Scanned > 0 {
			debug.Log("memory", "idle re-consolidation: %s", report.String())
		}
	})
}

func RegisterCronTools(registry *tool.Registry, scheduler *cron.Scheduler) {
	if registry == nil || scheduler == nil {
		return
	}
	_ = registry.Register(tool.CronCreateTool{Scheduler: scheduler})
	_ = registry.Register(tool.CronDeleteTool{Scheduler: scheduler})
	_ = registry.Register(tool.CronListTool{Scheduler: scheduler})
	_ = registry.Register(tool.CronUpdateTool{Scheduler: scheduler})
	_ = registry.Register(tool.CronPauseTool{Scheduler: scheduler})
	_ = registry.Register(tool.CronResumeTool{Scheduler: scheduler})
	_ = registry.Register(tool.CronGetTool{Scheduler: scheduler})
}

// RegisterIntentionTools registers the prospective intention layer (#5260)
// tool. store may not be nil; engine may be nil (observe action degrades to
// an error result rather than panicking).
func RegisterIntentionTools(registry *tool.Registry, store *intentions.Store, engine *intentions.Engine) {
	if registry == nil || store == nil {
		return
	}
	_ = registry.Register(tool.IntentionTool{Store: store, Engine: engine})
}

func NewACPClientManager(
	workingDir string,
	policy permission.PermissionPolicy,
	approvalHandler func(context.Context, string, string) permission.Decision,
) *acpclient.ClientManager {
	mgr := acpclient.NewClientManager(workingDir, policy)
	if approvalHandler != nil {
		mgr.SetApprovalHandler(approvalHandler)
	}
	return mgr
}

func RegisterDelegateTool(
	registry *tool.Registry,
	mgr *acpclient.ClientManager,
	subMgrFn func() *subagent.Manager,
	workingDir string,
	workingDirFn func() string,
) {
	if registry == nil || mgr == nil || len(mgr.Available()) == 0 {
		return
	}
	_ = registry.Register(tool.DelegateTool{
		Manager:           mgr,
		SubAgentManagerFn: subMgrFn,
		WorkingDir:        workingDir,
		WorkingDirFn:      workingDirFn,
	})
}

func NewSubAgentManager(
	subCfg config.SubAgentConfig,
	registry *tool.Registry,
	prov provider.Provider,
	providerGetter func() provider.Provider,
	availableModels func() []string,
	workingDir string,
	onUsage func(provider.TokenUsage),
	onMetric func(metrics.MetricEvent),
	agentFactory func(provider.Provider, interface{}, string, int) subagent.AgentRunner,
	systemPromptBuilder func(task, agentType string) string,
) *subagent.Manager {
	mgr := subagent.NewManager(subCfg)
	if registry == nil || prov == nil || agentFactory == nil {
		return mgr
	}
	spawnTool := tool.SpawnAgentTool{
		Manager:             mgr,
		Provider:            prov,
		ProviderGetter:      providerGetter,
		AvailableModels:     availableModels,
		Tools:               registry,
		AgentFactory:        agentFactory,
		WorkingDir:          workingDir,
		OnUsage:             onUsage,
		OnMetric:            onMetric,
		SystemPromptBuilder: systemPromptBuilder,

		TrajBackflow: agent.TrajBackflowFromWorktree,
	}
	_ = registry.Register(spawnTool)

	// Single-shot context-isolated LLM calls (translate/polish/SVG/...) share
	// the same provider wiring as spawn but bypass the agent loop entirely.
	_ = registry.Register(tool.LLMCallTool{
		Provider:        prov,
		ProviderGetter:  providerGetter,
		AvailableModels: availableModels,
		WorkingDir:      workingDir,
	})

	// The bounded GUI planner loop (M4 of docs/design/screen-control-go.md)
	// plans with the same provider and acts through desktop_control.
	_ = registry.Register(tool.ScreenAgentTool{
		Provider:       prov,
		ProviderGetter: providerGetter,
		WorkingDir:     workingDir,
	})

	_ = registry.Register(tool.BestOfNTool{
		Manager:         mgr,
		Run:             BestOfNRunnerFor(spawnTool, mgr),
		AvailableModels: availableModels,
	})

	_ = registry.Register(tool.WorkflowRunTool{
		Manager: mgr,
		Run:     WorkflowRunnerFor(spawnTool, mgr),
	})
	cascadeHints := tool.NewCascadeHintTracker()
	parentModel := tool.ParentModelFromProviderGetter(providerGetter)
	_ = registry.Register(tool.WaitAgentTool{
		Manager:      mgr,
		ParentModel:  parentModel,
		CascadeHints: cascadeHints,
	})
	_ = registry.Register(tool.SubagentContextTool{Manager: mgr})
	_ = registry.Register(tool.ListAgentsTool{
		Manager:      mgr,
		ParentModel:  parentModel,
		CascadeHints: cascadeHints,
	})

	tmplStore := subagent.NewTemplateStore(workingDir)
	_ = registry.Register(tool.CreateNamedAgentTool{Store: tmplStore})
	_ = registry.Register(tool.DeleteNamedAgentTool{Store: tmplStore})
	_ = registry.Register(tool.ListNamedAgentTool{Store: tmplStore})
	_ = registry.Register(tool.UseNamedAgentTool{
		Store:               tmplStore,
		Manager:             mgr,
		Provider:            prov,
		ProviderGetter:      providerGetter,
		AvailableModels:     availableModels,
		Tools:               registry,
		AgentFactory:        agentFactory,
		WorkingDir:          workingDir,
		OnUsage:             onUsage,
		OnMetric:            onMetric,
		SystemPromptBuilder: systemPromptBuilder,
	})
	return mgr
}

func NewSwarmManager(
	cfg config.SwarmConfig,
	sessionID string,
	prov provider.Provider,
	registry *tool.Registry,
	onUsage func(provider.TokenUsage),
	factory func(provider.Provider, interface{}, string, int) swarm.AgentRunner,
	toolBuilder func([]string) interface{},
) *swarm.Manager {
	mgr := swarm.NewManager(cfg, sessionID, prov, factory, toolBuilder)
	// Persistent teams (#5829): enable teammate session journals.
	mgr.JournalsEnabled = true
	if onUsage != nil {
		mgr.SetUsageHandler(onUsage)
	}
	// #5867 invariant: a session without a confirmed id cannot have teams.
	// Desktop chain: skip board tools entirely until an id exists. The TUI
	// chain registers via SetSwarmManager pre-confirm, so its guard lives
	// in tool layer (TeamCreate rejects with IsError until confirmed).
	if sessionID != "" && registry != nil {
		_ = registry.Register(tool.TeamCreateTool{Manager: mgr})
		_ = registry.Register(tool.TeamDeleteTool{Manager: mgr})
		_ = registry.Register(tool.TeamRestoreTool{Manager: mgr})
		_ = registry.Register(tool.TeamListTool{Manager: mgr})
		_ = registry.Register(tool.TeammateSpawnTool{Manager: mgr})
		_ = registry.Register(tool.TeammateListTool{Manager: mgr})
		_ = registry.Register(tool.TeammateShutdownTool{Manager: mgr})
		_ = registry.Register(tool.TeammateResultsTool{Manager: mgr})
		_ = registry.Register(tool.SwarmTaskCreateTool{Manager: mgr})
		_ = registry.Register(tool.SwarmTaskListTool{Manager: mgr})
		_ = registry.Register(tool.SwarmTaskClaimTool{Manager: mgr})
		_ = registry.Register(tool.SwarmTaskCompleteTool{Manager: mgr})
		_ = registry.Register(tool.TeamReviewDigestTool{Manager: mgr})
		_ = registry.Register(tool.TeamReviewDecideTool{Manager: mgr})
		// Session-scoped worker->leader report channel (session id is
		// confirmed at construction here; freeze it into the tools).
		inbox := tool.NewLeaderInboxStore()
		_ = registry.Register(tool.ReportToLeaderTool{Inbox: inbox, SessionID: func() string { return sessionID }})
		_ = registry.Register(tool.LeaderInboxTool{Inbox: inbox, SessionID: func() string { return sessionID }})
	}
	return mgr
}
