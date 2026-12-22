package subagent

import (
	"context"
	"fmt"
	"github.com/topcheer/ggcode/internal/session"
	"os"
	"path/filepath"
	runtimedebug "runtime/debug"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/metrics"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/util"
)

const subagentRedactedReasoningPlaceholder = "Reasoning hidden by model."

// subagentEarlyCompactRatio is the proactive pre-compact trigger for
// sub-agent runs (#5002 gap 2): fire background compaction at ~70% of the
// context window instead of waiting for the ~90% reactive threshold.
const subagentEarlyCompactRatio = 0.70

// worktreeCompleteTimeout bounds the OnWorktreeComplete hook. The hook runs
// detached from the run context (a cancelled or timed-out run must still
// deliver its edits), so it carries its own deadline instead of inheriting
// a context that is already dead.
const worktreeCompleteTimeout = 2 * time.Minute

type ToolInfo interface {
	Name() string
}

type AgentFactory func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) AgentRunner

type AgentRunner interface {
	RunStream(ctx context.Context, prompt string, onEvent func(provider.StreamEvent), origin ...string) error
}

type usageHandlerSetter interface {
	SetUsageHandler(func(provider.TokenUsage))
}

type RunnerConfig struct {
	Provider     provider.Provider
	AllTools     []ToolInfo
	Task         string
	AllowedTools []string
	Manager      *Manager
	SubAgentID   string

	// RootSessionID is the session that spawned this run (the parent agent's
	// session id). It is stamped on the run context so per-session resources
	// - the browser profile - are shared with the parent instead of created
	// per spawn; empty leaves the context as is.
	RootSessionID string
	AgentFactory  AgentFactory
	BuildToolSet  func(allowedTools []string, allTools []ToolInfo) interface{}
	Model         string
	AgentType     string
	WorkingDir    string

	// RereadPolicy calibrates the #5013 same-file reread breaker for this
	// run (#5737). Zero value (RereadPolicyAuto) keeps the strict #5013
	// trip-after-3 behavior for every run that can edit files and grants
	// the research calibration (higher threshold, warn before terminate)
	// to structurally read-only runs; RereadPolicyDefault forces strict,
	// RereadPolicyResearch forces the research calibration.
	RereadPolicy RereadPolicy

	// MaxToolCalls bounds the sub-agent run on BOTH axes (#5013): it is
	// passed to the AgentFactory maxTurns parameter (LLM-turn cap, each
	// turn may issue several tool calls) AND, when N>0, wired through the
	// agent's SetToolCallBudget so the exec layer hard-stops after N
	// actual tool invocations (parallel batching can no longer smuggle
	// many calls under one turn - sa-18: 248 calls under a 12-call task
	// budget). 0 = unbounded (no default budget).
	MaxToolCalls        int
	OnStreamText        func(agentID, text string)
	OnUsage             func(provider.TokenUsage)
	OnMetric            func(metrics.MetricEvent)
	SystemPromptBuilder func(task, agentType string) string

	// RefusalRules yields the refusal rules of the session that delegated
	// this work, for the gate of the agent that runs it; nil for none.
	RefusalRules func() (rules []session.RefusalRule, protectedFiles []string)

	// WorktreePath is the isolated worktree this run writes to ("" when the
	// run shares the parent tree). It is passed through to
	// OnWorktreeComplete; the runner never derives it from the manager.
	WorktreePath string

	// OnWorktreeComplete runs once the run is over (success, failure or
	// cancellation) and before the run is reported complete, so delivery
	// work - committing a dirty isolation worktree - is visible to a
	// wait_agent that observes the terminal status. The hook is best-effort:
	// an error is logged (and surfaced as the run's worktree note) but never
	// changes the run result. nil disables it.
	OnWorktreeComplete func(ctx context.Context, agentID, worktreePath, task string) error
}

