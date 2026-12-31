package tui2

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	hookspkg "github.com/topcheer/ggcode/internal/hooks"
	"github.com/topcheer/ggcode/internal/metrics"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// humanTurnOrigin tags a user turn as the user's own words (the composer,
// queued follow-ups, slash prompts); see TurnRequest.Origin.
const humanTurnOrigin = agent.OriginHuman

// AgentBackend bridges the tui2 shell to the existing ggcode agent, session
// store, and permission policy.
type AgentBackend struct {
	ag     *agent.Agent
	policy permission.PermissionPolicy

	// agentContext reads a sub-agent/teammate event ring for the full-screen
	// agent view. The runtime (cmd/ggcode) injects it once the subagent and
	// swarm managers exist; the agent layer itself owns no manager reference.
	agentContextMu sync.RWMutex
	agentContext   func(ctx context.Context, agentID string) (*AgentContextSnapshot, error)

	mu          sync.Mutex
	usage       provider.TokenUsage
	store       session.Store
	ses         *session.Session
	liveMetrics []metrics.MetricEvent
	persisted   map[string]int
	// persistReady gates the agent persist handler. It stays false while a
	// session is restored into the agent: RestoreSessionIntoAgent replays the
	// stored messages through AddMessage, and an active handler would append
	// those replayed messages to the previously attached session's JSONL file.
	persistReady bool
	// usagePersistMu serializes pending-usage flushes and the session
	// message snapshot that makes a session persist-eligible. RecordUsage
	// runs on the agent goroutine while saveSession runs on the UI thread;
	// without this lock both could start from the same usagePersisted offset
	// and append the same history entries twice.
	usagePersistMu sync.Mutex
	// usagePersisted tracks how many UsageHistory entries have been written
	// to the JSONL store, so entries recorded before the session becomes
	// persist-eligible are flushed by the next save instead of being lost.
	usagePersisted map[string]int
	// turnRecorded marks b.usage as already folded into the session. It resets
	// when a new usage event arrives and at the start of every turn, so the
	// extra saveSession calls outside a turn (quit, session switch,
	// compaction) cannot add the same usage twice.
	turnRecorded bool
	// usageTurnIndex mirrors the legacy TUI's per-run turn number. Metric
	// events arrive without one, so the backend stamps them here before they
	// are persisted; the transcript digest reads the same index.
	usageTurnIndex int

	// turns counts the agent turns in flight (RunTurn, UndoCheckpointRun,
	// RunChangeSummary register through beginTurn) and lastTurnEnd is when
	// the latest one finished. IdleFor reads both lock-free: it runs on the
	// memreclaim goroutine, not the UI thread.
	turns       atomic.Int32
	lastTurnEnd atomic.Int64
	// afterTurn holds one-shot callbacks the next turn end runs (AfterTurn):
	// the IM bridge restores the user's model after a one-turn vision switch
	// there, because the shell starts the turn on its own goroutine after the
	// submit returned. Guarded by mu.
	afterTurn []func()
}

// beginTurn marks an agent turn in flight and returns its end function
// (deferred by the caller).
func (b *AgentBackend) beginTurn() func() {
	b.turns.Add(1)
	return func() {
		b.turns.Add(-1)
		// Strictly increasing even on a coarse clock: macOS arm64 advances
		// time.Now in 1 µs steps, so two turns ending within one step read the
		// same stamp. Bumping past the previous value keeps every end visible
		// to IdleFor's grace restart (#6329 review).
		for {
			old := b.lastTurnEnd.Load()
			nv := time.Now().UnixNano()
			if nv <= old {
				nv = old + 1
			}
			if b.lastTurnEnd.CompareAndSwap(old, nv) {
				break
			}
		}
		if b.turns.Load() == 0 {
			b.runAfterTurnHooks()
		}
	}
}

// AfterTurn queues fn to run once the agent turn in flight - or the next
// one, when idle - has ended, after the session was saved. One-shot: every
// queued fn runs at most once. The IM bridge uses it to restore the user's
// model after a one-turn vision switch (daemon parity, item 6 of the
// tui2 home-wiring audit): the vision model has to stay selected for the
// whole turn, and the shell runs that turn on its own goroutine.
func (b *AgentBackend) AfterTurn(fn func()) {
	if b == nil || fn == nil {
		return
	}
	b.mu.Lock()
	b.afterTurn = append(b.afterTurn, fn)
	b.mu.Unlock()
}

// runAfterTurnHooks drains the queued one-shot callbacks on the turn
// goroutine, outside the backend lock.
func (b *AgentBackend) runAfterTurnHooks() {
	b.mu.Lock()
	pending := b.afterTurn
	b.afterTurn = nil
	b.mu.Unlock()
	for _, fn := range pending {
		fn()
	}
}

// IdleFor reports whether no agent turn has run for at least grace. The
// memreclaim idle pass (memreclaim.SetIdlePredicate) uses it to hand freed
// spans back only while the seat is quiet: a reclaim mid-turn pays the STW
// and the heap grows straight back. A process that has not run a turn yet
// counts as idle.
func (b *AgentBackend) IdleFor(grace time.Duration) bool {
	if b.turns.Load() > 0 {
		return false
	}
	end := b.lastTurnEnd.Load()
	if end == 0 {
		return true
	}
	return time.Since(time.Unix(0, end)) >= grace
}

// NewAgentBackend wraps ag and its live permission policy.
func NewAgentBackend(ag *agent.Agent, policy permission.PermissionPolicy) *AgentBackend {
	b := &AgentBackend{ag: ag, policy: policy}
	if ag != nil {
		// The agent's usage handler is the one accounting point for every LLM
		// call it makes (turns, retries, strategist); the legacy TUI records
		// session usage from the same hook (internal/tui/repl.go). Reading
		// ev.Usage off the stream instead counted calls twice when an adapter
		// also tagged its done event with usage.
		ag.SetMetricHandler(b.RecordMetric)
		ag.SetUsageHandler(func(usage provider.TokenUsage) {
			b.RecordUsage(usage, ag.UsageSource())
		})
		// Persist each context message as soon as the agent adds it, matching
		// the legacy TUI's SetPersistHandler wiring (internal/tui/repl.go).
		// Without this, tui2 only wrote messages at turn end via saveSession, so
		// a restart in the middle of a long tool-using turn lost every message
		// the turn had produced so far.
		ag.SetPersistHandler(b.persistMessage)
		// Record compaction cut points on the attached session, like the legacy
		// TUI (internal/tui/repl.go) and the daemon do. Without it a reload
		// restored the pre-compaction transcript instead of the compacted one.
		ag.SetCheckpointHandler(b.saveCheckpoint)
	}
	return b
}

