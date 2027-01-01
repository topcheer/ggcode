package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/topcheer/ggcode/internal/checkpoint"
	"github.com/topcheer/ggcode/internal/config"
	ctxpkg "github.com/topcheer/ggcode/internal/context"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/hooks"
	"github.com/topcheer/ggcode/internal/metrics"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/util"
)

type DiffConfirmFunc func(ctx context.Context, filePath, diffText string) bool

type ApprovalFunc func(ctx context.Context, toolName string, input string) permission.Decision
type interruptionHandler func() []provider.ContentBlock
type runResultHandler func([]provider.ContentBlock, error)

var errStreamInterruptedForReplan = errors.New("stream interrupted for replan")

const maxAgentLLMRetries = 3

// Rate-limit retry policy: when the LLM is rate limited (transient 429 or a
// coding-plan window/quota that resets on a schedule), keep retrying the SAME
// call in place with a SAWTOOTH exponential backoff instead of failing the
// turn after a few short backoffs. Concurrency throttles recover in seconds,
// so retries start at 1s and double (1,2,4,...) up to the cap; plan-window
// quotas need much longer, and once the cap is reached the cycle RESTARTS at
// 1s and climbs again (1,2,4,...,cap,1,2,...). With the default 5m cap the
// per-cycle sequence is 1,2,4,8,16,32,64,128,256,300s. The attempt count
// defaults to unlimited (0) because window limits routinely need hours to
// reset, and the user can cancel at any time. Both are overridable via env.
const (
	defaultRateLimitRetryInterval = 5 * time.Minute
	rateLimitRetryIntervalEnvVar  = "GGCODE_RATE_LIMIT_RETRY_INTERVAL"
	rateLimitRetryMaxEnvVar       = "GGCODE_RATE_LIMIT_RETRY_MAX"
)

// rateLimitRetryPolicy returns the backoff CAP interval and max attempts for
// rate-limited LLM calls (max <= 0 means unlimited). The cap is the ceiling of
// each exponential climb, not a fixed sleep.
func rateLimitRetryPolicy() (interval time.Duration, maxAttempts int) {
	interval = defaultRateLimitRetryInterval
	if v := strings.TrimSpace(os.Getenv(rateLimitRetryIntervalEnvVar)); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			interval = d
		} else if secs, err2 := strconv.Atoi(v); err2 == nil && secs > 0 {
			interval = time.Duration(secs) * time.Second
		}
	}
	maxAttempts = 0
	if v := strings.TrimSpace(os.Getenv(rateLimitRetryMaxEnvVar)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			maxAttempts = n
		}
	}
	return interval, maxAttempts
}

// rateLimitBackoffDelay returns the sleep before rate-limit retry attempt n
// (1-based): 1s,2s,4s,... doubling while below the cap, then the cap itself
// once, then the cycle restarts at 1s. Cap 5m yields
// 1,2,4,8,16,32,64,128,256,300,1,2,... (#rate-limit-sawtooth).
func rateLimitBackoffDelay(n int, cap time.Duration) time.Duration {
	if cap <= time.Second {
		return cap
	}

	// period = doublings strictly below cap, plus one capped step.
	// cap 5m: 1..256 are 9 doublings < 300s, period = 10 (9 climbs + 1 cap).
	period := 0
	for d := time.Second; d < cap; d *= 2 {
		period++
	}
	period++
	pos := (n - 1) % period
	if pos == period-1 {
		return cap
	}
	return time.Second << pos
}

// isRateLimitedLLMError reports whether the error is a rate limit that should
// be retried at the long fixed interval (transient 429s AND coding-plan
// window/quota resets both classify as FailureRateLimit).
func isRateLimitedLLMError(err error) bool {
	if err == nil {
		return false
	}
	return provider.ClassifyLLMError(err) == provider.FailureRateLimit
}

func agentLLMRetryLimit() int {
	if provider.RetryAlwaysEnabled() {
		return 1 << 30
	}
	return maxAgentLLMRetries
}

func isAgentRetryableLLMError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	if provider.RetryAlwaysEnabled() {
		return true
	}
	s := strings.ToLower(err.Error())

	if provider.ClassifyLLMError(err) == provider.FailureQuota {
		return false
	}
	for _, keyword := range []string{
		"connection reset by peer",
		"unexpected eof",
		"broken pipe",
		"tls handshake timeout",
		"server closed idle connection",
		"no such host",
		"connection refused",
		"i/o timeout",
		"eof",
		"retry attempts exhausted",
		"rate limit",
		"rate_limit",
		"too many requests",
		"overloaded",
		"resource_exhausted",
		"engine_overloaded",
		"service unavailable",
		"bad gateway",
	} {
		if strings.Contains(s, keyword) {
			return true
		}
	}
	return false
}

