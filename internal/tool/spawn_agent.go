package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/topcheer/ggcode/internal/metrics"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/util"
)

var subAgentBlockedTools = []string{
	"ask_user",

	"compact_context",
	"set_goal",
	"remember_refusal",
	"forget_refusal",
	"spawn_agent",
	"best_of_n",

	"workflow_run",
	"wait_agent",
	"list_agents",
	"cancel_agent",
	"teammate_spawn",
	"teammate_shutdown",
	"team_create",
	"team_delete",

	"swarm_task_create",
	"swarm_task_claim",
	"swarm_task_complete",
	"swarm_task_list",
	"teammate_results",
	"teammate_list",
	"leader_inbox",
	"send_message",
	"lanchat",
	"a2a_remote",
	"a2a_send_task",
}

// SubAgentBlockedTool is implemented by tools that must never reach a
// sub-agent's tool set - they act on the orchestrating session itself
// (asking the user, spawning, team boards, chat). subAgentBlockedNames adds
// every registered tool carrying the marker to the static list above, so a
// new tool of that kind is denied to sub-agents from the day it is
// registered, not from the day someone remembers to extend the list.
type SubAgentBlockedTool interface {
	SubAgentBlocked() bool
}

// subAgentBlockedNames lists the tools a sub-agent must not get: the static
// subAgentBlockedTools plus every tool visible in reg that is marked
// SubAgentBlockedTool, each name once.
func subAgentBlockedNames(reg *Registry) []string {
	seen := make(map[string]bool, len(subAgentBlockedTools))
	names := make([]string, 0, len(subAgentBlockedTools))
	for _, name := range subAgentBlockedTools {
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	if reg == nil {
		return names
	}
	for _, tl := range reg.List() {
		if b, ok := tl.(SubAgentBlockedTool); ok && b.SubAgentBlocked() && !seen[tl.Name()] {
			seen[tl.Name()] = true
			names = append(names, tl.Name())
		}
	}
	return names
}

// blockSubAgentTools removes from a private clone (Clone never affects the
// parent) every tool a sub-agent must not have.
func blockSubAgentTools(cloned *Registry) {
	for _, name := range subAgentBlockedNames(cloned) {
		cloned.Unregister(name)
	}
}

// A spawn has NO default turn/call budget: without max_tool_calls the run is
// unbounded and ends when the model finishes or the caller cancels. The
// former conservative default (60 turns / 60 calls, #5013) stopped productive
// runs mid-work; pass max_tool_calls explicitly when a bound is wanted.
//
// normalizeMaxToolCalls maps an omitted or negative budget to 0 (unbounded).
func normalizeMaxToolCalls(n int) (effective int) {
	if n > 0 {
		return n
	}
	return 0
}

type SpawnAgentTool struct {
	Manager             *subagent.Manager
	Provider            provider.Provider
	ProviderGetter      func() provider.Provider
	AvailableModels     func() []string
	Tools               *Registry
	AgentFactory        subagent.AgentFactory
	WorkingDir          string
	OnUsage             func(provider.TokenUsage)
	OnMetric            func(metrics.MetricEvent)
	SystemPromptBuilder func(task, agentType string) string
	TrajBackflow        func(mainWorkingDir, worktreePath string)
}

func (t SpawnAgentTool) currentProvider() provider.Provider {
	if t.ProviderGetter != nil {
		return t.ProviderGetter()
	}
	return t.Provider
}

func (t SpawnAgentTool) Name() string { return "spawn_agent" }

func (t SpawnAgentTool) Description() string {
	return "Spawn a one-shot sub-agent run to work on an independent task. Put the full task and needed context in the initial request; do not assume the run will accept later work via send_message. Returns an agent_id. Use wait_agent or list_agents to poll status and retrieve the eventual result. At most 16 sub-agents may run concurrently (config: subagents.max_concurrent); spawns beyond the limit are rejected until earlier runs complete. A separate lifetime budget (config: subagents.max_total, default unlimited) bounds the TOTAL number of spawns per session and is not released when agents finish - once exhausted, no new sub-agents can be spawned. Delegation trade-off: a sub-agent re-reads context from scratch (context-copy token cost) and adds wall-clock latency, so do small in-scope work yourself; BUT delegation keeps that work's context OUT of yours - for a complex independent task (research, exploration, multi-file reads, or a NEW task unrelated to your current main thread), prefer spawn_agent to protect your main context."
}

func (t SpawnAgentTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"task": {
			"type": "string",
			"description": "The complete task description for the one-shot sub-agent run. Structure it as a task contract: objective, input boundaries (files/scope), constraints, acceptance criteria (verifiable Done checks), and the evidence to return (test results / diff summary). Include all context the sub-agent will need."
		},
		"tools": {
			"type": "array",
			"items": {
				"type": "string"
			},
			"description": "Optional list of tool names the sub-agent can use (defaults to all parent tools except sub-agent tools)"
		},
		"context": {
			"type": "string",
			"description": "Optional additional context prepended to the sub-agent's initial task. Prefer including context here rather than trying to send follow-up work later."
		},
		"model": {
			"type": "string",
			"description": "Optional model name for the sub-agent. Must be one of the models listed in 'Sub-agent models' in the system prompt Environment section. Choose a cheaper/faster model for simple tasks, a stronger model for complex reasoning."
		},
		"subagent_type": {
			"type": "string",
			"description": "Optional type of specialized agent (e.g., 'Explore', 'Plan')"
		},
		"mode": {
			"type": "string",
			"enum": ["default", "research"],
			"description": "Optional calibration of the same-file reread circuit breaker for read-heavy runs. 'research': the per-file reread threshold is raised from 3 to 12, the run receives a warning it can heed at that point, and only continued re-reading (24+) terminates it - use it for read-only research/verification tasks where re-opening a file across iterations is legitimate. 'default': strict breaker (terminate after 3 re-reads of the same lines with no intervening edit - same path AND an overlapping offset/limit window; paging through a large file with successive offsets is forward progress and never counts) regardless of toolset. If omitted, the calibration is chosen automatically: runs whose toolset contains no edit tool get 'research', all others get 'default'. The 'Explore' subagent_type implies 'research'."
		},
		"isolation": {
			"type": "string",
			"enum": ["none", "worktree"],
			"description": "Optional filesystem isolation for the run. 'worktree' creates a fresh git worktree from HEAD under .ggcode/worktrees/ and runs the sub-agent there, so its file edits never collide with the parent's working tree. The worktree path is returned in the spawn result and on wait_agent snapshots; the worktree and its branch are kept after the run for inspection or merging. Default: none (inherit the parent's working directory)."
		},
		"description": {
			"type": "string",
			"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
		},
		"max_tool_calls": {
			"type": "integer",
			"description": "Optional hard budget for the sub-agent run, enforced on BOTH axes: N LLM turns AND N actual tool calls (parallel tool batching cannot smuggle extra calls under one turn). The run stops with its partial result when either budget is reached. If omitted (or <= 0) the run is unbounded: it ends when the task is complete or the caller cancels. Only set it when a bound is genuinely wanted."
		}
	},
	"required": [
		"task",
		"description"
	]
}`)
}

func (t SpawnAgentTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	if t.Manager == nil {
		return Result{IsError: true, Content: "spawn_agent: sub-agent manager not available"}, nil
	}
	var args struct {
		Task         string   `json:"task"`
		Tools        []string `json:"tools"`
		Context      string   `json:"context"`
		Model        string   `json:"model"`
		SubagentType string   `json:"subagent_type"`
		Mode         string   `json:"mode"`
		Isolation    string   `json:"isolation"`
		Description  string   `json:"description"`
		MaxToolCalls int      `json:"max_tool_calls"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}

	if args.Task == "" {
		return Result{IsError: true, Content: "task is required"}, nil
	}

	// #5737: resolve the reread-breaker calibration. mode is the explicit
	// signal; the Explore subagent type is read-only by charter (its output
	// contract is listing code regions), so it implies the research
	// calibration. An omitted mode keeps RereadPolicyAuto, which picks the
	// calibration from the effective toolset inside the runner.
	rereadPolicy := subagent.RereadPolicyAuto
	switch strings.TrimSpace(args.Mode) {
	case "":
	case "default":
		rereadPolicy = subagent.RereadPolicyDefault
	case "research":
		rereadPolicy = subagent.RereadPolicyResearch
	default:
		return Result{IsError: true, Content: fmt.Sprintf("invalid mode %q: supported values are \"default\" (strict same-file reread breaker) and \"research\" (raised threshold, warn before terminate)", args.Mode)}, nil
	}
	if rereadPolicy == subagent.RereadPolicyAuto && strings.EqualFold(strings.TrimSpace(args.SubagentType), "Explore") {
		rereadPolicy = subagent.RereadPolicyResearch
	}

	isolation := strings.TrimSpace(args.Isolation)
	if isolation != "" && isolation != "none" && isolation != "worktree" {
		return Result{IsError: true, Content: fmt.Sprintf("invalid isolation %q: supported values are \"none\" (inherit the parent working directory) and \"worktree\" (run in a fresh git worktree from HEAD)", isolation)}, nil
	}

	if len(args.Tools) > 0 && t.Tools != nil {
		var unknown []string
		for _, name := range args.Tools {
			if _, ok := t.Tools.Get(name); !ok {
				unknown = append(unknown, name)
			}
		}
		if len(unknown) > 0 {
			return Result{IsError: true, Content: fmt.Sprintf("unknown tool(s) requested: %s. Use the tool registry to find valid tool names.", strings.Join(unknown, ", "))}, nil
		}
	}

	if model := strings.TrimSpace(args.Model); model != "" && t.AvailableModels != nil {
		available := t.AvailableModels()
		if len(available) > 0 {
			found := false
			for _, m := range available {
				if m == model {
					found = true
					break
				}
			}
			if !found {
				return Result{IsError: true, Content: fmt.Sprintf(
					"model %q is not available on the current endpoint. Available models: %s",
					model, strings.Join(available, ", "))}, nil
			}
		}
	}

	name := strings.TrimSpace(args.Description)
	if name == "" {
		name = "sub-agent"
	}

	displayTask := args.Task
	if args.Context != "" {
		args.Task = args.Context + "\n\n" + args.Task
	}

	args.Task += readBackNudge(args.Task)

	maxToolCalls := normalizeMaxToolCalls(args.MaxToolCalls)

	id, worktreePath, err := t.Launch(ctx, LaunchOptions{
		Name:         name,
		Task:         args.Task,
		DisplayTask:  displayTask,
		Tools:        args.Tools,
		Model:        args.Model,
		AgentType:    args.SubagentType,
		Isolation:    isolation,
		MaxToolCalls: maxToolCalls,
		RereadPolicy: rereadPolicy,
	})
	if err != nil {
		var isoErr isolationWorktreeError
		if errors.As(err, &isoErr) {
			return Result{IsError: true, Content: fmt.Sprintf("%v. Fix the git state or retry with isolation=none.", err)}, nil
		}
		return Result{IsError: true, Content: err.Error()}, nil
	}

	budgetLine := "Budget: unbounded (no max_tool_calls) - the run ends when the task is complete or it is cancelled."
	if maxToolCalls > 0 {
		budgetLine = fmt.Sprintf("Budget: %d LLM turns AND %d tool calls, whichever is hit first (explicit max_tool_calls). The run stops with its partial result when either budget is reached.", maxToolCalls, maxToolCalls)
	}
	content := fmt.Sprintf("Sub-agent spawned with ID: %s\nIt runs asynchronously - before waiting, continue with work that does not depend on this result; harvest it later via wait_agent or list_agents.\n%s", id, budgetLine)
	if worktreePath != "" {
		content += fmt.Sprintf("\nIsolated in git worktree: %s (branch: %s). Its edits stay off the parent working tree; inspect or merge from that path after the run completes.", worktreePath, filepath.Base(worktreePath))
	}
	if rereadPolicy == subagent.RereadPolicyResearch {
		warnAt, tripAt := subagent.ResearchRereadLimits()
		content += fmt.Sprintf("\nReread breaker: research calibration - warns at %d same-file reads, terminates at %d with no intervening edit (default strict breaker trips at %d).", warnAt, tripAt, 3)
	}
	return Result{Content: content}, nil
}