// saveCheckpoint is the agent's compaction checkpoint hook: it persists the
// summary message id, the last kept message id and the token count so the
// session reloads in its compacted form (the same bytes the live session had
// been caching) rather than replaying the whole transcript and compacting
// again on the first turn.
func (b *AgentBackend) saveCheckpoint(summaryMsgID, lastMsgID string, tokenCount int) {
	b.mu.Lock()
	store, ses := b.store, b.ses
	b.mu.Unlock()
	if store == nil || ses == nil {
		return
	}
	if err := store.AppendCheckpoint(ses, summaryMsgID, lastMsgID, tokenCount); err != nil {
		debug.Log("tui2", "checkpoint save failed: %v", err)
	}
}

// AttachSession associates the backend with the store and session whose
// metadata/messages should be persisted after each completed turn.
func (b *AgentBackend) AttachSession(store session.Store, ses *session.Session) {
	b.mu.Lock()
	b.store = store
	b.ses = ses
	b.persistReady = store != nil && ses != nil
	b.usage = provider.TokenUsage{}
	b.liveMetrics = nil
	b.turnRecorded = false
	b.usageTurnIndex = session.LastTurnIndex(ses)
	if b.persisted == nil {
		b.persisted = make(map[string]int)
	}
	if b.usagePersisted == nil {
		b.usagePersisted = make(map[string]int)
	}
	if ses != nil {
		b.persisted[ses.ID] = len(ses.Messages)
		b.usagePersisted[ses.ID] = ses.UsageHistoryLen()
	}
	b.mu.Unlock()
}

// DetachSession stops message persistence for the currently attached session.
// It must run before RestoreSessionIntoAgent: the restore replays stored
// messages through the agent's AddMessage path, and a still-active persist
// handler would append them to the old session's file.
func (b *AgentBackend) DetachSession() {
	b.mu.Lock()
	b.persistReady = false
	b.store = nil
	b.ses = nil
	b.mu.Unlock()
}

// Session returns the currently attached session (if any).
func (b *AgentBackend) Session() *session.Session {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ses
}

// SessionMessageCount returns the attached session's transcript length under
// the backend lock. The persist handler appends messages from the agent
// goroutine, so callers that can run during a turn must not read the slice
// header directly.
func (b *AgentBackend) SessionMessageCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ses == nil {
		return 0
	}
	return len(b.ses.Messages)
}

func (b *AgentBackend) Info() SessionInfo {
	info := SessionInfo{}
	if b.ag != nil {
		info.SessionID = b.ag.SessionID()
		info.WorkingDir = b.ag.WorkingDir()
		if prov := b.ag.Provider(); prov != nil {
			info.Vendor = prov.Name()
			if mp, ok := prov.(interface{ ModelName() string }); ok {
				info.Model = mp.ModelName()
			}
		}
		if cm := b.ag.ContextManager(); cm != nil {
			info.ContextUsed = cm.TokenCount()
			info.ContextWindow = cm.ContextWindow()
		}
		info.ReasoningEffort = strings.TrimSpace(b.ag.ReasoningEffort())
	}
	pol := b.policy
	if pol == nil && b.ag != nil {
		pol = b.ag.PermissionPolicy()
	}
	if pol != nil {
		info.Mode = pol.Mode().String()
	}
	b.mu.Lock()
	usage := b.usage
	ses := b.ses
	b.mu.Unlock()
	if ses != nil {
		// The attached session records the configured vendor/endpoint/model
		// selection; the provider only knows its protocol name (for example
		// "openai"), which is not enough to identify the config entry.
		if v := strings.TrimSpace(ses.Vendor); v != "" {
			info.Vendor = v
		}
		if e := strings.TrimSpace(ses.Endpoint); e != "" {
			info.Endpoint = e
		}
		if m := strings.TrimSpace(ses.Model); m != "" {
			info.Model = m
		}
		sessionUsage := ses.UsageForEndpoint(ses.Vendor, ses.Endpoint)
		if sessionUsage.Total() <= 0 {
			// Nothing is attributed to the session's current vendor/endpoint
			// (bucket miss, or a session without provider metadata). The
			// session total is the only aggregate then; showing 0 for a session
			// that has recorded spend is never right (the sidebar reported
			// input/output/cached = 0 for a 380M-token session this way).
			if total := ses.TokenUsage; total.Total() > 0 {
				sessionUsage = total
			}
		}
		if sessionUsage.Total() > 0 || usage.Total() == 0 {
			usage = sessionUsage
		}
	}
	info.InputTokens = usage.InputTokens
	info.OutputTokens = usage.OutputTokens
	info.CacheReadTokens = usage.CacheRead
	info.CacheWriteTokens = usage.CacheWrite
	info.PromptTokensTotal = usage.PromptTokensTotal
	return info
}

// InhibitNextRefusalRuleWrite marks the next run as agent-authored so built-in
// prompts such as /init do not enter the user refusal ledger.
func (b *AgentBackend) InhibitNextRefusalRuleWrite() {
	if b == nil || b.ag == nil {
		return
	}
	b.ag.InhibitNextRefusalRuleWrite()
}

// RecordMetric records one metric event from the main agent or a delegated
// run. It is exported so subagent/swarm wiring can share the same accounting.
func (b *AgentBackend) RecordMetric(ev metrics.MetricEvent) {
	if b == nil {
		return
	}
	b.mu.Lock()
	if ev.TurnIndex == 0 {
		ev.TurnIndex = b.usageTurnIndex
	}
	b.liveMetrics = append(b.liveMetrics, ev)
	b.mu.Unlock()
}