type Agent struct {
	provider             provider.Provider
	auxResolved          *config.ResolvedEndpoint
	auxProvider          provider.Provider
	auxModelName         string
	auxFailed            bool
	cascade              modelCascadeState
	cascadeSavedProvider provider.Provider

	// retiredProviders holds providers that were this agent's provider and
	// were replaced by SetProvider while something else could still run on
	// them (RetireProvider); guarded by mu like provider. The owner that
	// tears the agent down takes them with TakeRetiredProviders to release
	// what they hold - the LLM tape's record file (agentruntime.CloseLLMTape).
	retiredProviders []provider.Provider

	// pendingAuditRationale: arg_rationale captured right before
	// stripArgRationale (#decision-audit); consumed by the next
	// auditToolResult call and cleared.
	pendingAuditRationale string

	tools          *tool.Registry
	contextManager ctxpkg.ContextManager
	maxIter        int
	policy         permission.PermissionPolicy
	onApproval     ApprovalFunc
	// toolExecMu serializes the Agent-side bookkeeping around a tool call
	// (crash-replay guard, hooks, checkpoints, caches) when the calls of one
	// batch run concurrently; the tool's own I/O runs outside it through a
	// toolExecYield (batch_concurrency.go).
	toolExecMu sync.Mutex
	// approvalMu serializes user-facing prompts (permission approvals,
	// ask_user questionnaires) so concurrent batch calls never stack dialogs.
	approvalMu                 sync.Mutex
	onUsage                    func(usage provider.TokenUsage)
	usageSource                string
	onMetric                   func(metrics.MetricEvent)
	onCheckpoint               func(summaryMsgID, lastMsgID string, tokenCount int)
	lastCheckpointMessageCount int
	onRunResult                runResultHandler
	onRunHealth                func(error)

	autoVerify bool

	claimsSupervision bool

	adversarialReview        bool
	adversarialReviewRounds  int
	adversarialReviewLastRun string
	hookConfig               hooks.HookConfig
	rlCriticalWarned         bool
	sessionStartFired        bool
	sessionEndFired          bool
	workingDir               string
	sessionID                string
	checkpoints              *checkpoint.Manager
	// checkpointRecordSink is where this agent's edits record when it owns no
	// checkpoint manager (#6377 follow-up). In-process children - spawn_agent,
	// skill forks, named agents, A2A task agents, swarm teammates - never had a
	// manager; their writes used to reach the PARENT's stack through the
	// process-global saver, so the parent's undo_edit could revert a child's
	// edit. The sink restores exactly that without the bleed: the parent's
	// factory hands its manager to the child as a record destination only. It
	// grants no undo rights (executeUndoEdit reads a.checkpoints alone) and
	// never replaces a manager the agent owns: a teammate with its own manager
	// records - and undoes - locally.
	checkpointRecordSink *checkpoint.Manager

	// mcpStatus carries the #5699 deferred-answer state (nil = no MCP
	// interaction notices).
	mcpStatus              MCPInteractionStatus
	codeIndex              *tool.CodeIndexManager
	diffConfirm            DiffConfirmFunc
	onInterrupt            interruptionHandler
	subagentCompletionFeed func() []SubagentCompletion
	leaderInboxFeed        func() []LeaderInboxEntry
	mailboxFeed            MailboxFeed
	subagentNotified       map[string]bool
	subagentNotifiedMu     sync.Mutex
	leaderInboxNotified    map[uint64]bool
	leaderInboxNotifiedMu  sync.Mutex
	projectMemory          map[string]struct{}
	supportsVision         bool
	lastTool               string
	// #5635 P2: live introspection truth sources (status/inflight
	// faces) - see agent_runtime_stats.go.
	runtimeStats               runtimeStats
	currentTool                currentToolCall
	precompact                 *precompactState
	precompactCooldownUntil    time.Time
	shutdownCtx                context.Context
	shutdownCancel             context.CancelFunc
	probeKey                   string
	autopilotGoal              string
	autopilotGoalAsked         bool
	autopilotGoalSet           bool
	autopilotToolEnd           *autopilotToolEnd
	postCompactNote            atomic.Pointer[postCompactNoteSources]
	autopilotStrategistCount   int
	suppressAutopilotInjection bool
	strategistBudgetAnnounced  bool
	strategistNoProgressCount  int
	reflectionFunc             ReflectionFunc
	errorClassifier            *ErrorClassifier
	testFails                  *testFailCollector
	overseer                   *overseerState
	repetition                 *repetitionTracker
	speculator                 *speculator
	toolMemo                   *toolMemo
	confidence                 *confidenceState
	selfModel                  *AgentSelfModel
	toolCallBudget             *toolCallBudget
	latencyTracker             *LatencyTracker
	commandCache               *commandCache

	// Session budget/limit state lives on the Agent itself, lazily built
	// under budgetMu. It used to live in package-level sync.Map registries
	// keyed by *Agent, which pinned every Agent forever: a2a builds one Agent
	// per request and ACP one per session, and no production path calls
	// Close(), so each request leaked the Agent plus its context manager and
	// transcript. Guarded by its own mutex (not a.mu) because RuntimeStats
	// reads SessionTokenUsed/SessionTokenBudget with a.mu held.
	budgetMu                  sync.Mutex
	sessionTokenBudgetState   *sessionTokenBudgetState
	sessionCostLimitState     *sessionCostLimitState
	sessionTimeBudgetStatePtr *sessionTimeBudgetState

	toolSearch           *toolSearchState
	memoryTool           *memoryToolState
	serverToolSearch     bool
	postEditVerify       postEditVerifyState
	retraceGate          retraceGateState
	planner              *planState
	driftRecurrence      *driftRecurrenceState
	exportGuard          *exportGuardState
	hubPackageGuard      *hubPackageState
	fulfillmentGate      *fulfillmentGateState
	ambiguityPoint       *ambiguityPointState
	companionGuard       *companionGuardState
	specGaming           *specGamingState
	scopeNarrow          *scopeNarrowState
	complexityGate       *complexityGateState
	changeReconcile      *changeReconcileState
	diffSummary          *diffSummaryState
	goalFinish           *goalFinishState
	oversightTriage      *oversightTriageState
	autonomyDial         *autonomyDialState
	commitHint           *commitHintState
	docDrift             *docDriftState
	draftPRHint          *draftPRHintState
	staleReview          *staleReviewState
	verifyRegression     *verifyRegressionState
	selfCorrectionGate   *selfCorrectionGateState
	lastGoodCheckpoint   *lastGoodCheckpoint
	sessionTimeout       *sessionTimeoutState
	diskSpace            *diskSpaceState
	transientRetryBudget int
	mutateLedger         *mutatingLedger
	crashGuard           *crashReplayGuard
	crashGuardOnce       sync.Once
	metadata             map[string]string
	argSizeGuardFires    int
	refusalRules         *refusalRuleStore
	remoteRefusalInhibit atomic.Bool
	// rulesWritableForRun: the current run is the user's own words, so the
	// model may record a refusal rule on it (decided once per run).
	rulesWritableForRun bool
	lastExecutedTool    string
	planDrift           *planDriftState
	unverifiedClaim     *unverifiedClaimState
	branchGuard         *branchGuardState
	destructiveGuard    *gitDestructiveState
	turnImpact          *turnImpactRecorder
	errorBudget         *errorBudget
	buildIdempot        *buildIdempotencyState
	cfDep               *cfDepState
	guidanceBudget      guidanceBudget
	guidanceStats       guidanceRunStats
	guidanceHints       map[string]guidanceHintRec
	reasoningRedund     *reasoningRedundancyState
	serialRead          *serialReadState
	selfMod             *selfModState
	editCoverage        *editCoverageState
	toolEff             *toolEffTracker
	usageHints          *toolUsageHintStore
	bgVerifyJobs        *bgVerifyRegistry

	integrationMonitor *integrationState
	crossFileImpact    *crossFileImpactState
	cacheEffMonitor    *cacheEffMonitor
	ruleStore          *RuleStore
	userEditObs        *UserEditObserver
	ruleInjectCount    map[string]int
	approvalMemory     *permission.ApprovalMemory
	askThrottle        *permission.AskThrottle
	phantomVerify      *phantomVerifyState
	truncClaim         *truncClaimState
	outputOffload      *outputOffloader
	circularReasoning  *circularReasoningState
	contradiction      *contradictionState
	reverify           *reverifyState
	actionHedging      *actionHedgingState
	scopeCreep         *scopeCreepState
	prematureAbstr     *prematureAbstrState
	capBoundary        *capabilityBoundaryState
	planAbandon        *planAbandonState
	toolTargetMismatch *toolTargetState

	toolTape *toolTapeState

	mergeGate              *mergeGateState
	auditLedger            *auditLedgerState
	invEngine              *invariantEngine
	wfEngine               *workflowEngine
	outcomeMisattrib       *outcomeMisattribState
	trajectoryHealth       *trajectoryHealthState
	tokenWasteBudget       *tokenWasteBudgetState
	mindlessAction         *mindlessActionState
	reproducerLifecycle    *reproducerLifecycleState
	successDeclare         *successDeclareState
	criteriaDrift          *criteriaDriftState
	reasonAction           *reasonActionState
	inputUnderspec         *inputUnderspecState
	compoundedUncert       *compoundedUncertaintyState
	spiralState            *spiralHallucinationState
	trajIntel              *trajIntelState
	termGuard              *prematureTerminationGuard
	askQualityGate         *askQualityGateState
	giveupRevert           *giveupRevertState
	causalAttribution      *causalAttributionState
	crossDetectorConsensus *consensusState
	taintInfluence         *taintInfluenceState
	exfilChain             *exfilChainState

	falsePremise             *falsePremiseState
	lastRunStats             *RunStats
	qualityScorer            *ResponseQualityScorer
	systemPromptInjector     func() string
	systemPromptLayers       []systemPromptLayer
	turnContextSections      []turnContextSection
	keyedInstrMu             sync.Mutex
	keyedInstr               map[string]keyedInstructionEntry
	keyedInstrSink           KeyedInstructionSink
	keyedInstrSessionID      string
	keyedInstrAudit          []KeyedInstructionAuditLine
	baseSystemPrompt         string
	lastInjectedSystemPrompt string
	stableSystemSections     []string
	pendingTurnContext       []string
	harnessFPLast            string
	temporalAnchor           time.Time
	onVerifyProgress         func(text string)
	onVerifyResult           func(VerifyResult)
	onToolProgress           func(toolID, toolName, output string)
	onToolProgressLines      func(toolID string, lines int)
	midTool                  midToolInterruptState
	mu                       sync.RWMutex
}
type providerAwareContextManager interface {
	SetProvider(provider.Provider)
}
type usageAwareContextManager interface {
	RecordUsage(provider.TokenUsage)
}
type usageEmitterContextManager interface {
	SetUsageHandler(func(provider.TokenUsage))
}
type todoPathAwareContextManager interface {
	SetTodoFilePath(path string)
}
type modeAwarePolicy interface {
	Mode() permission.PermissionMode
}