func Run(ctx context.Context, cfg RunnerConfig) {

	// completeWorktree delivers an isolation worktree before the run is
	// reported complete: a dirty tree is auto-committed so merge_worktree
	// has a branch commit to merge. It runs on every exit path (success,
	// failure, cancellation, panic) with a detached bounded context, and it
	// never changes the run result - a delivery failure is logged and
	// exposed through the run's worktree note instead.
	completeWorktree := func() {
		if cfg.OnWorktreeComplete == nil || cfg.WorktreePath == "" {
			return
		}
		hookCtx, cancel := context.WithTimeout(context.Background(), worktreeCompleteTimeout)
		defer cancel()
		if err := cfg.OnWorktreeComplete(hookCtx, cfg.SubAgentID, cfg.WorktreePath, cfg.Task); err != nil {
			debug.Log("subagent", "Run: worktree delivery failed id=%s path=%s error=%v", cfg.SubAgentID, cfg.WorktreePath, err)
			if cfg.Manager != nil {
				cfg.Manager.SetWorktreeNote(cfg.SubAgentID, "auto-commit failed: "+err.Error())
			}
			return
		}
		debug.Log("subagent", "Run: worktree delivery finished id=%s path=%s", cfg.SubAgentID, cfg.WorktreePath)
	}

	// Queued behind max_concurrent: tell the pending watchdog this run is
	// waiting for a slot rather than never having been started.
	cfg.Manager.MarkSlotWaiting(cfg.SubAgentID, true)
	if err := cfg.Manager.acquireSlot(ctx, cfg.SubAgentID); err != nil {
		cfg.Manager.MarkSlotWaiting(cfg.SubAgentID, false)
		completeWorktree()
		cfg.Manager.Complete(cfg.SubAgentID, "", fmt.Errorf("failed to acquire slot: %w", err))
		return
	}
	cfg.Manager.MarkSlotWaiting(cfg.SubAgentID, false)
	defer cfg.Manager.releaseSlot(cfg.SubAgentID)

	defer func() {
		if r := recover(); r != nil {
			debug.Log("subagent", "panic recovered subagent=%s error=%v stack=%s", cfg.SubAgentID, r, string(runtimedebug.Stack()))
			completeWorktree()
			cfg.Manager.Complete(cfg.SubAgentID, "", fmt.Errorf("sub-agent panic: %v", r))
		}
	}()

	timeout := cfg.Manager.Timeout()
	subCtx, cancel := context.WithTimeout(ctx, timeout)

	subCtx = util.WithActor(subCtx, cfg.SubAgentID)
	subCtx = util.EnsureSessionID(subCtx, cfg.RootSessionID)
	defer cancel()
	if !cfg.Manager.SetCancel(cfg.SubAgentID, cancel) {

		completeWorktree()
		cfg.Manager.Complete(cfg.SubAgentID, "", context.Canceled)
		return
	}

	sa, _ := cfg.Manager.Get(cfg.SubAgentID)
	if sa != nil {
		sa.setStatus(StatusRunning)
		sa.setActivity("thinking", "", "")
		sa.setStartedAt(time.Now())

		if cfg.Model != "" {
			sa.SetModel(cfg.Model)
		}

		sa.mu.Lock()
		sa.goroutineStarted = true
		sa.mu.Unlock()
		// From here until RunStream returns the run is either building its
		// tool set, waiting on the model (which may think silently for
		// minutes), sleeping in a rate-limit backoff or executing a tool -
		// none of which is inactivity. The inactivity watchdog leaves such a
		// run alone; a truly stuck run is bounded by the run timeout.
		sa.setBusy(true)
		defer sa.setBusy(false)
		debug.Log("cancel", "Run: goroutine started id=%s", cfg.SubAgentID)
	}

	var toolSet interface{}
	if cfg.BuildToolSet != nil {
		toolSet = cfg.BuildToolSet(cfg.AllowedTools, cfg.AllTools)
	}

	var systemPrompt string
	if cfg.SystemPromptBuilder != nil {
		systemPrompt = cfg.SystemPromptBuilder(cfg.Task, cfg.AgentType)
	} else {
		rolePrefix := "You are a sub-agent."
		if cfg.AgentType != "" {
			rolePrefix = fmt.Sprintf("You are a %s sub-agent.", cfg.AgentType)
		}
		systemPrompt = fmt.Sprintf(
			"%s Complete the following task independently:\n%s\n\nProvide a concise result. Do not spawn further agents.",
			rolePrefix,
			cfg.Task,
		)
		if cfg.WorkingDir != "" {
			systemPrompt += fmt.Sprintf("\n\nWorking directory: %s", cfg.WorkingDir)
		}
	}
	if cfg.AgentFactory == nil {
		completeWorktree()
		cfg.Manager.Complete(cfg.SubAgentID, "", fmt.Errorf("AgentFactory not configured"))
		return
	}

	runProv := cfg.Provider
	if cfg.Model != "" {
		runProv = provider.CloneProviderWithModel(cfg.Provider, cfg.Model)
		debug.Log("subagent", "Run: model override id=%s model=%s", cfg.SubAgentID, cfg.Model)
	}
	subAgent := cfg.AgentFactory(runProv, toolSet, systemPrompt, cfg.MaxToolCalls)

	// the refusal rules of the session that delegated the work bind the
	// agent that runs it (a read-only copy: it can neither add nor lift one)
	if cfg.RefusalRules != nil {
		if rules, files := cfg.RefusalRules(); len(rules) > 0 || len(files) > 0 {
			if inh, ok := subAgent.(interface {
				InheritRefusalRuleList([]session.RefusalRule, []string)
			}); ok {
				inh.InheritRefusalRuleList(rules, files)
			}
		}
	}

	// #5013 call-semantics: max_tool_calls must bound actual tool
	// invocations, not just LLM turns (parallel batching lets one turn
	// issue many calls - the sa-18 shape: 248 calls under a 12-call task
	// budget). The exec-layer per-call counter and its hard-stop chain
	// already exist in the agent loop (record()/check()); wiring the same
	// number through SetToolCallBudget makes the parameter name true. N>0
	// is a dual gate (N turns AND N calls); 0 keeps the historical
	// turn-derived default budget.
	if cfg.MaxToolCalls > 0 {
		if ba, ok := subAgent.(interface{ SetToolCallBudget(int) }); ok {
			ba.SetToolCallBudget(cfg.MaxToolCalls)
		}
	}

	// #5002 gap 2: sub-agent sessions are single long tasks with no user-turn
	// pacing, so token usage grows monotonically. Enable an early pre-compact
	// trigger at 70% of the (metadata-derived) window so the proactive path
	// fires well before the reactive overflow recovery. The window itself is
	// already derived from provider model metadata in agent.NewAgent (#5002
	// gap 1); 128000 remains the fallback for metadata-less providers.
	if ec, ok := subAgent.(interface{ SetEarlyCompactRatio(float64) }); ok {
		ec.SetEarlyCompactRatio(subagentEarlyCompactRatio)
	} else if cm, ok := subAgent.(interface {
		ContextManager() interface {
			SetEarlyCompactRatio(float64)
		}
	}); ok && cm.ContextManager() != nil {
		cm.ContextManager().SetEarlyCompactRatio(subagentEarlyCompactRatio)
	}

	if cfg.WorkingDir != "" {
		if wd, ok := subAgent.(interface{ SetWorkingDir(string) }); ok {
			wd.SetWorkingDir(cfg.WorkingDir)
		}
	}

	if cfg.SubAgentID != "" {
		if sid, ok := subAgent.(interface{ SetSessionID(string) }); ok {
			sid.SetSessionID(cfg.SubAgentID)
		}
	}

	// send_message consumption: bind this run's mailbox into the agent
	// loop so send_message deliveries drain (non-blocking, select/default)
	// at the next iteration boundary and surface as user-role input
	// instead of dead letters. Symmetric with injectSubagentCompletions,
	// which carries sub-agent results back the other way.
	if cfg.Manager != nil {
		if mf, ok := subAgent.(interface {
			SetMailboxFeed(func() []AgentMessage)
		}); ok {
			mgr, id := cfg.Manager, cfg.SubAgentID
			mf.SetMailboxFeed(func() []AgentMessage {
				return mgr.DrainMailbox(id)
			})
		}
	}
	// Usage reaches two consumers: the host callback (session ledger) and the
	// manager's per-run counters (list_agents model/token observability,
	// workstream 5a). The counters are accumulated even when the host passed
	// no callback, so a run is observable regardless of its spawn path.
	onUsage := cfg.OnUsage
	if cfg.Manager != nil && cfg.SubAgentID != "" {
		mgr, id, hostUsage := cfg.Manager, cfg.SubAgentID, onUsage
		onUsage = func(usage provider.TokenUsage) {
			mgr.RecordTokenUsage(id, usage)
			if hostUsage != nil {
				hostUsage(usage)
			}
		}
	}
	if onUsage != nil {
		if usageAware, ok := subAgent.(usageHandlerSetter); ok {
			usageAware.SetUsageHandler(onUsage)
		}
	}

	if cfg.OnMetric != nil {
		if metricAware, ok := subAgent.(interface {
			SetMetricHandler(func(metrics.MetricEvent))
		}); ok {
			id := cfg.SubAgentID
			onMetric := cfg.OnMetric
			metricAware.SetMetricHandler(func(m metrics.MetricEvent) {
				m.AgentID = id
				onMetric(m)
			})
		}
	}

	var output strings.Builder
	type pendingToolMeta struct {
		Name        string
		RawArgs     string
		DisplayName string
		Detail      string
	}
	pendingTools := make(map[string]pendingToolMeta)

	var unnamedTools []pendingToolMeta
	var textBuf strings.Builder

	// #5013 Ask-2: same-file reread circuit breaker (deterministic guard
	// complementing the written task contract). #5737: calibrated per run -
	// research/read-only runs get a higher threshold and a warning before
	// termination instead of a hard stop at 4 reads.
	rereads := newRereadBreakerWithPolicy(rereadPolicyForRun(cfg.RereadPolicy, cfg.AllowedTools, cfg.AllTools))
	flushText := func() {
		if textBuf.Len() == 0 {
			return
		}
		text := textBuf.String()
		textBuf.Reset()
		if sa, ok := cfg.Manager.Get(cfg.SubAgentID); ok {
			sa.appendEvent(AgentEvent{Type: AgentEventText, Text: text})
		}
	}
	err := subAgent.RunStream(subCtx, cfg.Task, func(event provider.StreamEvent) {
		switch event.Type {
		case provider.StreamEventText:
			output.WriteString(event.Text)
			textBuf.WriteString(event.Text)
			if sa, ok := cfg.Manager.Get(cfg.SubAgentID); ok {
				sa.setActivity("writing", "", "")
			}
			cfg.Manager.NotifyStreamText(cfg.SubAgentID, event.Text)

			if textBuf.Len() >= 800 {
				flushText()
				cfg.Manager.Notify(cfg.SubAgentID)
			}
		case provider.StreamEventToolCallDone:

			flushText()
			rawArgs := string(event.Tool.Arguments)
			meta := pendingToolMeta{
				Name:    event.Tool.Name,
				RawArgs: rawArgs,
			}

			if sa, ok := cfg.Manager.Get(cfg.SubAgentID); ok {
				sa.IncrementToolCalls()

				if isExternalSourceTool(meta.Name) {
					sa.RecordExternalSource(meta.Name)
				}
				sa.setActivity("tool", meta.Name, meta.RawArgs)
				sa.setToolExecuting(true)
				sa.appendEvent(AgentEvent{
					Type:     AgentEventToolCall,
					ToolName: meta.Name,
					ToolID:   event.Tool.ID,
					ToolArgs: meta.RawArgs,
				})
			}
			cfg.Manager.Notify(cfg.SubAgentID)
			cfg.Manager.NotifyToolCall(cfg.SubAgentID, event.Tool.ID, meta.Name, "", meta.RawArgs, "")
			if event.Tool.ID != "" {
				pendingTools[event.Tool.ID] = meta
			} else {
				unnamedTools = append(unnamedTools, meta)
			}

			if path, n, action := rereads.recordAction(meta.Name, meta.RawArgs); action != rereadNone {
				if action == rereadWarn {
					// #5737 research calibration: warn-and-continue. Surface the
					// advisory in the event stream and inject it into the run's
					// mailbox (best effort) so the model sees it as user-role input
					// at the next iteration boundary and can course-correct before
					// the hard stop.
					debug.Log("subagent", "reread breaker warning id=%s path=%s reads=%d", cfg.SubAgentID, path, n)
					if sa, ok := cfg.Manager.Get(cfg.SubAgentID); ok {
						sa.appendEvent(AgentEvent{Type: AgentEventText, Text: "[reread-breaker] " + rereads.warning(path, n)})
					}
					cfg.Manager.NotifySystem(cfg.SubAgentID, "[reread-breaker] warning: "+rereads.warning(path, n))
					_ = cfg.Manager.SendToAgent(cfg.SubAgentID, AgentMessage{
						From:    "reread-breaker",
						Message: rereads.warning(path, n),
						Summary: "reread breaker warning",
					})
				} else {
					debug.Log("subagent", "reread breaker tripped id=%s path=%s reads=%d", cfg.SubAgentID, path, n)
					if sa, ok := cfg.Manager.Get(cfg.SubAgentID); ok {
						sa.appendEvent(AgentEvent{Type: AgentEventText, Text: "[reread-breaker] " + rereads.reason()})
					}
					cfg.Manager.NotifySystem(cfg.SubAgentID, "[reread-breaker] terminating: "+rereads.reason())
					cancel()
				}
			}
		case provider.StreamEventToolResult:
			flushText()
			meta, ok := pendingTools[event.Tool.ID]
			if ok {
				delete(pendingTools, event.Tool.ID)
			} else if event.Tool.ID == "" && len(unnamedTools) > 0 {
				meta = unnamedTools[0]
				unnamedTools = unnamedTools[1:]
			}
			if summary := subagentToolProgressSummary(meta.Name, event.Result); summary != "" {
				cfg.Manager.UpdateProgress(cfg.SubAgentID, summary)
			} else {
				cfg.Manager.Notify(cfg.SubAgentID)
			}
			if sa, ok := cfg.Manager.Get(cfg.SubAgentID); ok {
				sa.setToolExecuting(false)
				sa.appendEvent(AgentEvent{
					Type:     AgentEventToolResult,
					ToolName: meta.Name,
					ToolID:   event.Tool.ID,
					ToolArgs: meta.RawArgs,
					Result:   event.Result,
					IsError:  event.IsError,
				})
			}
			cfg.Manager.NotifyToolResult(cfg.SubAgentID, event.Tool.ID, meta.Name, "", "", event.Result, event.IsError)
		case provider.StreamEventToolCallChunk:

			if sa, ok := cfg.Manager.Get(cfg.SubAgentID); ok {
				sa.refreshActivity()
			}
		case provider.StreamEventSystem:

			agentName := cfg.SubAgentID
			if sa, ok := cfg.Manager.Get(cfg.SubAgentID); sa != nil && ok {
				if sa.Name != "" {
					agentName = sa.Name
				}
			}
			cfg.Manager.NotifySystem(cfg.SubAgentID, fmt.Sprintf("[%s] %s", agentName, event.Text))
		case provider.StreamEventError:
			flushText()
			output.WriteString(fmt.Sprintf("[error: %v]\n", event.Error))
			if sa, ok := cfg.Manager.Get(cfg.SubAgentID); ok {
				sa.setActivity("failed", "", "")
				sa.appendEvent(AgentEvent{
					Type:    AgentEventError,
					Text:    fmt.Sprintf("%v", event.Error),
					IsError: true,
				})
			}
			cfg.Manager.Notify(cfg.SubAgentID)
		case provider.StreamEventReasoning:

			text := event.Text
			if text == "" {
				break
			}
			if text == "__redacted_thinking__" {
				text = subagentRedactedReasoningPlaceholder
			}
			if sa, ok := cfg.Manager.Get(cfg.SubAgentID); ok {
				sa.setActivity("reasoning", "", "")
				sa.appendEvent(AgentEvent{
					Type: AgentEventReasoning,
					Text: text,
				})
			}
			cfg.Manager.NotifyReasoning(cfg.SubAgentID, text)
		}
	})

	flushText()

	// Deliver the isolation worktree before Complete: wait_agent observes
	// the terminal status and must see the auto-commit outcome, not a
	// stale dirty tree.
	completeWorktree()

	result := output.String()

	if len(result) > maxSubAgentResultBytes {
		// #4792 (S-22): the full text used to be discarded after the
		// head+tail splice - review/closure flows that need verbatim
		// receipts then burned a whole extra subagent just to re-read the
		// output compactly. Persist the FULL result to a receipt file and
		// point the truncation marker at it. Best-effort: a write failure
		// keeps the old behavior (inline truncation, no receipt line).
		full := result
		receiptPath := writeFullResultReceipt(cfg.SubAgentID, full)
		marker := fmt.Sprintf("\n\n[... truncated: %d bytes total, showing head + tail ...]\n\n", len(full))
		if receiptPath != "" {
			marker += fmt.Sprintf("[full receipt: %s - read it with read_file when a verbatim echo is required]\n\n", receiptPath)
		}
		budget := maxSubAgentResultBytes - len(marker)
		if budget >= 1000 {
			headEnd := util.SnapToRuneStart(result, budget/2)
			tailStart := util.SnapToRuneStart(result, len(result)-budget/2)
			if headEnd < tailStart {
				result = result[:headEnd] + marker + result[tailStart:]
			} else {

				result = result[util.SnapToRuneStart(result, len(result)-budget):]
			}
		} else {

			result = result[util.SnapToRuneStart(result, len(result)-maxSubAgentResultBytes):]
		}
		debug.Log("subagent", "Run: result truncated id=%s total=%d cap=%d receipt=%s",
			cfg.SubAgentID, len(output.String()), maxSubAgentResultBytes, receiptPath)
	}

	todoPath := filepath.Join(config.HomeDir(), ".ggcode", "todos", cfg.SubAgentID+".json")
	os.Remove(todoPath)

	if err != nil {
		if reason := rereads.reason(); reason != "" && subCtx.Err() == context.Canceled {
			debug.Log("subagent", "Run: reread breaker termination id=%s", cfg.SubAgentID)
			cfg.Manager.Complete(cfg.SubAgentID, result, fmt.Errorf("%s", reason))
		} else if subCtx.Err() == context.DeadlineExceeded {
			cfg.Manager.Complete(cfg.SubAgentID, result, fmt.Errorf("sub-agent timed out after %v", timeout))
		} else if subCtx.Err() == context.Canceled {
			debug.Log("cancel", "Run: context cancelled, calling Complete id=%s", cfg.SubAgentID)
			cfg.Manager.Complete(cfg.SubAgentID, result, fmt.Errorf("sub-agent cancelled"))
		} else {
			debug.Log("subagent", "Run: failed id=%s error=%v", cfg.SubAgentID, err)
			cfg.Manager.Complete(cfg.SubAgentID, result, err)
		}
	} else {
		debug.Log("cancel", "Run: completed successfully, calling Complete id=%s", cfg.SubAgentID)
		cfg.Manager.Complete(cfg.SubAgentID, result, nil)
	}
}