// RecordUsage persists one LLM call's token usage into the attached session,
// mirroring the legacy Bubble Tea sidebar accounting so the sidebar stats
// cover the whole session (including restored history). When no session is
// attached the usage is only kept as the live fallback shown by Info.
func (b *AgentBackend) RecordUsage(usage provider.TokenUsage, source string) {
	if usage.Total() <= 0 && usage.PromptTokensTotal <= 0 {
		return
	}
	b.mu.Lock()
	store := b.store
	ses := b.ses
	turnIndex := b.usageTurnIndex
	if ses == nil {
		b.usage = b.usage.Add(usage)
		b.mu.Unlock()
		return
	}
	b.mu.Unlock()
	if turnIndex <= 0 {
		turnIndex = ses.UsageHistoryLen() + 1
	}

	var entry session.UsageEntry
	apply := func() {
		ses.TokenUsage = ses.TokenUsage.Add(usage)
		ses.AddUsageForEndpoint(ses.Vendor, ses.Endpoint, usage)
		ses.UpdatedAt = time.Now()
		entry = session.UsageEntry{
			Timestamp: time.Now(),
			TurnIndex: turnIndex,
			Model:     ses.Model,
			Vendor:    ses.Vendor,
			Endpoint:  ses.Endpoint,
			Source:    source,
			Usage:     usage,
		}
	}
	if store != nil {
		store.WithSessionLocked(ses, apply)
	} else {
		apply()
	}
	ses.AddUsageHistoryEntry(entry)

	if store == nil {
		return
	}
	// The session may not be persist-eligible yet (the user message is
	// snapshotted into it at the end of the turn). Flush entries that are
	// eligible now; saveSession flushes the rest after the snapshot.
	b.persistPendingUsage(store, ses)
}

// CyclePermissionMode switches the live policy between supervised and bypass
// modes and records the new mode on the attached session.
func (b *AgentBackend) CyclePermissionMode() (string, error) {
	pol := b.policy
	if pol == nil && b.ag != nil {
		pol = b.ag.PermissionPolicy()
	}
	if pol == nil {
		return "", fmt.Errorf("tui2: no permission policy")
	}
	next := pol.Mode().Next()
	setter, ok := pol.(interface {
		SetMode(permission.PermissionMode)
	})
	if !ok {
		return pol.Mode().String(), fmt.Errorf("tui2: permission policy does not support mode switching")
	}
	setter.SetMode(next)
	b.mu.Lock()
	if b.ses != nil {
		b.ses.PermissionMode = next.String()
	}
	store, ses := b.store, b.ses
	b.mu.Unlock()
	// Daemon parity (daemon.go daemonModeSwitcher.SetMode): the mode reaches
	// disk now, not with the next message persist - a switch followed by quit
	// used to come back in the previous mode.
	b.persistPermissionMode(store, ses)
	return next.String(), nil
}

// SetPermissionMode applies an explicit supervised/bypass mode.
func (b *AgentBackend) SetPermissionMode(raw string) (string, error) {
	want := strings.ToLower(strings.TrimSpace(raw))
	switch want {
	case "auto":
		want = "supervised"
	case "autopilot":
		want = "bypass"
	case "plan":
		return "", fmt.Errorf("plan mode cannot be entered directly; it is managed by the enter_plan_mode/exit_plan_mode tools")
	case "supervised", "bypass":
	default:
		return "", fmt.Errorf("invalid mode %q (valid: supervised | bypass)", raw)
	}
	pol := b.policy
	if pol == nil && b.ag != nil {
		pol = b.ag.PermissionPolicy()
	}
	if pol == nil {
		return "", fmt.Errorf("tui2: no permission policy")
	}
	setter, ok := pol.(interface {
		SetMode(permission.PermissionMode)
	})
	if !ok {
		return "", fmt.Errorf("tui2: permission policy does not support mode switching")
	}
	next := permission.ParsePermissionMode(want)
	setter.SetMode(next)
	b.mu.Lock()
	if b.ses != nil {
		b.ses.PermissionMode = next.String()
	}
	store, ses := b.store, b.ses
	b.mu.Unlock()
	// Daemon parity: persist the mode switch immediately (see CyclePermissionMode).
	b.persistPermissionMode(store, ses)
	return next.String(), nil
}

// RecordPermissionMode stores mode on the attached session and persists its
// meta record right away - the tool-driven switch path (enter/exit plan
// mode, switch_mode) of the daemon's daemonModeSwitcher.SetMode, which the
// TUI's policy-only switcher used to skip: the mode reached disk only with
// the next message persist, so a switch followed by quit came back in the
// previous mode. Nothing to do without an attached session.
func (b *AgentBackend) RecordPermissionMode(mode permission.PermissionMode) {
	if b == nil {
		return
	}
	b.mu.Lock()
	var store session.Store
	var ses *session.Session
	if b.ses != nil {
		b.ses.PermissionMode = mode.String()
		store, ses = b.store, b.ses
	}
	b.mu.Unlock()
	b.persistPermissionMode(store, ses)
}

// persistPermissionMode writes the attached session's meta record right away
// (the JSONL store's meta line carries permission_mode; other stores take the
// whole session), like the daemon's mode switcher does. A session without a
// store, or one the store does not consider persist-eligible yet, is left to
// the regular turn persist.
func (b *AgentBackend) persistPermissionMode(store session.Store, ses *session.Session) {
	if store == nil || ses == nil {
		return
	}
	if jsonlStore, ok := store.(*session.JSONLStore); ok {
		if err := jsonlStore.AppendMetaToDisk(ses); err != nil {
			debug.Log("tui2", "persist permission mode %s: %v", ses.ID, err)
		}
		return
	}
	if err := store.Save(ses); err != nil {
		debug.Log("tui2", "persist permission mode %s: %v", ses.ID, err)
	}
}

// SetReasoningEffort applies an explicit effort (auto/empty, minimal, low,
// medium, high) and reports whether the agent accepted it.
func (b *AgentBackend) SetReasoningEffort(raw string) (string, bool) {
	if b.ag == nil {
		return "", false
	}
	want := strings.ToLower(strings.TrimSpace(raw))
	switch want {
	case "auto", "adaptive", "default":
		want = ""
	case "", "minimal", "low", "medium", "high":
	default:
		return "", false
	}
	if !b.ag.SetReasoningEffort(want) {
		return "", false
	}
	return want, true
}