// defaultContextWindow is the legacy fallback used when the provider does
// not expose model metadata or the model is not in the known-window table.
const defaultContextWindow = 128000

// initialContextWindow derives the context manager window from provider
// model metadata instead of hardcoding it (#5002): a smaller real endpoint
// window previously let auto-compact fire too late, so runs hit the raw
// overflow error first. Falls back to defaultContextWindow when the
// provider lacks model metadata or the model is unknown.
func initialContextWindow(p provider.Provider) int {
	mp, ok := p.(provider.ModelNameProvider)
	if !ok {
		return defaultContextWindow
	}
	model := mp.ModelName()
	if model == "" {
		return defaultContextWindow
	}
	if w := config.LookupSyncedContextWindow(model); w > 0 {
		// #5123: the weekly models.dev sync table is the single source
		// of truth - consult it BEFORE the hand-maintained static table
		// so new model generations stop rotting the cold-start fallback.
		return w
	}
	if w := provider.LookupKnownModelContextWindow(model); w > 0 {
		return w
	}
	return defaultContextWindow
}

func NewAgent(p provider.Provider, tools *tool.Registry, systemPrompt string, maxIter int) *Agent {
	ctx, cancel := context.WithCancel(context.Background())
	a := &Agent{
		provider:             p,
		tools:                tools,
		maxIter:              maxIter,
		contextManager:       ctxpkg.NewManager(initialContextWindow(p)),
		projectMemory:        make(map[string]struct{}),
		baseSystemPrompt:     systemPrompt,
		stableSystemSections: []string{},
		shutdownCtx:          ctx,
		shutdownCancel:       cancel,
		overseer:             newOverseerState(),
		repetition:           newRepetitionTracker(),
		speculator:           newSpeculator(),
		toolMemo:             newToolMemo(),
		confidence:           newConfidenceState(),
		selfModel:            nil, // lazily bound in SetWorkingDir (#5498: cwd != workspace)
		toolCallBudget:       newToolCallBudget(),
		latencyTracker:       NewLatencyTracker(),
		commandCache:         newCommandCache(),

		toolSearch:             newToolSearchState(),
		errorClassifier:        NewErrorClassifier(),
		testFails:              newTestFailCollector(),
		planner:                newPlanState(),
		falsePremise:           newFalsePremiseState(),
		driftRecurrence:        newDriftRecurrenceState(),
		exportGuard:            newExportGuardState(),
		hubPackageGuard:        newHubPackageState(),
		branchGuard:            newBranchGuardState(),
		destructiveGuard:       newGitDestructiveState(),
		turnImpact:             newTurnImpactRecorder(),
		errorBudget:            newErrorBudget(),
		approvalMemory:         permission.NewApprovalMemory(),
		askThrottle:            permission.NewAskThrottle(),
		crossDetectorConsensus: newConsensusState(),
		taintInfluence:         newTaintInfluenceState(),
		exfilChain:             newExfilChainState(),
		fulfillmentGate:        newFulfillmentGateState(),
		ambiguityPoint:         newAmbiguityPointState(),
		planDrift:              newPlanDriftState(),
		unverifiedClaim:        newUnverifiedClaimState(),
		companionGuard:         newCompanionGuardState(),
		mergeGate:              newMergeGateState(),
		specGaming:             newSpecGamingState(),
		scopeNarrow:            newScopeNarrowState(),
		complexityGate:         newComplexityGateState(),
		changeReconcile:        newChangeReconcileState(),
		docDrift:               newDocDriftState(),
		diffSummary:            newDiffSummaryState(),
		goalFinish:             newGoalFinishState(),
		oversightTriage:        newOversightTriageState(),
		autonomyDial:           newAutonomyDialState(),
		guidanceStats:          guidanceRunStats{},
		guidanceHints:          map[string]guidanceHintRec{},
		commitHint:             newCommitHintState(),
		draftPRHint:            newDraftPRHintState(),
		staleReview:            newStaleReviewState(),
		verifyRegression:       newVerifyRegressionState(),
		selfCorrectionGate:     newSelfCorrectionGateState(),
		lastGoodCheckpoint:     newLastGoodCheckpoint(),
		refusalRules:           newRefusalRuleStore(),
		sessionTimeout:         newSessionTimeoutState(0),
		transientRetryBudget:   maxTransientRetryBudgetPerRun,
		mutateLedger:           newMutatingLedger(),
		cacheEffMonitor:        newCacheEffMonitor(),
		buildIdempot:           newBuildIdempotencyState(),
		cfDep:                  newCFDepState(),
		serialRead:             newSerialReadState(),
		outcomeMisattrib:       newOutcomeMisattribState(),
		reasoningRedund:        newReasoningRedundancyState(),
		causalAttribution:      newCausalAttributionState(),
		selfMod:                newSelfModState(),
		editCoverage:           newEditCoverageState(),
		toolEff:                newToolEffTracker(),
		usageHints:             newToolUsageHintStore(),
		bgVerifyJobs:           newBgVerifyRegistry(),
		phantomVerify:          newPhantomVerifyState(),
		reproducerLifecycle:    newReproducerLifecycleState(),
		truncClaim:             newTruncClaimState(),
		outputOffload:          newOutputOffloader(),
		circularReasoning:      newCircularReasoningState(),
		contradiction:          newContradictionState(),
		reverify:               newReverifyState(),
		actionHedging:          newActionHedgingState(),
		scopeCreep:             newScopeCreepState(),
		prematureAbstr:         newPrematureAbstrState(),
		capBoundary:            newCapabilityBoundaryState(),
		planAbandon:            newPlanAbandonState(),
		compoundedUncert:       newCompoundedUncertaintyState(),
		spiralState:            newSpiralHallucinationState(),
		trajectoryHealth:       newTrajectoryHealthState(),
		tokenWasteBudget:       newTokenWasteBudgetState(),
		mindlessAction:         newMindlessActionState(),
		termGuard:              newPrematureTerminationGuard(),
		askQualityGate:         newAskQualityGateState(),
		giveupRevert:           &giveupRevertState{},

		crossFileImpact:    newCrossFileImpactState(),
		diskSpace:          newDiskSpaceState(),
		successDeclare:     newSuccessDeclareState(),
		criteriaDrift:      newCriteriaDriftState(),
		reasonAction:       newReasonActionState(),
		inputUnderspec:     newInputUnderspecState(),
		qualityScorer:      NewResponseQualityScorer(100),
		trajIntel:          newTrajIntelState(),
		integrationMonitor: newIntegrationState(),
		toolTargetMismatch: newToolTargetState(),
		toolTape:           newToolTapeState(),
		auditLedger:        newAuditLedgerState(),
	}

	a.memoryTool = newMemoryToolState()

	if tools != nil {

		// Share the registry's code index so edits made through this agent
		// MarkDirty it. Before this only the TUI called SetCodeIndexManager, so
		// headless / daemon / ACP / A2A agents never invalidated the index and
		// code_search went stale until the 5-minute periodic scan.
		a.codeIndex = tools.CodeIndex()
		if rcTool, ok := tools.Get("run_command"); ok {
			if rc, ok := rcTool.(*tool.RunCommand); ok {
				rc.OmittedOutputSpiller = func(source, omitted string) string {

					if path := a.outputOffload.spill("run_command", omitted); path != "" {
						return fmt.Sprintf(
							"\n[Omitted middle section (%s) saved to: %s - head and tail are shown above; use read_file with offset/limit or grep on that path to recover the omitted lines.]",
							formatBytes(len(omitted)), path,
						)
					}
					return ""
				}
			}
		}
	}
	a.syncContextManagerProviderLocked()
	a.syncContextManagerUsageHandlerLocked()
	a.syncContextManagerTodoPathLocked()
	a.registerPostCompactNote()

	// The session's refusal rules reach the model as a block on the tail of a
	// user turn, attached only when they change (#5807).
	a.AddTurnContextSection(refusalRulesSectionName, a.renderRefusalRulesTail)
	if systemPrompt != "" {
		a.contextManager.Add(provider.Message{
			Role:    "system",
			Content: []provider.ContentBlock{{Type: "text", Text: systemPrompt}},
		})
	}
	return a
}