// writeFullResultReceipt persists an over-cap sub-agent result verbatim to
// <home>/.ggcode/subagent-results/<id>.txt and returns the path ("" on any
// failure - the receipt channel is best-effort and never blocks completion).
// #4792 (S-22).
func writeFullResultReceipt(subAgentID, full string) string {
	if subAgentID == "" || full == "" {
		return ""
	}
	dir := filepath.Join(config.HomeDir(), ".ggcode", "subagent-results")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	path := filepath.Join(dir, subAgentID+".txt")
	if err := os.WriteFile(path, []byte(full), 0o644); err != nil {
		return ""
	}
	return path
}

// ResultReceiptMaxAge is how long an over-cap sub-agent receipt stays on
// disk before a startup sweep removes it. Receipts exist for verbatim
// re-reads during review/closure, which happen within days, never months.
const ResultReceiptMaxAge = 30 * 24 * time.Hour

// SweepResultReceipts removes receipt files older than maxAge from
// <home>/.ggcode/subagent-results (workstream 5a). Receipts are write-only
// handoff files: every over-cap run used to leave one behind forever. Fresh
// files are preserved; a missing directory is not an error. Individual
// stat/remove failures are logged and skipped so one bad entry cannot abort
// the sweep. MaxAge <= 0 falls back to ResultReceiptMaxAge.
func SweepResultReceipts(maxAge time.Duration) (int, error) {
	if maxAge <= 0 {
		maxAge = ResultReceiptMaxAge
	}
	dir := filepath.Join(config.HomeDir(), ".ggcode", "subagent-results")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	cutoff := time.Now().Add(-maxAge)
	removed := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".txt") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			debug.Log("subagent", "receipt sweep: stat %s: %v", entry.Name(), err)
			continue
		}
		if !info.ModTime().Before(cutoff) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
			debug.Log("subagent", "receipt sweep: remove %s: %v", entry.Name(), err)
			continue
		}
		removed++
	}
	return removed, nil
}