// RegenerateLast drops the last assistant group from the live context and the
// session history and returns the user prompt it answered ("" when there is
// no response to drop), so /regen re-runs the prompt in place of its answer.
func (b *AgentBackend) RegenerateLast() (string, error) {
	if b.ag == nil {
		return "", fmt.Errorf("tui2: agent backend is not initialized")
	}
	cm := b.ag.ContextManager()
	if cm == nil {
		return "", fmt.Errorf("tui2: context manager is unavailable")
	}
	prompt := cm.RemoveLastAssistantGroup()
	if prompt == "" {
		return "", nil
	}
	b.mu.Lock()
	if b.ses != nil && len(b.ses.Messages) > 0 {
		lastUser := -1
		for i := len(b.ses.Messages) - 1; i >= 0; i-- {
			if b.ses.Messages[i].Role == "user" {
				lastUser = i
				break
			}
		}
		if lastUser >= 0 {
			b.ses.Messages = b.ses.Messages[:lastUser+1]
		}
	}
	b.mu.Unlock()
	b.saveSession("")
	return prompt, nil
}

// CompactContext summarizes older conversation messages and returns the
// token counts before and after compaction.
func (b *AgentBackend) CompactContext(ctx context.Context) (int, int, error) {
	if b.ag == nil {
		return 0, 0, fmt.Errorf("tui2: agent backend is not initialized")
	}
	cm := b.ag.ContextManager()
	if cm == nil {
		return 0, 0, fmt.Errorf("tui2: context manager is unavailable")
	}
	if len(cm.Messages()) == 0 {
		return cm.TokenCount(), cm.TokenCount(), fmt.Errorf("nothing to compact")
	}
	b.ag.CancelPreCompact()
	before := cm.TokenCount()
	// The checkpoint's cut point is the last message before the summary
	// (what the legacy TUI recorded): with "" the agent falls back to the
	// last message after Summarize, i.e. the summary itself.
	lastMsgID := ""
	if msgs := cm.Messages(); len(msgs) > 0 {
		lastMsgID = msgs[len(msgs)-1].ID
	}
	// User hook scripts configured for pre_compact / compaction fire for a
	// manual compact too (trigger "manual"), as in the legacy TUI; a hook
	// error is reported and never blocks the compaction (audit S1#79, S2#29).
	hookCfg := b.ag.GetHookConfig()
	if res := hookspkg.RunPreCompactHooks(hookCfg, hookspkg.HookEnv{
		TokenBefore: before, CompactTrigger: "manual",
	}); res.Err != nil {
		debug.Log("hooks", "pre_compact hook error (non-fatal): %v", res.Err)
	}
	if err := cm.Summarize(ctx, b.ag.SummarizationProvider()); err != nil {
		return before, before, err
	}
	// Persist the cut point: Summarize itself does not record one, so a
	// reload would otherwise bring back the pre-compaction transcript.
	b.ag.SaveCheckpointWithLastMsgID(lastMsgID)
	after := cm.TokenCount()
	hookspkg.RunCompactionHooks(hookCfg, hookspkg.HookEnv{
		TokenBefore: before, TokenAfter: after, CompactTrigger: "manual",
	})
	b.saveSession("")
	return before, after, nil
}

var reasoningEffortCycle = []string{"", "low", "medium", "high"}

// CycleReasoningEffort advances the live agent reasoning effort through
// auto -> low -> medium -> high and reports the new effort.
func (b *AgentBackend) CycleReasoningEffort() (string, bool) {
	if b.ag == nil {
		return "", false
	}
	cur := strings.ToLower(strings.TrimSpace(b.ag.ReasoningEffort()))
	next := reasoningEffortCycle[1]
	for i, effort := range reasoningEffortCycle {
		if effort == cur {
			next = reasoningEffortCycle[(i+1)%len(reasoningEffortCycle)]
			break
		}
	}
	if !b.ag.SetReasoningEffort(next) {
		return cur, false
	}
	return next, true
}

// AllowToolAlways records "always allow" the way the legacy TUI did
// (tui2-retirement audit F5): for a shell command the rule is the command
// prefix pattern (`npm test*`), persisted to permission_rules.json so it survives
// restarts; other tools get a persisted per-tool override. It returns the
// rule that was recorded, or "" when nothing changed.
func (b *AgentBackend) AllowToolAlways(toolName, input string) string {
	toolName = strings.TrimSpace(toolName)
	if toolName == "" {
		return ""
	}
	pol := b.policy
	if pol == nil && b.ag != nil {
		pol = b.ag.PermissionPolicy()
	}
	if pol == nil {
		return ""
	}
	cp, isConfig := pol.(*permission.ConfigPolicy)
	if isConfig {
		if cmd := permission.ExtractCommandFromInput(input); cmd != "" {
			if pattern := permission.CommandPrefixToPattern(cmd); pattern != "" {
				cp.AllowCommandPattern(pattern)
				persistPermissionRules(cp)
				return pattern
			}
		}
	}
	pol.SetOverride(toolName, permission.Allow)
	if isConfig {
		persistPermissionRules(cp)
	}
	return toolName
}

// BlocksAlwaysApprove reports whether the policy's dangerous floor applies to
// this call (ApprovalFloor): the shell's session-wide "allow" memory must not
// answer such calls without the dialog, exactly as the learned-approval path
// refuses to auto-approve them (agent_tool.go, BlocksAutoApprove).
func (b *AgentBackend) BlocksAlwaysApprove(toolName, input string) bool {
	pol := b.policy
	if pol == nil && b.ag != nil {
		pol = b.ag.PermissionPolicy()
	}
	if pol == nil {
		return false
	}
	return pol.BlocksAutoApprove(toolName, json.RawMessage(input))
}

// persistPermissionRules writes the live overrides and command patterns to
// permission_rules.json (the same snapshot the legacy TUI wrote after every "always
// allow"); a failed write is logged, the in-memory rule still applies.
func persistPermissionRules(cp *permission.ConfigPolicy) {
	if cp == nil {
		return
	}
	dir := config.ConfigDir()
	if dir == "" {
		return
	}
	if err := permission.SaveRules(permission.RulesFilePath(dir), permission.SnapshotRules(cp, dir)); err != nil {
		debug.Log("tui2", "failed to persist permission rules: %v", err)
	}
}

// SetAgentContextFn injects the worker-event reader backing AgentContext. It
// is called by the runtime wiring after the subagent/swarm managers are built.
func (b *AgentBackend) SetAgentContextFn(fn func(ctx context.Context, agentID string) (*AgentContextSnapshot, error)) {
	b.agentContextMu.Lock()
	b.agentContext = fn
	b.agentContextMu.Unlock()
}