func (a *Agent) SetProbeKey(key string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.probeKey = key
}

func (a *Agent) SetPermissionPolicy(policy permission.PermissionPolicy) {
	a.mu.Lock()
	defer a.mu.Unlock()

	oldMode := permission.SupervisedMode
	if mp, ok := a.policy.(modeAwarePolicy); ok {
		oldMode = mp.Mode()
	}
	newMode := permission.SupervisedMode
	if mp, ok := policy.(modeAwarePolicy); ok {
		newMode = mp.Mode()
	}

	if newMode != oldMode {
		a.autonomyDial.reset()
	}

	if newMode.IsCruiseMode() && !oldMode.IsCruiseMode() {
		a.setAutopilotGoalLocked("")
		a.autopilotGoalAsked = false
		a.autopilotGoalSet = false
		a.autopilotToolEnd = nil
	}

	if oldMode.IsCruiseMode() && !newMode.IsCruiseMode() {
		a.setAutopilotGoalLocked("")
		a.autopilotGoalAsked = false
		a.autopilotGoalSet = false
		a.autopilotToolEnd = nil
	}
	a.policy = policy
}

func (a *Agent) SetUsageHandler(fn func(usage provider.TokenUsage)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onUsage = fn
	a.syncContextManagerUsageHandlerLocked()
}

func (a *Agent) SetMetricHandler(fn func(metrics.MetricEvent)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onMetric = fn
}

func (a *Agent) SetRunResultHandler(fn func(error)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if fn == nil {
		a.onRunResult = nil
		return
	}
	a.onRunResult = func(_ []provider.ContentBlock, err error) {
		fn(err)
	}
}

func (a *Agent) SetRunHealthHandler(fn func(error)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onRunHealth = fn
}

func (a *Agent) SetSystemPromptInjector(fn func() string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.systemPromptInjector = fn
}

type systemPromptLayer struct {
	name string
	fn   func() string
}

func (a *Agent) AddSystemPromptLayer(name string, fn func() string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.systemPromptLayers {
		if a.systemPromptLayers[i].name == name {
			a.systemPromptLayers[i].fn = fn
			return
		}
	}
	a.systemPromptLayers = append(a.systemPromptLayers, systemPromptLayer{name: name, fn: fn})
}

// turnContextSection is a per-turn context block that rides the volatile tail
// only when its rendered text changes. For state that is live but rarely
// differs from one turn to the next (the shared-workspace roster), this keeps
// it out of the cached system head without paying a tail block on every turn.
type turnContextSection struct {
	name string
	fn   func() string
	last string
}

// AddTurnContextSection registers a named section provider for the volatile
// tail. The provider is called once per turn; its output is attached to the new
// user turn only when it differs from the last attached text. Re-registering the
// same name replaces the provider and keeps the last-attached text, so an
// unchanged block is still not re-sent.
func (a *Agent) AddTurnContextSection(name string, fn func() string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.turnContextSections {
		if a.turnContextSections[i].name == name {
			a.turnContextSections[i].fn = fn
			return
		}
	}
	a.turnContextSections = append(a.turnContextSections, turnContextSection{name: name, fn: fn})
}

func (a *Agent) SetVerifyCallbacks(progress func(string), result func(VerifyResult)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onVerifyProgress = progress
	a.onVerifyResult = result
}

func (a *Agent) SetToolProgressCallback(fn func(toolID, toolName, output string)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onToolProgress = fn
}