type LaunchOptions struct {
	Name        string
	Task        string
	DisplayTask string
	Tools       []string
	Model       string
	AgentType   string
	Isolation   string
	// RereadPolicy calibrates the #5013 same-file reread breaker (#5737):
	// research grants read-heavy runs a raised threshold plus a warning
	// before termination; default forces the strict breaker; auto resolves
	// from the effective toolset inside the runner (read-only => research).
	RereadPolicy subagent.RereadPolicy
	// MaxToolCalls is an optional hard budget for the sub-agent's agent loop
	// (max iterations, each iteration being one LLM turn that may issue tool
	// calls) AND its actual tool calls. 0 (default) = unbounded; N > 0 stops
	// the run after N turns / N calls with the partial result (#5013).
	MaxToolCalls int
}

// isolationWorktreeError marks a Launch failure caused by isolation worktree
// creation. The tool appends the git-state remedy only for this class: spawn
// rejections and duplicate guards already carry their own actionable message.
type isolationWorktreeError struct{ err error }

func (e isolationWorktreeError) Error() string {
	return "isolation worktree creation failed: " + e.err.Error()
}

func (e isolationWorktreeError) Unwrap() error { return e.err }

func (t SpawnAgentTool) Launch(ctx context.Context, opts LaunchOptions) (string, string, error) {
	// Negative values mean the same as omitted: unbounded.
	opts.MaxToolCalls = normalizeMaxToolCalls(opts.MaxToolCalls)

	// Duplicate guard: an exact (task, description) pair that is already
	// pending/running means the same work is in flight. Reject with the
	// existing ID before Spawn so a repeated call neither starts a second
	// parallel run nor burns a lifetime-budget slot. Terminal agents never
	// match, so a finished task can be spawned again.
	if err := activeDuplicateError(t.Manager, opts.Task, opts.Name); err != nil {
		return "", "", err
	}

	id := t.Manager.Spawn(opts.Name, opts.Task, opts.DisplayTask, opts.Tools, ctx)

	// A synthetic ID means the manager rejected this spawn (concurrency
	// limit, lifetime budget, or shutdown). Surface the manager's reason as
	// an error and return BEFORE the model bookkeeping, the isolation
	// worktree and the runner goroutine: a rejected spawn must not report
	// success, burn a worktree/branch, or leave a blocked goroutine behind.
	if err := syntheticSpawnError(t.Manager, id); err != nil {
		return id, "", err
	}

	displayModel := opts.Model
	if displayModel == "" {
		if prov := t.currentProvider(); prov != nil {
			if mp, ok := prov.(provider.ModelNameProvider); ok {
				displayModel = mp.ModelName()
			}
		}
	}
	if displayModel != "" {
		if sa, ok := t.Manager.Get(id); ok && sa != nil {

			sa.SetModel(displayModel)
		}
	}

	worktreePath, err := t.setupIsolationWorktree(ctx, opts.Isolation, id)
	if err != nil {
		return id, "", isolationWorktreeError{err: err}
	}

	var allToolInfo []subagent.ToolInfo
	if t.Tools != nil {
		for _, ti := range t.Tools.List() {
			allToolInfo = append(allToolInfo, ti)
		}
	}

	tools := t.Tools
	runCtx := t.Manager.RootContext()
	model := strings.TrimSpace(opts.Model)

	runWorkDir := t.WorkingDir
	if worktreePath != "" {
		runWorkDir = worktreePath
	}

	// Isolated runs auto-commit their dirty worktree when the run ends, so
	// merge_worktree can deliver the branch; the runner logs a failure and
	// keeps the run result unchanged.
	var onWorktreeComplete func(ctx context.Context, agentID, worktreePath, task string) error
	if worktreePath != "" {
		onWorktreeComplete = autoCommitAgentWorktree
	}

	prov := t.currentProvider()
	safego.Go("tool.spawnAgent.subagent", func() {

		if worktreePath != "" && t.TrajBackflow != nil {
			backflow := t.TrajBackflow
			mainWD := t.WorkingDir
			defer func() { backflow(mainWD, worktreePath) }()
		}
		subagent.Run(runCtx, subagent.RunnerConfig{
			RefusalRules:        refusalRuleStateOf(ctx),
			Provider:            prov,
			AllTools:            allToolInfo,
			Task:                opts.Task,
			AllowedTools:        opts.Tools,
			Manager:             t.Manager,
			SubAgentID:          id,
			RootSessionID:       util.SessionIDFromContext(ctx),
			AgentFactory:        t.AgentFactory,
			Model:               model,
			AgentType:           opts.AgentType,
			MaxToolCalls:        opts.MaxToolCalls,
			RereadPolicy:        opts.RereadPolicy,
			WorkingDir:          runWorkDir,
			WorktreePath:        worktreePath,
			OnWorktreeComplete:  onWorktreeComplete,
			OnUsage:             t.OnUsage,
			OnMetric:            t.OnMetric,
			SystemPromptBuilder: t.SystemPromptBuilder,
			BuildToolSet: func(allowedTools []string, _ []subagent.ToolInfo) interface{} {

				cloned := tools.Clone()
				blockSubAgentTools(cloned)
				if len(allowedTools) > 0 {
					all := cloned.ToolNames()
					for _, name := range all {
						if !sliceContains(allowedTools, name) {
							cloned.Unregister(name)
						}
					}
				}
				return cloned
			},
		})
	})
	return id, worktreePath, nil
}