// AgentContext returns a worker's ordered event stream for the full-screen
// agent view, or an error when no runtime reader is attached.
func (b *AgentBackend) AgentContext(ctx context.Context, agentID string) (*AgentContextSnapshot, error) {
	b.agentContextMu.RLock()
	fn := b.agentContext
	b.agentContextMu.RUnlock()
	if fn == nil {
		return nil, errors.New("tui2: agent context is not available in this session")
	}
	return fn(ctx, agentID)
}

func (b *AgentBackend) RunTurn(ctx context.Context, prompt string, req TurnRequest) error {
	defer b.beginTurn()()
	if b.ag == nil {
		return fmt.Errorf("tui2: agent backend is not initialized")
	}
	b.ag.SetApprovalHandler(func(ctx context.Context, toolName, input string) permission.Decision {
		if req.OnApproval != nil {
			return req.OnApproval(ctx, toolName, input)
		}
		return permission.Deny
	})
	if req.OnInterrupt != nil {
		b.ag.SetInterruptionHandler(req.OnInterrupt)
		defer b.ag.SetInterruptionHandler(nil)
	}
	b.mu.Lock()
	b.usage = provider.TokenUsage{}
	b.turnRecorded = false
	b.liveMetrics = nil
	b.usageTurnIndex++
	b.mu.Unlock()

	var err error
	if len(req.Content) > 0 {
		err = b.runUserTurn(ctx, prompt, req)
		if err != nil && !errors.Is(err, context.Canceled) && provider.IsImageBlockFallbackCandidate(err) {
			// The endpoint rejected native image blocks; retry the same turn
			// text-only so the user still gets a response. The rejected turn
			// is dropped from the live context first: left in place, its image
			// would be re-sent and rejected on every later request, and the
			// retry would leave two user turns for one prompt.
			b.ag.RemoveLastUserMessage()
			textOnly := req
			textOnly.Content = nil
			err = b.runUserTurn(ctx, prompt, textOnly)
		}
	} else {
		err = b.runUserTurn(ctx, prompt, req)
	}
	b.saveSession(prompt)
	return err
}

// runUserTurn runs one user turn through the agent, tagging it with the
// request's origin (agent.OriginHuman for the user's own words) when given.
func (b *AgentBackend) runUserTurn(ctx context.Context, prompt string, req TurnRequest) error {
	ag, content, origin := b.ag, req.Content, req.Origin
	// The agent always receives a non-nil stream sink.
	onEvent := req.OnEvent
	if onEvent == nil {
		onEvent = func(provider.StreamEvent) {}
	}
	if origin == "" {
		if len(content) > 0 {
			return ag.RunStreamWithContent(ctx, content, onEvent)
		}
		return ag.RunStream(ctx, prompt, onEvent)
	}
	if len(content) > 0 {
		return ag.RunStreamWithContent(ctx, content, onEvent, origin)
	}
	return ag.RunStream(ctx, prompt, onEvent, origin)
}

// recordTurnUsage folds the turn's token usage and metric events into the
// attached session before it is saved. /cost, /stats and /export-trace read
// the session fields (TokenUsage, UsageHistory, Metrics), so keeping the
// numbers in the backend's memory-only fields left them empty after a
// restart - the legacy TUI records them per turn
// (internal/tui/model.go recordSessionUsage).
func (b *AgentBackend) recordTurnUsage() {
	b.mu.Lock()
	var usage provider.TokenUsage
	if !b.turnRecorded {
		usage = b.usage
		b.turnRecorded = true
	}
	evs := append([]metrics.MetricEvent(nil), b.liveMetrics...)
	store := b.store
	ses := b.ses
	turnIndex := b.usageTurnIndex
	if len(evs) > 0 {
		b.liveMetrics = nil
	}
	b.mu.Unlock()
	if store == nil || ses == nil {
		return
	}
	if turnIndex <= 0 {
		turnIndex = len(ses.UsageHistorySnapshot()) + 1
	}
	jsonlStore, _ := store.(*session.JSONLStore)
	if usage != (provider.TokenUsage{}) {
		store.WithSessionLocked(ses, func() {
			ses.TokenUsage = ses.TokenUsage.Add(usage)
			ses.AddUsageForEndpoint(ses.Vendor, ses.Endpoint, usage)
			ses.UpdatedAt = time.Now()
		})
		entry := session.UsageEntry{
			Timestamp: time.Now(),
			TurnIndex: turnIndex,
			Model:     ses.Model,
			Vendor:    ses.Vendor,
			Endpoint:  ses.Endpoint,
			Usage:     usage,
		}
		ses.AddUsageHistoryEntry(entry)
		if jsonlStore != nil {
			b.persistPendingUsage(jsonlStore, ses)
		}
	}
	for _, ev := range evs {
		ses.AppendMetricEvent(ev)
		if jsonlStore != nil {
			if err := jsonlStore.AppendMetric(ses, ev); err != nil {
				debug.Log("tui2", "persist metric event (session=%s): %v", ses.ID, err)
			}
		}
	}
}

// persistPendingUsage writes UsageHistory entries that have not been written
// to the JSONL store yet. Entries recorded before the session has a user
// message are skipped by AppendUsageEntry (the store refuses to create files
// for sessions with no interaction), so they must be retried after saveSession
// snapshots the conversation.
func (b *AgentBackend) persistPendingUsage(store session.Store, ses *session.Session) {
	if store == nil || ses == nil {
		return
	}
	jsonlStore, ok := store.(*session.JSONLStore)
	if !ok {
		return
	}
	b.usagePersistMu.Lock()
	defer b.usagePersistMu.Unlock()
	if !ses.HasUserInteraction() {
		return
	}
	b.mu.Lock()
	if b.usagePersisted == nil {
		b.usagePersisted = make(map[string]int)
	}
	start := b.usagePersisted[ses.ID]
	b.mu.Unlock()
	history := ses.UsageHistorySnapshot()
	if start > len(history) {
		start = 0
	}
	for i := start; i < len(history); i++ {
		if err := jsonlStore.AppendUsageEntry(ses, history[i]); err != nil {
			debug.Log("tui2", "persist usage entry (session=%s): %v", ses.ID, err)
			return
		}
	}
	b.mu.Lock()
	b.usagePersisted[ses.ID] = len(history)
	b.mu.Unlock()
}