// SetToolProgressLinesCallback registers the sink for streaming producers'
// cumulative line counts (tool.ToolProgressLinesFunc): the text callback's
// window is bounded, this count is not. Optional - without it the producer
// still emits text windows; a consumer that shows "N lines since X" sets both.
func (a *Agent) SetToolProgressLinesCallback(fn func(toolID string, lines int)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onToolProgressLines = fn
}

func (a *Agent) SetApprovalHandler(fn ApprovalFunc) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onApproval = fn
}

func (a *Agent) ApprovalHandler() ApprovalFunc {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.onApproval
}

func (a *Agent) SetInterruptionHandler(fn func() []provider.ContentBlock) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onInterrupt = fn
}

func (a *Agent) PermissionPolicy() permission.PermissionPolicy {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.policy
}

func (a *Agent) Close() {

	a.mu.Lock()
	alreadyEnded := a.sessionEndFired
	a.sessionEndFired = true
	endHookCfg := a.hookConfig
	endWorkDir := a.workingDir
	endSessionID := a.sessionID
	a.mu.Unlock()
	if !alreadyEnded && len(endHookCfg.OnSessionEnd) > 0 {
		res := hooks.RunSessionEndHooks(endHookCfg, hooks.HookEnv{
			Event:            hooks.EventOnSessionEnd,
			SessionID:        endSessionID,
			Workspace:        endWorkDir,
			WorkingDir:       endWorkDir,
			SessionEndReason: "exit",
		})
		if res.Err != nil {
			debug.Log("agent", "on_session_end hook error: %v", res.Err)
		}
	}
	a.CancelPreCompact()

	// Budget state lives on the Agent (no package registry to clean up any
	// more); drop the references so a Closed Agent kept alive by a caller
	// does not hold on to it.
	a.budgetMu.Lock()
	a.sessionTimeBudgetStatePtr = nil
	a.sessionTokenBudgetState = nil
	a.sessionCostLimitState = nil
	a.budgetMu.Unlock()
	if a.shutdownCancel != nil {
		a.shutdownCancel()
	}
}

func (a *Agent) SetContextManager(cm ctxpkg.ContextManager) {

	a.CancelPreCompact()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.contextManager = cm
	a.syncContextManagerProviderLocked()
	a.syncContextManagerUsageHandlerLocked()
	a.syncContextManagerTodoPathLocked()
	a.syncContextManagerPostCompactNoteLocked()
}

func (a *Agent) AddMessage(msg provider.Message) {
	a.contextManager.Add(msg)
}

// AppendStableSystemSection adds text to the stable system head. #5892
// round-2: project-memory hints used to be AddMessage'd as system-role
// messages - on an empty message list that lands at the head position as
// a BARE system message, which the first canonical assembly then rewrote
// (one full prefix invalidation per agent lifetime, main agent and every
// sub-agent/teammate alike). Routing stable content through the assembly
// path keeps a single head writer.
func (a *Agent) AppendStableSystemSection(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	a.mu.Lock()
	a.stableSystemSections = append(a.stableSystemSections, text)
	a.lastInjectedSystemPrompt = ""
	a.mu.Unlock()
}

func (a *Agent) ReconcileToolCalls() bool {
	if a.contextManager == nil {
		return false
	}
	return a.contextManager.ReconcileToolCalls()
}

func (a *Agent) RemoveLastUserMessage() bool {
	if a.contextManager == nil {
		return false
	}
	return a.contextManager.RemoveLastUserMessage()
}

func (a *Agent) SetProjectMemoryFiles(files []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.projectMemory == nil {
		a.projectMemory = make(map[string]struct{}, len(files))
	}
	for _, file := range files {
		if normalized := normalizeProjectMemoryPath(file, a.workingDir); normalized != "" {
			a.projectMemory[normalized] = struct{}{}
		}
	}
}
func (a *Agent) ProjectMemoryFiles() []string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	files := make([]string, 0, len(a.projectMemory))
	for file := range a.projectMemory {
		files = append(files, file)
	}
	slices.Sort(files)
	return files
}

func (a *Agent) Messages() []provider.Message {
	return a.contextManager.Messages()
}

func (a *Agent) AddedSinceRunStart() []provider.Message {
	if cm, ok := a.contextManager.(*ctxpkg.Manager); ok {
		return cm.AddedSinceRunStart()
	}
	return nil
}

func (a *Agent) StartRunTracking() {
	if cm, ok := a.contextManager.(*ctxpkg.Manager); ok {
		cm.StartRunTracking()
	}
}

func (a *Agent) SetProvider(p provider.Provider) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.provider = p

	a.serverToolSearch = false
	a.syncContextManagerProviderLocked()
	// Keep the sticky-routing key bound to the session on the new provider
	// as well: SetSessionID only set it on the provider that was current at
	// the time, so a model switch or a session provider swap silently
	// dropped it (see docs/design/prompt-prefix-cache.md).
	if a.sessionID != "" {
		if pcs, ok := p.(provider.PromptCacheKeySetter); ok {
			pcs.SetPromptCacheKey("ggcode-" + a.sessionID)
		}
	}
}
func (a *Agent) Provider() provider.Provider {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.provider
}

// RetireProvider records a provider that was this agent's provider and has
// been, or is about to be, replaced by SetProvider while something else may
// still run on it: a sub-agent spawned before a model switch keeps the
// provider it was started with (internal/tool/spawn_agent.go captures the
// parent's provider at spawn and runs the child on it), so the superseded
// provider's resources cannot be released at the switch. The agent keeps the
// reference so the owner that tears it down can release them once nothing
// runs on them (agentruntime.CloseLLMTape releases the record tape). Nil, the
// current provider and a duplicate are ignored.
func (a *Agent) RetireProvider(p provider.Provider) {
	if p == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if p == a.provider {
		return
	}
	for _, r := range a.retiredProviders {
		if r == p {
			return
		}
	}
	a.retiredProviders = append(a.retiredProviders, p)
}

// TakeRetiredProviders returns the providers RetireProvider recorded, oldest
// first, and clears the record: the caller takes over their release.
func (a *Agent) TakeRetiredProviders() []provider.Provider {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := a.retiredProviders
	a.retiredProviders = nil
	return out
}

func (a *Agent) SetReasoningEffort(effort string) bool {
	return a.setReasoningEffortInternal(effort)
}

func (a *Agent) setReasoningEffortInternal(effort string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := a.provider.(provider.ReasoningEffortProvider)
	if !ok {
		return false
	}
	p.SetReasoningEffort(effort)
	return true
}
func (a *Agent) ReasoningEffort() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := a.provider.(provider.ReasoningEffortProvider)
	if !ok {
		return ""
	}
	return p.ReasoningEffort()
}