func Wait(ctx context.Context, mgr *Manager, id string) (string, error) {
	sa, ok := mgr.Get(id)
	if !ok {
		return "", mgr.notFoundErr(id)
	}

	done := sa.doneChan()

	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		sa.mu.Lock()
		status := sa.Status
		result := sa.Result
		err := sa.Error
		sa.mu.Unlock()

		switch status {
		case StatusCompleted:
			return result, nil
		case StatusFailed, StatusCancelled:

			if done != nil {
				select {
				case <-done:
				case <-ctx.Done():
					return "", ctx.Err()
				}
				grace := time.NewTimer(200 * time.Millisecond)
				select {
				case <-grace.C:
				case <-ctx.Done():
					grace.Stop()
					return "", ctx.Err()
				}
			}

			sa.mu.Lock()
			result = sa.Result
			err = sa.Error
			sa.mu.Unlock()
			return result, err
		}

		select {
		case <-ticker.C:
			continue
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

type SnapshotProgressFunc func(summary string)

func WaitForSnapshotWithProgress(ctx context.Context, mgr *Manager, id string, wait time.Duration, progressFn SnapshotProgressFunc) (Snapshot, error) {
	sa, ok := mgr.Get(id)
	if !ok {
		return Snapshot{}, mgr.notFoundErr(id)
	}

	if wait <= 0 {
		return sa.snapshot(), nil
	}

	timer := time.NewTimer(wait)
	defer timer.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	var lastSummary string
	var lastEmit time.Time

	for {
		snap := sa.snapshot()
		switch snap.Status {
		case StatusCompleted, StatusFailed, StatusCancelled:
			return snap, nil
		}

		if progressFn != nil {
			summary := formatProgressSummary(snap)
			now := time.Now()
			if summary != lastSummary || now.Sub(lastEmit) >= 1*time.Second {
				progressFn(summary)
				lastSummary = summary
				lastEmit = now
			}
		}

		select {
		case <-ticker.C:
			continue
		case <-timer.C:
			return sa.snapshot(), nil
		case <-ctx.Done():
			return Snapshot{}, ctx.Err()
		}
	}
}

func formatProgressSummary(snap Snapshot) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("[%s] ", snap.Status))
	if snap.ToolCallCount > 0 {
		sb.WriteString(fmt.Sprintf("%d tools", snap.ToolCallCount))
	}
	if snap.CurrentTool != "" {
		sb.WriteString(fmt.Sprintf(" · %s", snap.CurrentTool))
	}
	if snap.ToolExecuting {
		sb.WriteString(" (running)")
	} else if !snap.LastActivity.IsZero() {
		sb.WriteString(fmt.Sprintf(" (idle %s)", time.Since(snap.LastActivity).Round(time.Second)))
	}
	if snap.CurrentPhase != "" {
		sb.WriteString(fmt.Sprintf(" · %s", snap.CurrentPhase))
	}
	if summary := strings.TrimSpace(snap.ProgressSummary); summary != "" {

		sb.WriteString(fmt.Sprintf("\n  %s", util.Truncate(summary, 80)))
	}
	return sb.String()
}

func subagentToolProgressSummary(toolName, result string) string {
	switch toolName {
	case "start_command", "read_command_output", "wait_command", "stop_command", "write_command_input", "list_commands":
		return compactProgressSummary(result)
	default:
		return ""
	}
}

func compactProgressSummary(result string) string {
	lines := strings.Split(result, "\n")
	parts := make([]string, 0, 3)
	for _, line := range lines {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "Job ID: "):
			parts = append(parts, line)
		case strings.HasPrefix(line, "Status: "):
			parts = append(parts, line)
		case strings.HasPrefix(line, "Total lines: "):
			parts = append(parts, line)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, " • ")
}