// saveSession snapshots the agent context into the attached session and writes
// it through the store. Errors are logged rather than interrupting the turn.
func (b *AgentBackend) saveSession(prompt string) {
	b.mu.Lock()
	store, ses := b.store, b.ses
	b.mu.Unlock()
	b.saveSessionOf(store, ses, prompt)
}

// saveSessionOf is saveSession for a session (and store) the caller captured
// under b.mu: a caller that snapshotted state onto a session must persist that
// very session even when the backend was attached to another one in between
// (SnapshotTaskBoard, L3).
func (b *AgentBackend) saveSessionOf(store session.Store, ses *session.Session, prompt string) {
	if store == nil || ses == nil || b.ag == nil {
		return
	}
	if cm := b.ag.ContextManager(); cm != nil {
		msgs := append([]provider.Message(nil), cm.Messages()...)
		b.usagePersistMu.Lock()
		b.mu.Lock()
		if _, jsonl := store.(*session.JSONLStore); jsonl {
			// The per-message persist handler owns ses.Messages for JSONL
			// stores: it appends each message as the agent adds it, so the
			// full transcript (and the index message count) stays intact even
			// when compaction shortens the live context.
			ses.ContextMessages = msgs
		} else {
			ses.Messages = msgs
			ses.ContextMessages = msgs
		}
		b.mu.Unlock()
		b.usagePersistMu.Unlock()
	}
	// Fold this turn's token usage and metric events into the session before
	// the store write, so the meta record and the usage lines agree. The
	// message snapshot above also makes the session persist-eligible (a
	// session that never interacted must not create files).
	b.recordTurnUsage()
	if jsonlStore, ok := store.(*session.JSONLStore); ok {
		b.persistPendingUsage(jsonlStore, ses)
	}
	if strings.TrimSpace(ses.Title) == "" || ses.Title == "New session" {
		title := strings.TrimSpace(prompt)
		if i := strings.IndexByte(title, '\n'); i >= 0 {
			title = title[:i]
		}
		if title != "" {
			b.mu.Lock()
			ses.Title = compactTitle(title, 48)
			b.mu.Unlock()
		}
	}
	b.mu.Lock()
	if prompt != "" {
		ses.Preview = compactTitle(strings.TrimSpace(prompt), 120)
	}
	ses.UpdatedAt = time.Now()
	if b.policy != nil {
		ses.PermissionMode = b.policy.Mode().String()
	}
	b.mu.Unlock()
	// The JSONL store is fed by the agent's per-message persist handler. The
	// batch path is only for stores without that handler; running both would
	// append the same tail twice.
	if _, jsonl := store.(*session.JSONLStore); !jsonl {
		b.mu.Lock()
		persisted := b.persisted
		msgs := append([]provider.Message(nil), ses.Messages...)
		b.mu.Unlock()
		persistNewSessionMessages(store, ses, msgs, persisted)
	}
	if jsonlStore, ok := store.(*session.JSONLStore); ok {
		// Save is a no-op on the JSONL store (it only ensures the file
		// exists): the meta record is what carries title, permission mode and
		// TokenUsage to disk, so it is appended explicitly - the same split the
		// legacy TUI uses (recordSessionUsage -> AppendMetaToDisk).
		if err := jsonlStore.AppendMetaToDisk(ses); err != nil {
			debug.Log("tui2", "persist session meta %s: %v", ses.ID, err)
		}
		return
	}
	if err := store.Save(ses); err != nil {
		debug.Log("tui2", "save session %s: %v", ses.ID, err)
	}
}

// persistMessage writes one context message to the attached session's JSONL
// store as soon as the agent adds it. This is the tui2 counterpart of the
// legacy TUI's SetPersistHandler: a restart mid-turn keeps every message the
// turn has already produced instead of losing the whole turn.
func (b *AgentBackend) persistMessage(msg provider.Message) {
	b.mu.Lock()
	ready := b.persistReady
	store := b.store
	ses := b.ses
	b.mu.Unlock()
	if !ready || store == nil || ses == nil {
		return
	}
	jsonlStore, ok := store.(*session.JSONLStore)
	if !ok {
		return
	}
	if err := jsonlStore.AppendMessageToDisk(ses, msg); err != nil {
		debug.Log("tui2", "persist message (session=%s): %v", ses.ID, err)
		return
	}
	// Keep the in-memory transcript in lockstep with the JSONL file. The
	// session index derives its message count from len(ses.Messages); without
	// this a brand-new session that crashed mid-turn would be written with a
	// zero count and disappear from the workspace session list.
	b.mu.Lock()
	if b.ses == ses {
		ses.Messages = append(ses.Messages, msg)
	}
	b.mu.Unlock()
}

type batchMessageAppender interface {
	AppendMessagesBatchToDisk(*session.Session, []provider.Message) error
}

// persistNewSessionMessages appends only messages not yet written for this
// session. JSONLStore.Save only ensures the file exists; message records must
// be appended explicitly (the legacy REPL does this per stream event).
func persistNewSessionMessages(store session.Store, ses *session.Session, msgs []provider.Message, persisted map[string]int) {
	ba, ok := store.(batchMessageAppender)
	if !ok || ses == nil || persisted == nil {
		return
	}
	already := persisted[ses.ID]
	if already > len(msgs) {
		// Context compaction replaced the tail; do not re-append old records.
		persisted[ses.ID] = len(msgs)
		return
	}
	if already == len(msgs) {
		return
	}
	if err := ba.AppendMessagesBatchToDisk(ses, msgs[already:]); err != nil {
		debug.Log("tui2", "append session %s messages: %v", ses.ID, err)
		return
	}
	persisted[ses.ID] = len(msgs)
}

// SyncSession writes the attached session metadata/messages through the store
// without starting a turn (used on exit and after session switches).
func (b *AgentBackend) SyncSession() {
	b.saveSession("")
}

// SnapshotTaskBoard stores the live task board and the workspace fingerprint
// next to it on the attached session, then persists the session, so the board
// survives a restart or a session switch (the legacy TUI's
// task_board_persistence.go; audit S2#91 S3#38).
func (b *AgentBackend) SnapshotTaskBoard(tasksJSON, envJSON []byte) {
	if b == nil {
		return
	}
	b.mu.Lock()
	store, ses := b.store, b.ses
	if ses == nil {
		b.mu.Unlock()
		return
	}
	ses.TasksJSON = tasksJSON
	ses.TasksEnvJSON = envJSON
	b.mu.Unlock()
	// Save the session that was snapshotted, not whatever b.ses is by now: a
	// session switch between the unlock and the save used to persist the
	// board onto the wrong session (L3).
	b.saveSessionOf(store, ses, "")
}