func (a *Agent) SetToolChoice(choice string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := a.provider.(provider.ToolChoiceProvider)
	if !ok {
		return false
	}
	p.SetToolChoice(choice)
	return true
}
func (a *Agent) ToolChoice() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := a.provider.(provider.ToolChoiceProvider)
	if !ok {
		return ""
	}
	return p.ToolChoice()
}

func (a *Agent) ToolRegistry() *tool.Registry {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.tools
}

func (a *Agent) SystemPrompt() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	msgs := a.contextManager.Messages()
	for _, m := range msgs {
		if m.Role == "system" {
			var parts []string
			for _, c := range m.Content {
				if c.Type == "text" {
					parts = append(parts, c.Text)
				}
			}
			return strings.Join(parts, "\n")
		}
	}
	return ""
}

func (a *Agent) MemoryToolEnabled() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.memoryTool != nil && a.memoryTool.enabled
}

func (a *Agent) SetMemoryToolEnabled(v bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.memoryTool != nil {
		a.memoryTool.enabled = v
	}
}

func (a *Agent) SetSupportsVision(v bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.supportsVision = v
}
func (a *Agent) SupportsVision() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.supportsVision
}
func (a *Agent) ContextManager() ctxpkg.ContextManager {
	return a.contextManager
}

func (a *Agent) UpdateSystemPrompt(text string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.baseSystemPrompt = text
	a.lastInjectedSystemPrompt = ""
	// #5892 drift finding: do NOT write the head directly here. This path
	// used to bypass the stable-head assembly (temporal anchor + headParts),
	// so the head oscillated between bare-base and assembled forms - each
	// UpdateSystemPrompt call invalidated the whole cached prefix twice
	// (bare write, then re-assembly on the next run). Pure invalidation is
	// enough: the next run's maybeInjectStableSystemHead reassembles from
	// the updated base through the single canonical write path.
}
func (a *Agent) syncContextManagerProviderLocked() {
	if cm, ok := a.contextManager.(providerAwareContextManager); ok {
		cm.SetProvider(a.provider)
	}
}
func (a *Agent) syncContextManagerUsageHandlerLocked() {
	if cm, ok := a.contextManager.(usageEmitterContextManager); ok {
		cm.SetUsageHandler(a.onUsage)
	}
}
func (a *Agent) syncContextManagerUsage(usage provider.TokenUsage) {
	if cm, ok := a.contextManager.(usageAwareContextManager); ok {
		if debug.IsVerbose("agent") {
			debug.Log("agent", "syncUsage: input=%d output=%d", usage.InputTokens, usage.OutputTokens)
		}
		cm.RecordUsage(usage)
	}
}

func (a *Agent) SetCheckpointManager(m *checkpoint.Manager) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.checkpoints = m

	// Keep provenance tools (why) resolvable: mirror the manager onto the
	// registry the same way sessionidx is attached.
	if a.tools != nil {
		a.tools.SetCheckpoints(m)
	}
}

func (a *Agent) CheckpointManager() *checkpoint.Manager {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.checkpoints
}

// SetCheckpointRecordSink makes m the manager this agent's edits record in
// when it owns no checkpoint manager (see checkpointRecordSink). The factories
// that build a child from a parent call it through InheritCheckpointRecordSink;
// nil clears the sink.
func (a *Agent) SetCheckpointRecordSink(m *checkpoint.Manager) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.checkpointRecordSink = m
}

// InheritCheckpointRecordSink makes this agent a child of parent for checkpoint
// recording: its edits land on the parent's undo_edit stack when the child has
// no manager of its own (#6377 follow-up - before the saver was scoped to the
// acting agent, a child's writes reached the parent's stack through the global
// hook). The child gains no undo rights over that stack, and a child that owns
// a manager keeps recording in it. A nil parent, or one without a manager,
// leaves the child untouched.
func (a *Agent) InheritCheckpointRecordSink(parent *Agent) {
	if a == nil || parent == nil {
		return
	}
	if m := parent.CheckpointManager(); m != nil {
		a.SetCheckpointRecordSink(m)
	}
}

func (a *Agent) LastRunStats() *RunStats {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.lastRunStats
}

func (a *Agent) InvalidateToolCaches() {
	a.speculator.invalidateCache()
	a.toolMemo.invalidateTTLBased()
	a.commandCache.invalidate()
}

func (a *Agent) SetCodeIndexManager(m *tool.CodeIndexManager) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.codeIndex = m
}

func (a *Agent) CodeIndexManager() *tool.CodeIndexManager {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.codeIndex
}

func (a *Agent) SetDiffConfirm(fn DiffConfirmFunc) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.diffConfirm = fn
}

func (a *Agent) SetHookConfig(cfg hooks.HookConfig) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.hookConfig = cfg
}

func (a *Agent) SetSessionTokenBudget(budget int64) {
	a.mu.Lock()
	defer a.mu.Unlock()

	setAgentSessionTokenBudget(a, budget)
}

func (a *Agent) SetSessionTimeBudget(budget time.Duration) {
	setAgentSessionTimeBudget(a, budget)
}

func (a *Agent) SetToolCallBudget(budget int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.toolCallBudget.SetBudget(budget)
}

func (a *Agent) SetSessionTimeout(timeout time.Duration) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sessionTimeout.timeout = timeout
}

func (a *Agent) GetHookConfig() hooks.HookConfig {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.hookConfig
}

func (a *Agent) SetCheckpointHandler(fn func(summaryMsgID, lastMsgID string, tokenCount int)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onCheckpoint = fn
}

func (a *Agent) SetPersistHandler(fn func(msg provider.Message)) {
	if m, ok := a.contextManager.(*ctxpkg.Manager); ok {
		m.SetPersistHandler(fn)
	}
}

// SeedContextMessages replays persisted history into the live context
// manager (teammate journal restore, persistent teams #5829). System
// messages are skipped — the system prompt is set at construction and
// replaying it would duplicate. Callers attach any journal persist
// handler AFTER seeding so replayed messages are not re-appended to their
// own journal.
func (a *Agent) SeedContextMessages(msgs []provider.Message) {
	for _, msg := range msgs {
		if msg.Role == "system" {
			continue
		}
		a.contextManager.Add(msg)
	}
}

// SetEarlyCompactRatio forwards an earlier auto-compact trigger ratio to the
// context manager (#5002 gap 2). Sub-agent harnesses use this to schedule
// proactive background compaction at ~70% of the window instead of waiting
// for the ~90% reactive path.
func (a *Agent) SetEarlyCompactRatio(r float64) {
	if m, ok := a.contextManager.(*ctxpkg.Manager); ok {
		m.SetEarlyCompactRatio(r)
	}
}