func (t SpawnAgentTool) setupIsolationWorktree(ctx context.Context, isolation, id string) (string, error) {
	if isolation != "worktree" {
		return "", nil
	}

	if subagent.IsSyntheticID(id) {
		return "", nil
	}
	wtPath, _, err := createAgentWorktree(ctx, t.WorkingDir, id)
	if err != nil {
		t.Manager.Cancel(id)
		return "", fmt.Errorf("sub-agent %s cancelled: %w", id, err)
	}
	t.Manager.SetWorktree(id, wtPath)
	return wtPath, nil
}

func (t SpawnAgentTool) Clone() Tool {
	return SpawnAgentTool{
		Manager:             t.Manager,
		Provider:            t.Provider,
		ProviderGetter:      t.ProviderGetter,
		AvailableModels:     t.AvailableModels,
		Tools:               t.Tools,
		AgentFactory:        t.AgentFactory,
		WorkingDir:          t.WorkingDir,
		OnUsage:             t.OnUsage,
		OnMetric:            t.OnMetric,
		SystemPromptBuilder: t.SystemPromptBuilder,
		TrajBackflow:        t.TrajBackflow,
	}
}

func sliceContains(slice []string, s string) bool {
	for _, v := range slice {
		if v == s {
			return true
		}
	}
	return false
}