func compactTitle(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "\u2026"
}

var _ Backend = (*AgentBackend)(nil)

// Skills enumerates the skills exposed by the agent's skill tool.
func (b *AgentBackend) Skills() []SkillInfo {
	if b.ag == nil {
		return nil
	}
	reg := b.ag.ToolRegistry()
	if reg == nil {
		return nil
	}
	tl, ok := reg.Get("skill")
	if !ok || tl == nil {
		return nil
	}
	var lookup toolpkg.SkillLookup
	var lister toolpkg.SkillNameLister
	switch st := tl.(type) {
	case toolpkg.SkillTool:
		lookup, lister = st.Skills, st.NameLister
	case *toolpkg.SkillTool:
		if st != nil {
			lookup, lister = st.Skills, st.NameLister
		}
	}
	if lister == nil {
		return nil
	}
	names := append([]string(nil), lister.SkillNames()...)
	sort.Slice(names, func(i, j int) bool {
		return strings.ToLower(names[i]) < strings.ToLower(names[j])
	})
	seen := map[string]bool{}
	out := make([]SkillInfo, 0, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" || seen[strings.ToLower(name)] {
			continue
		}
		seen[strings.ToLower(name)] = true
		info := SkillInfo{Name: name}
		if lookup != nil {
			if cmd, ok := lookup.Get(name); ok && cmd != nil {
				info.Description = cmd.Description
				info.Source = string(cmd.Source)
				info.Path = cmd.Path
				info.WhenToUse = cmd.WhenToUse
				info.ArgumentHint = cmd.ArgumentHint
			}
		}
		out = append(out, info)
	}
	return out
}

// Tools enumerates the tools registered on the agent's tool registry.
func (b *AgentBackend) Tools() []ToolInfo {
	if b.ag == nil {
		return nil
	}
	reg := b.ag.ToolRegistry()
	if reg == nil {
		return nil
	}
	tools := reg.List()
	out := make([]ToolInfo, 0, len(tools))
	for _, tl := range tools {
		if tl == nil {
			continue
		}
		out = append(out, ToolInfo{Name: tl.Name(), Description: tl.Description()})
	}
	sortToolInfos(out)
	return out
}

// ContextDocs returns the active system prompt, project memory files and
// keyed instructions for the /instructions panel.
func (b *AgentBackend) ContextDocs() ContextDocs {
	docs := ContextDocs{}
	if b.ag == nil {
		return docs
	}
	docs.WorkingDir = b.ag.WorkingDir()
	docs.SystemPrompt = b.ag.SystemPrompt()
	docs.ProjectMemoryFiles = append([]string(nil), b.ag.ProjectMemoryFiles()...)
	for _, ki := range b.ag.KeyedInstructions() {
		actor := string(ki.Actor.Kind)
		if ki.Actor.Source != "" {
			actor += ":" + ki.Actor.Source
		}
		docs.KeyedInstructions = append(docs.KeyedInstructions, KeyedInstructionInfo{
			Key: ki.Key, Value: ki.Value, Actor: actor,
		})
	}
	return docs
}

var _ SkillCatalog = (*AgentBackend)(nil)
var _ ToolCatalog = (*AgentBackend)(nil)
var _ ContextCatalog = (*AgentBackend)(nil)

// Checkpoints lists the agent's file checkpoints (newest first).
func (b *AgentBackend) Checkpoints() []CheckpointInfo {
	if b.ag == nil {
		return nil
	}
	cm := b.ag.CheckpointManager()
	if cm == nil {
		return nil
	}
	list := cm.List()
	out := make([]CheckpointInfo, 0, len(list))
	for i := len(list) - 1; i >= 0; i-- {
		cp := list[i]
		intent := strings.TrimSpace(cp.Intent.Rationale)
		if intent == "" {
			intent = strings.TrimSpace(cp.Intent.TaskDesc)
		}
		out = append(out, CheckpointInfo{
			ID: cp.ID, Path: cp.FilePath, ToolCall: cp.ToolCall, RunID: cp.RunID,
			Timestamp: cp.Timestamp, Existed: cp.Existed, Intent: intent,
		})
	}
	return out
}

// UndoLastCheckpoint restores the most recent checkpoint. The agent's
// speculative, tool-memo and command caches are invalidated with it: a
// memoised read of the restored file would otherwise answer from the
// pre-undo content until its TTL ran out (audit follow-up 7;
// agent.InvalidateToolCaches had no caller).
func (b *AgentBackend) UndoLastCheckpoint() (string, error) {
	if b.ag == nil {
		return "", fmt.Errorf("agent unavailable")
	}
	cm := b.ag.CheckpointManager()
	if cm == nil {
		return "", fmt.Errorf("checkpoints unavailable")
	}
	cp, err := cm.Undo("user")
	if err != nil {
		return "", err
	}
	b.ag.RecordUserUndo(cp.FilePath)
	b.ag.InvalidateToolCaches()
	return cp.FilePath, nil
}

// UndoCheckpointRun restores all files changed by the current/latest run.
func (b *AgentBackend) UndoCheckpointRun() ([]string, error) {
	defer b.beginTurn()()
	if b.ag == nil {
		return nil, fmt.Errorf("agent unavailable")
	}
	cm := b.ag.CheckpointManager()
	if cm == nil {
		return nil, fmt.Errorf("checkpoints unavailable")
	}
	cps, err := cm.UndoRun()
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(cps))
	for _, cp := range cps {
		b.ag.RecordUserUndo(cp.FilePath)
		paths = append(paths, cp.FilePath)
	}
	b.ag.InvalidateToolCaches()
	return paths, nil
}

// RevertCheckpoint restores files back to the selected checkpoint.
func (b *AgentBackend) RevertCheckpoint(id string) ([]string, error) {
	if b.ag == nil {
		return nil, fmt.Errorf("agent unavailable")
	}
	cm := b.ag.CheckpointManager()
	if cm == nil {
		return nil, fmt.Errorf("checkpoints unavailable")
	}
	cp, files, err := cm.RevertWithFiles(id)
	if err != nil {
		return nil, err
	}
	if cp != nil {
		b.ag.RecordUserUndo(cp.FilePath)
	}
	b.ag.InvalidateToolCaches()
	return files, nil
}