func (a *Agent) SetWorkingDir(dir string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	dirChanged := a.workingDir != dir
	a.workingDir = dir

	// #5498: both persistent stores were previously pinned to the process
	// working directory ("."), so in ACP/daemon deployments (cwd != workspace)
	// every read/write landed beside the binary. Rebind on workspace change,
	// same pattern as the ledgers above. (The anchor-store half was removed
	// wholesale in #5514.)
	if a.selfModel == nil || a.selfModel.boundDir != dir {
		a.selfModel = LoadSelfModel(SelfModelPath(dir))
		a.selfModel.boundDir = dir
	}

	if dirChanged && a.ruleStore != nil {
		a.resetRuleStoreLocked()
	}
}
func (a *Agent) WorkingDir() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.workingDir
}

// lastToolName reads a.lastTool under a.mu: executeTool writes it under the
// lock (agent_tool.go), and the interrupt snapshot in runStreamEpilogue used
// to read it bare while a cancelled tool call was still in flight.
func (a *Agent) lastToolName() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.lastTool
}

func (a *Agent) SessionID() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.sessionID
}

func (a *Agent) SetSessionID(id string) {

	a.mu.Lock()
	a.sessionID = id
	a.syncContextManagerTodoPathLocked()
	reg := a.tools
	a.mu.Unlock()

	// Bind the session-recall index to this session (own-index ownership).
	if reg != nil {
		if m := reg.SessionIndex(); m != nil {
			safego.Go("agent.setLiveID", func() { m.SetLiveID(id) })
		}
	}

	if pcs, ok := a.Provider().(provider.PromptCacheKeySetter); ok {
		pcs.SetPromptCacheKey("ggcode-" + id)
	}

	if a.tools != nil {
		if t, ok := a.tools.Get("todo_write"); ok {
			if tw, ok := t.(*tool.TodoWrite); ok {
				tw.SetSessionID(id)
			}
		}
	}
}
func (a *Agent) syncContextManagerTodoPathLocked() {
	if cm, ok := a.contextManager.(todoPathAwareContextManager); ok {
		cm.SetTodoFilePath(tool.TodoFilePath(a.sessionID))
	}
}

func (a *Agent) Clear() {
	a.CancelPreCompact()
	a.contextManager.Clear()
	// the conversation that carried the rules is gone: say them again
	a.resetRefusalRulesTail()
}

// OriginHuman marks a run whose text is the user's own words - typed at this
// machine, or at one of its direct prompts (the IDE's, the CLI's). It is what
// lets a turn add to or lift from the persisted refusal ledger. Every other
// turn leaves the ledger alone: a sub-agent's task, a remote peer's request, a
// cron prompt or an expanded skill is not the user refusing anything, and
// taken for it they persisted 30-day blocks on the user's own writes and
// lifted refusals a blocked parent had just been told to respect.
const OriginHuman = "human"

func (a *Agent) RunStream(ctx context.Context, userMsg string, onEvent func(provider.StreamEvent), origin ...string) error {
	content := []provider.ContentBlock{{Type: "text", Text: userMsg}}
	return a.RunStreamWithContent(ctx, content, onEvent, origin...)
}

func userPromptForStatsSafe(content []provider.ContentBlock) string {
	var sb strings.Builder
	for _, b := range content {
		if b.Type == "text" {
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

func estimateToolDefinitionOverhead(defs []provider.ToolDefinition) int {
	total := 0
	for _, d := range defs {
		total += len(d.Name)
		total += len(d.Description)
		total += len(d.Parameters)
	}
	return total / 4
}

func (a *Agent) RunStreamWithContent(ctx context.Context, content []provider.ContentBlock, onEvent func(provider.StreamEvent), origin ...string) (err error) {
	userOrigin := ""
	if len(origin) > 0 {
		userOrigin = origin[0]
	}
	debug.Log("agent", "RunStreamWithContent START content_blocks=%d", len(content))

	a.getUserEditObserver().CheckTurnBoundary()

	defer func() {
		if r := recover(); r != nil {
			path := WriteCrashLog("agent", r)

			if err != nil {
				err = fmt.Errorf("agent run panicked: %v (prior error: %v; stack saved to %s)", r, err, path)
			} else {
				err = fmt.Errorf("agent run panicked: %v (stack saved to %s)", r, path)
			}
		}
	}()

	a.mu.RLock()
	sid := a.sessionID
	a.mu.RUnlock()

	// Carry the session id on the run context so per-session resources
	// resolve from the call (the browser profile, internal/tool/browser.go).
	// Ensure, not Set: a sub-agent's run inherits the spawning session's id
	// through its context and must keep it - otherwise every spawn would get
	// its own profile directory.
	ctx = util.EnsureSessionID(ctx, sid)
	MarkRunning(sid, userPromptForStatsSafe(content), os.Getpid())

	defer maybePersistSpecPatterns(a.speculator)

	a.mu.RLock()
	hookCfg := a.hookConfig
	workDir := a.workingDir
	a.mu.RUnlock()
	// Closure, not a bare `defer f(err)`: defer arguments are evaluated where
	// the defer statement is, so the named return `err` was still nil here and
	// every failed/cancelled run reached on_agent_stop as stop.reason=
	// "completed" (regression from the #5543 extraction).
	defer func() { a.runStreamStopFinalizer(ctx, err, hookCfg, workDir) }()
	rsc, setupErr := a.runStreamSetup(ctx, content, sid, onEvent)
	if setupErr != nil {
		return setupErr
	}
	defer func() {
		a.runStreamEpilogue(ctx, content, err, sid, rsc.runStats, rsc.asyncVerifyStats)
	}()
	msgs, userText, toolDefs, msgErr := a.buildRunTurnContextD1(ctx, content, userOrigin, rsc, onEvent)
	if msgErr != nil {
		return msgErr
	}
	defer a.flushGuidanceStats()
	defer a.routeWeaknessSignals()
	msgs, toolDefs, userText = a.buildRunTurnContextD2(ctx, content, sid, msgs, userText, toolDefs, rsc, onEvent)
	turnCounters := &chatTurnCounters{}
	st := &loopState{detectorContinueBudget: 2}
	err = a.runConversationLoop(ctx, onEvent, sid, rsc.userPromptForStats, toolDefs, rsc.runStats, st, turnCounters)
	return err
}

// dedupKey identifies an in-turn read-only tool call for speculative
// deduplication (tool name + raw args).
type dedupKey struct {
	tool string
	args string
}

// fireSessionStartHooks runs the one-shot session-start hook volley for the
// first turn of a session (startup vs resume detection included) and
// surfaces hook output as a system message. Extracted verbatim from
// RunStreamWithContent (#5521 PR1, mechanical).
func (a *Agent) fireSessionStartHooks(sid string, hookCfg hooks.HookConfig, workDir string, onEvent func(provider.StreamEvent)) error {
	a.mu.Lock()
	firstTurn := !a.sessionStartFired
	a.sessionStartFired = true
	a.mu.Unlock()
	if !firstTurn {
		return nil
	}
	source := "startup"

	if cm, ok := a.contextManager.(*ctxpkg.Manager); ok {
		for _, msg := range cm.Messages() {
			if msg.Role != "system" {
				source = "resume"
				break
			}
		}
	}
	ssRes := hooks.RunSessionStartHooks(hookCfg, hooks.HookEnv{
		Event:         hooks.EventOnSessionStart,
		SessionID:     sid,
		Workspace:     workDir,
		WorkingDir:    workDir,
		SessionSource: source,
	})
	if !ssRes.Allowed {
		onEvent(provider.StreamEvent{
			Type:  provider.StreamEventError,
			Error: fmt.Errorf("%s", ssRes.Output),
		})

		MarkCompleted(sid, false, 0, 0)
		return fmt.Errorf("session start blocked by hook: %s", ssRes.Output)
	}
	if out := strings.TrimSpace(ssRes.Output); out != "" && a.contextManager != nil {
		// #5892 round-3: hook output is session-stable content. Adding it as
		// a system-role message on an empty list landed it at the head
		// position, and the first canonical assembly then rewrote the whole
		// prefix (one invalidation per agent lifetime, every sub-agent
		// included). Ride the assembled head instead.
		a.AppendStableSystemSection("[Session start hooks]\n" + out)
		debug.Log("agent", "injected session-start hook output (%d chars)", len(out))
	}
	return nil
}

// runStreamEpilogue is the deferred end-of-run bookkeeping: stats
// persistence, cancellation classification, reflection/trajectory
// intelligence, perf baseline, run-result callbacks, todo cleanup, async
// verification kick-off and the fallback checkpoint. Extracted verbatim
// from RunStreamWithContent's defer body (#5521 PR1, mechanical).
func (a *Agent) runStreamEpilogue(ctx context.Context, content []provider.ContentBlock, err error, sid string, runStats *RunStats, asyncVerifyStats *RunStats) {
	MarkCompleted(sid, err == nil, runStats.Iterations, len(runStats.FilesEdited))
	runStats.finalize(err)
	a.mu.Lock()
	a.lastRunStats = runStats
	a.mu.Unlock()

	isCancelled := errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, ErrSessionTimeout) || errors.Is(err, ErrSessionBudgetExhausted) ||
		(err == nil && ctx.Err() != nil && (errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded)))
	if !isCancelled {
		a.maybeReflect(runStats)

		a.recordFailureAttribution(runStats)
	} else {
		debug.Log("agent", "skipping reflection/ratchet on cancellation")

		MarkInterrupted(sid, InterruptSnapshot{
			Timestamp:    time.Now(),
			LastTool:     a.lastToolName(),
			Iterations:   runStats.Iterations,
			FilesTouched: len(runStats.FilesEdited),
		})
	}

	if a.trajIntel != nil {
		a.trajIntel.maybeExtractAndPersist(a.WorkingDir(), runStats)

		a.maybeExportTrainingSample(a.WorkingDir(), runStats)
	}

	a.mu.RLock()
	fn := a.onRunResult
	a.mu.RUnlock()
	if fn != nil {
		fn(content, err)
	}

	a.mu.RLock()
	healthFn := a.onRunHealth
	a.mu.RUnlock()
	if healthFn != nil {
		healthFn(err)
	}

	if t, ok := a.tools.Get("todo_write"); ok {
		if tw, ok := t.(*tool.TodoWrite); ok {
			tw.ClearTodos()
		}
	}

	if asyncVerifyStats != nil && err == nil && !isCancelled {
		statsCopy := *asyncVerifyStats
		safego.Go("asyncVerify", func() {
			a.asyncVerify(a.shutdownCtx, &statsCopy)
		})
	}

	a.maybeFallbackCheckpoint()
}

func (a *Agent) injectPendingInterruptions(iter int) (bool, InterruptionKind) {
	if injected, kind := a.flushStagedMidToolInterruptions(iter); injected {
		return injected, kind
	}
	a.mu.RLock()
	fn := a.onInterrupt
	a.mu.RUnlock()
	if fn == nil {
		return false, InterruptionAddition
	}
	blocks := fn()
	if !interruptionBlocksNonBlank(blocks) {
		return false, InterruptionAddition
	}
	kind := classifyInterruption(firstTextBlock(blocks))
	debug.Log("agent", "injecting mid-run user guidance (kind=%s)", kind)

	a.addInterruptionMessage(blocks, kind)
	return true, kind
}

func (a *Agent) emitUsage(usage provider.TokenUsage) {
	a.emitUsageWithSource(usage, "agent")
}
func (a *Agent) emitUsageWithSource(usage provider.TokenUsage, source string) {
	a.mu.Lock()
	fn := a.onUsage
	a.usageSource = source
	a.mu.Unlock()
	if fn != nil {
		fn(usage)
	}
}

func (a *Agent) UsageSource() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.usageSource
}
func (a *Agent) emitMetric(m metrics.MetricEvent) {
	a.mu.RLock()
	fn := a.onMetric
	a.mu.RUnlock()
	if fn != nil {
		fn(m)
	}
}

func (a *Agent) fillCancelledToolResults(pending []provider.ToolCallDelta, results *[]provider.ContentBlock) {
	for _, tc := range pending {
		debug.Log("agent", "Filling cancelled tool_result for tool=%s id=%s", tc.Name, tc.ID)
		*results = append(*results, provider.ToolResultNamedBlock(
			tc.ID, tc.Name,
			"operation cancelled by user",
			true,
		))
	}
	if len(pending) > 0 {
		a.contextManager.Add(provider.Message{
			Role:    "user",
			Content: *results,
		})
	}
}

func hasNonThinkingContent(blocks []provider.ContentBlock) bool {
	for _, b := range blocks {
		switch b.Type {
		case "thinking", "redacted_thinking":
			continue
		case "tool_use":
			return true

		case "server_tool_use", "web_search_tool_result", "web_fetch_tool_result",
			"tool_search_tool_result", "code_execution_tool_result":
			return true
		default:
			if strings.TrimSpace(b.Text) != "" {
				return true
			}
		}
	}
	return false
}

// runStreamStopFinalizer is the stream-stop defer body (hooks fire with
// stop reason classification). Extracted from the inline closure; the
// defer itself stays in RunStreamWithContent at its original position
// (#5543 knife-5, LIFO order untouched).
func (a *Agent) runStreamStopFinalizer(ctx context.Context, err error, hookCfg hooks.HookConfig, workDir string) {
	stopReason := "completed"
	stopError := ""
	if err != nil {
		if errors.Is(err, context.Canceled) {
			stopReason = "cancelled"
		} else {
			stopReason = "error"
			stopError = err.Error()
		}
	}
	hooks.RunAgentStopHooks(hookCfg, hooks.HookEnv{
		Event:      hooks.EventOnAgentStop,
		Workspace:  workDir,
		WorkingDir: workDir,
		StopReason: stopReason,
		StopError:  stopError,
	})

}