// RedoCheckpoint reapplies the most recently undone checkpoint.
func (b *AgentBackend) RedoCheckpoint() (string, error) {
	if b.ag == nil {
		return "", fmt.Errorf("agent unavailable")
	}
	cm := b.ag.CheckpointManager()
	if cm == nil {
		return "", fmt.Errorf("checkpoints unavailable")
	}
	cp, err := cm.Redo()
	if err != nil {
		return "", err
	}
	b.ag.InvalidateToolCaches()
	return cp.FilePath, nil
}

var _ CheckpointController = (*AgentBackend)(nil)

// HookInfos enumerates configured hooks without exposing secrets or headers.
func (b *AgentBackend) HookInfos() []HookInfo {
	if b.ag == nil {
		return nil
	}
	cfg := b.ag.GetHookConfig()
	var out []HookInfo
	add := func(event string, hooks []hookspkg.Hook) {
		for _, h := range hooks {
			out = append(out, HookInfo{
				Event: event, Match: h.Match, MatchMode: h.MatchMode,
				Type: string(h.HasType()), Command: h.Command, URL: h.URL,
				Method: h.Method, Timeout: h.Timeout, InjectOutput: h.InjectOutput,
				Disabled: h.Disabled,
			})
		}
	}
	add("on_user_message", cfg.OnUserMessage)
	add("pre_tool_use", cfg.PreToolUse)
	add("post_tool_use", cfg.PostToolUse)
	add("on_agent_stop", cfg.OnAgentStop)
	add("on_stream_stop", cfg.OnStreamStop)
	add("on_compaction", cfg.OnCompaction)
	add("pre_compact", cfg.PreCompact)
	add("on_session_start", cfg.OnSessionStart)
	add("on_session_end", cfg.OnSessionEnd)
	return out
}

var _ HookCatalog = (*AgentBackend)(nil)

// SessionStatsMarkdown renders the session's persisted + live metrics as a
// Markdown report for the /stats dialog.
func (b *AgentBackend) SessionStatsMarkdown() string {
	b.mu.Lock()
	ses := b.ses
	live := append([]metrics.MetricEvent(nil), b.liveMetrics...)
	b.mu.Unlock()
	var events []metrics.MetricEvent
	if ses != nil {
		events = append(events, ses.Metrics...)
	}
	events = append(events, live...)
	sum := metrics.Summarize(events)
	if !sum.HasData() {
		return ""
	}
	var out strings.Builder
	out.WriteString("# Session metrics\n\n")
	out.WriteString("| Metric | Value |\n|---|---|\n")
	fmt.Fprintf(&out, "| Turns | %d |\n", sum.TurnCount)
	fmt.Fprintf(&out, "| LLM calls | %d |\n", sum.LLMCallCount)
	fmt.Fprintf(&out, "| Tool calls | %d (%d failed, %d%%) |\n", sum.ToolCallCount, sum.ToolFailureCount, sum.ToolFailureRate())
	fmt.Fprintf(&out, "| Tokens | %s in / %s out |\n", compactTokens(sum.TotalInputTokens), compactTokens(sum.TotalOutputTokens))
	if sum.TotalCacheRead > 0 || sum.TotalCacheWrite > 0 {
		fmt.Fprintf(&out, "| Cache | %s read / %s write |\n", compactTokens(sum.TotalCacheRead), compactTokens(sum.TotalCacheWrite))
	}
	fmt.Fprintf(&out, "| TTFT avg / p95 | %s / %s |\n", formatMetricDuration(sum.AvgTTFT), formatMetricDuration(sum.P95TTFT))
	fmt.Fprintf(&out, "| Duration avg / p95 | %s / %s |\n", formatMetricDuration(sum.AvgDuration), formatMetricDuration(sum.P95Duration))
	fmt.Fprintf(&out, "| Thinking avg | %s |\n", formatMetricDuration(sum.AvgThink))
	if sum.AvgOutputTPS > 0 || sum.P95OutputTPS > 0 {
		fmt.Fprintf(&out, "| Output speed avg / p95 | %.1f / %.1f tok/s |\n", sum.AvgOutputTPS, sum.P95OutputTPS)
	}
	if len(sum.SlowTools) > 0 {
		out.WriteString("\n## Slow tools\n\n| Tool | Calls | Failures | Avg | Max |\n|---|---|---|---|---|\n")
		for _, st := range sum.SlowTools {
			fmt.Fprintf(&out, "| %s | %d | %d | %s | %s |\n", st.Name, st.Calls, st.Failures, formatMetricDuration(st.AvgDuration), formatMetricDuration(st.MaxDuration))
		}
	}
	if len(sum.Turns) > 0 {
		out.WriteString("\n## Recent turns\n\n")
		for i := len(sum.Turns) - 1; i >= 0 && i >= len(sum.Turns)-20; i-- {
			t := sum.Turns[i]
			line := fmt.Sprintf("- **#%d** · ttft %s · %s · think %s · %d tools", t.TurnIndex, formatMetricDuration(t.TTFT), formatMetricDuration(t.Duration), formatMetricDuration(t.ThinkTime), t.ToolCallCount)
			if t.ToolFailureCount > 0 {
				line += fmt.Sprintf(" (%d failed)", t.ToolFailureCount)
			}
			if t.SlowestTool != "" {
				line += fmt.Sprintf(" · slowest %s %s", t.SlowestTool, formatMetricDuration(t.SlowestToolDuration))
			}
			out.WriteString(line + "\n")
		}
	}
	return strings.TrimSpace(out.String())
}

var _ = time.Now

// SetAutopilotGoal stores the strategist-visible autopilot goal on the agent.
func (b *AgentBackend) SetAutopilotGoal(goal string) {
	if b.ag != nil {
		b.ag.SetAutopilotGoal(goal)
	}
}

// AutopilotGoal returns the current strategist-visible autopilot goal.
func (b *AgentBackend) AutopilotGoal() string {
	if b.ag == nil {
		return ""
	}
	return b.ag.GetAutopilotGoal()
}

// ClearAutopilotGoal removes the autopilot goal.
func (b *AgentBackend) ClearAutopilotGoal() {
	if b.ag != nil {
		b.ag.ClearAutopilotGoal()
	}
}

var _ AutopilotGoalController = (*AgentBackend)(nil)
