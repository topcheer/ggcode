package swarm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"crypto/rand"
	"encoding/hex"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/task"
)

type AgentFactory func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) AgentRunner

type AgentRunner interface {
	RunStream(ctx context.Context, prompt string, onEvent func(provider.StreamEvent), origin ...string) error
}

type usageHandlerSetter interface {
	SetUsageHandler(func(provider.TokenUsage))
}

// permissionPolicySetter is satisfied by agent runners whose tool
// invocations are permission-gated (AgentRunner wrappers around the main
// Agent). #5464: teammates previously ran tools unguarded while the
// primary agent was permission-gated.
type permissionPolicySetter interface {
	SetPermissionPolicy(permission.PermissionPolicy)
}

type ToolBuilder func(allowedTools []string) interface{}

const swarmStreamBatchInterval = 500 * time.Millisecond

const swarmCancelTimeout = 5 * time.Second

const (
	// staleInProgressTimeout is how long an in_progress task may go without a
	// board update AND without a run event from its working owner before the
	// watchdog reclaims it. A hung agent otherwise holds a claimed task
	// forever: no teammate may re-claim it and the dependent chain stays
	// blocked (workstream 3b). A working teammate that keeps producing
	// events (text, reasoning, tool calls) is not hung, however old its
	// board row is - the row only changes on claim and delivery.
	staleInProgressTimeout = 30 * time.Minute
	// staleScanInterval is the watchdog scan cadence. Deliberately a
	// constant: 3b adds no CLI flag or config knob for liveness.
	staleScanInterval = time.Minute
)

// staleWatchdogTick is staleScanInterval in production. Var so tests can
// shorten the cadence without waiting a minute (same pattern as
// swarmTeardownLoopWait).
var staleWatchdogTick = staleScanInterval

// Reassignment metadata keys written onto a reclaimed board task. They keep
// the handoff auditable: who owned the work, when it was taken back and why
// (shutdown / crash / stale_in_progress).
const (
	metaReassignedFrom = "reassigned_from"
	metaReassignedAt   = "reassigned_at"
	metaReassignReason = "reassign_reason"
)

// Reassign reasons recorded in the task metadata.
const (
	reassignReasonShutdown = "teammate_shutdown"
	reassignReasonCrash    = "teammate_crash"
	reassignReasonStale    = "stale_in_progress"
)

type Manager struct {
	// BoardRoot overrides the on-disk root for team board persistence
	// (#5540). Empty (production default) uses util.ConfigDir(); tests set
	// it to a t.TempDir() so deterministic team IDs cannot collide on the
	// shared path across tests and packages.
	BoardRoot string
	// SessionRoot overrides the directory for teammate session journals
	// (persistent teams P1). Empty (production default) uses the user's
	// sessions dir; tests point it at a t.TempDir().
	SessionRoot string

	// JournalsEnabled gates teammate journal persistence (P1). Production
	// wiring (CLI/TUI + headless runtime) sets it to true; unit tests that
	// do not exercise persistence leave it false so they never touch the
	// user's real sessions directory.
	JournalsEnabled bool

	teams map[string]*Team
	// deletedTeams remembers recently deleted team IDs (bounded, FIFO) so a
	// stale ID surfaces as an actionable error instead of a bare "not found".
	// Observed: a model re-used the args of a teammate_spawn that had worked
	// four hours earlier, after that team was deleted, and batched it with a
	// fresh team_create - three identical failures with no hint.
	deletedTeams   map[string]deletedTeam
	deletedOrder   []string
	provider       provider.Provider
	providerGetter func() provider.Provider
	cfg            config.SwarmConfig

	agentFactory AgentFactory
	toolBuilder  ToolBuilder
	onUpdate     func(Event)
	onUsage      func(provider.TokenUsage)

	// policyGetter supplies the active PermissionPolicy for newly spawned
	// teammates (#5464). Nil = no wiring (teammates keep the factory
	// default); wired call sites (CLI + desktop) always provide it.
	policyGetter func() permission.PermissionPolicy

	// refusalRuleGetter supplies the refusal rules of the session that owns
	// the team, for teammates spawned afterwards: they hold a read-only copy.
	refusalRuleGetter func() (rules []session.RefusalRule, protectedFiles []string)

	results map[string]string

	resultsOrder []string

	workingDir string

	systemPromptBuilder func(name, teamName, teamID, workingDir string) string

	// doneSummarySink receives a teammate's task-completion note when the
	// team leader is not a teammate in this team (the default team's leader
	// is the session agent, not a teammate). The host wires it to the
	// session-scoped leader inbox so the note is not silently dropped. It is
	// a callback rather than a direct tool import to keep swarm free of the
	// tool package's inbox dependency.
	doneSummarySink func(teamID, teammateID, taskID, summary string)

	rootCtx    context.Context
	rootCancel context.CancelFunc
	mu         sync.Mutex
	nextTeamID int

	streamBatchMu   sync.Mutex
	streamTextBuf   map[string]*strings.Builder
	streamRsnBuf    map[string]*strings.Builder
	streamBatchDone chan struct{}
	shutdownOnce    sync.Once

	// staleWatchdogDone closes when the in_progress watchdog goroutine exits
	// (rootCtx cancelled by Shutdown). Tests wait on it to pin teardown.
	staleWatchdogDone chan struct{}

	// persistPending counts in-flight async board snapshots. Shutdown drains
	// it so a write cannot land after teardown returned and race workspace
	// cleanup (the same hazard manifestMu is drained for).
	persistPending atomic.Int64

	// Persistent teams (#5829). #5860 rewrite: the CONFIRMED session id is
	// the single namespace - teams live under swarm/teams/<sessionID>/ and
	// every read/write goes through it. No lease taxonomy, no ownership
	// stamp field, no auto-mint: the directory IS the ownership. sessionID
	// is set once (constructor for resumed sessions, ConfirmSession once
	// for fresh sessions); teams cannot be created before it is confirmed.
	sessionID         atomic.Value // string; set once, read lock-free
	journalMu         sync.Mutex
	journalStoreCache *session.JSONLStore
	manifestMu        sync.Mutex
}

func NewManager(cfg config.SwarmConfig, sessionID string, prov provider.Provider, factory AgentFactory, builder ToolBuilder) *Manager {
	return newManager(cfg, sessionID, prov, nil, factory, builder)
}

func NewManagerWithProviderGetter(cfg config.SwarmConfig, sessionID string, prov provider.Provider, getter func() provider.Provider, factory AgentFactory, builder ToolBuilder) *Manager {
	return newManager(cfg, sessionID, prov, getter, factory, builder)
}

// ConfirmSession sets the confirmed session id exactly once (fresh-session
// path: the id is minted when the first message creates the session). A
// second, DIFFERENT confirmation is a programming error and panics loudly.
func (m *Manager) ConfirmSession(sessionID string) {
	if sessionID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, _ := m.sessionID.Load().(string); cur == sessionID {
		return
	}
	if cur, _ := m.sessionID.Load().(string); cur != "" {
		panic("swarm: session re-confirmed with a different id: " + cur + " -> " + sessionID)
	}
	m.sessionID.Store(sessionID)
}

// RebindSession moves the confirmed session id when the TUI legitimately
// switches sessions (Ctrl+L new session, /session switch). Unlike
// ConfirmSession it does NOT panic on a different id - the caller asserts
// the switch is intentional. Live teammates are expected to be torn down by
// the caller (handleClearChat cancels the swarm before switching); both
// sessions' on-disk namespaces are untouched, this only changes which
// namespace this process addresses next (#5872).
func (m *Manager) RebindSession(sessionID string) {
	if sessionID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, _ := m.sessionID.Load().(string); cur != sessionID {
		debug.Log("swarm", "session rebind: %s -> %s (#5872 session switch)", cur, sessionID)
		m.sessionID.Store(sessionID)
	}
}

// SessionNamespace reads the confirmed session id lock-free: it is set
// exactly once (constructor or ConfirmSession) and never mutated after,
// and taking m.mu here inverted the lock order against Shutdown's
// m.mu -> manifestMu path from a teammate loop (#5860 deadlock pin).
func (m *Manager) SessionNamespace() string {
	v, _ := m.sessionID.Load().(string)
	return v
}

func newManager(cfg config.SwarmConfig, sessionID string, prov provider.Provider, getter func() provider.Provider, factory AgentFactory, builder ToolBuilder) *Manager {
	if sessionID != "" && !validSessionID(sessionID) {
		panic("swarm: invalid session id: " + sessionID)
	}
	// sessionID stored via atomic.Value in the struct literal below
	if cfg.MaxTeammatesPerTeam <= 0 {
		cfg.MaxTeammatesPerTeam = 16
	}

	if cfg.InboxSize <= 0 {
		cfg.InboxSize = 32
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 1 * time.Second
	}
	// NOTE: TeammateEarlyCompactRatio is intentionally NOT defaulted here.
	// The 0.70 default lives in config.DefaultConfig so an explicit
	// teammate_early_compact_ratio: 0 can disable the early trigger
	// (a manager-side zero-default would make that indistinguishable).
	rootCtx, rootCancel := context.WithCancel(context.Background())
	mgr := &Manager{
		teams:             make(map[string]*Team),
		deletedTeams:      make(map[string]deletedTeam),
		provider:          prov,
		providerGetter:    getter,
		cfg:               cfg,
		agentFactory:      factory,
		toolBuilder:       builder,
		results:           make(map[string]string),
		rootCtx:           rootCtx,
		rootCancel:        rootCancel,
		streamTextBuf:     make(map[string]*strings.Builder),
		streamRsnBuf:      make(map[string]*strings.Builder),
		streamBatchDone:   make(chan struct{}),
		staleWatchdogDone: make(chan struct{}),
	}
	if sessionID != "" {
		mgr.sessionID.Store(sessionID)
	}
	mgr.startStaleWatchdog()
	return mgr
}
func (m *Manager) SetUsageHandler(fn func(provider.TokenUsage)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onUsage = fn
}

// SetPermissionPolicyGetter wires the permission-policy source used to
// gate tools on teammates spawned afterwards (#5464). Mirrors the main
// agent path (Agent.SetPermissionPolicy).
func (m *Manager) SetPermissionPolicyGetter(fn func() permission.PermissionPolicy) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.policyGetter = fn
}

// SetRefusalRuleGetter wires the source of the owning session's refusal
// rules for teammates spawned afterwards. Nil = teammates hold none.
func (m *Manager) SetRefusalRuleGetter(fn func() ([]session.RefusalRule, []string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.refusalRuleGetter = fn
}

func (m *Manager) RootContext() context.Context {
	if m.rootCtx == nil {
		return context.Background()
	}
	return m.rootCtx
}

func (m *Manager) Shutdown() {
	m.shutdownOnce.Do(func() {
		close(m.streamBatchDone)
	})
	m.flushStreamBatch()

	// Cancel every teammate and collect the teams to finalize. m.mu is
	// released before the wait below: teammate loops take m.mu, so waiting
	// under it would deadlock.
	m.mu.Lock()
	for _, team := range m.teams {
		team.mu.Lock()
		for _, tm := range team.Teammates {
			if tm.cancel != nil {
				tm.cancel()
			}
			tm.setStatus(TeammateShuttingDown)
		}
		team.mu.Unlock()
	}
	teams := make([]*Team, 0, len(m.teams))
	for _, team := range m.teams {
		teams = append(teams, team)
	}
	m.mu.Unlock()
	if m.rootCancel != nil {
		m.rootCancel()
	}

	// Let the cancelled teammate loops finish their current step before the
	// clean footers are written: a loop that appends after the footer would
	// leave events behind a "clean" marker, and a loop still writing when
	// Shutdown returned raced callers removing the workspace (persistent-team
	// tests hit "TempDir RemoveAll cleanup: directory not empty"). Every
	// teammate's loop closes tm.done on exit, so wait on those channels -
	// bounded, so a wedged agent cannot hang teardown.
	deadline := time.Now().Add(swarmTeardownLoopWait)
	for _, team := range teams {
		for _, tm := range team.listTeammates() {
			waitTeammateLoopDone(tm, deadline)
		}
	}

	// Persistent teams P1: graceful shutdown flushes a clean journal footer
	// for every teammate so RestoreTeam can distinguish clean vs crashed.
	// (Takes no Manager locks; journals use their own store mutex.)
	for _, team := range teams {
		for _, tm := range team.listTeammates() {
			m.flushTeammateFooter(tm, "clean")
		}
	}

	// Drain any in-flight manifest write: a stamp that already passed the
	// rootCtx liveness gate must finish (or be blocked out) before callers
	// proceed to workspace cleanup, or it could recreate a team directory
	// mid-removal. manifestMu is never held while acquiring m.mu, so this
	// cannot deadlock against the lock held here.
	m.manifestMu.Lock()
	m.manifestMu.Unlock()

	// Same hazard for async board snapshots (EmitBoardUpdated): a write that
	// lands after Shutdown returned recreates board.json under a directory
	// the caller is about to remove. Bounded so a wedged filesystem cannot
	// hang teardown.
	drainDeadline := time.Now().Add(swarmTeardownLoopWait)
	for m.persistPending.Load() > 0 && time.Now().Before(drainDeadline) {
		time.Sleep(5 * time.Millisecond)
	}
}

// swarmTeardownLoopWait bounds how long Shutdown / ShutdownTeammate wait for a
// teammate loop. Loops exit on the cancelled context within a poll interval, so
// this only matters for an agent call that ignores cancellation. Var (not
// const) so tests can shorten it.
var swarmTeardownLoopWait = 3 * time.Second

// waitTeammateLoopDone waits until tm's loop goroutine has exited (its done
// channel closed) or the deadline passes, and reports whether it exited.
func waitTeammateLoopDone(tm *Teammate, deadline time.Time) bool {
	tm.mu.Lock()
	done := tm.done
	tm.mu.Unlock()
	if done == nil {
		return true
	}
	select {
	case <-done:
		return true
	default:
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		debug.Log("swarm", "teardown: teammate %s loop still running at the wait deadline", tm.ID)
		return false
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		debug.Log("swarm", "teardown: teammate %s loop still running after %s", tm.ID, remaining)
		return false
	}
}

// startStaleWatchdog runs the periodic in_progress reclaim scan. It stops
// when the manager root context is cancelled (Shutdown): leaving a ticker
// behind would keep touching boards after teardown.
func (m *Manager) startStaleWatchdog() {
	if m == nil || m.rootCtx == nil {
		return
	}
	interval := staleWatchdogTick
	if interval <= 0 {
		interval = staleScanInterval
	}
	safego.Go("swarm.staleWatchdog", func() {
		defer close(m.staleWatchdogDone)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				// A tick that raced the shutdown must not start a scan that
				// could enqueue a board write after teardown.
				if m.rootCtx.Err() != nil {
					return
				}
				m.scanStaleInProgressTasks(time.Now())
			case <-m.rootCtx.Done():
				return
			}
		}
	})
}

// scanStaleInProgressTasks reclaims in_progress board tasks that can no
// longer make progress: their owner is not a working teammate (idle,
// shutting down, gone) or the task has not been updated for longer than
// staleInProgressTimeout. Candidate status changes go through the board's
// ExpectedStatus CAS so a task that finished (or moved to review) between
// the scan and the write is never clobbered. Non-in_progress statuses are
// never touched. Returns the number of tasks rolled back.
func (m *Manager) scanStaleInProgressTasks(now time.Time) int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	teams := make([]*Team, 0, len(m.teams))
	for _, team := range m.teams {
		teams = append(teams, team)
	}
	m.mu.Unlock()

	reaped := 0
	for _, team := range teams {
		board := m.GetTaskManager(team.ID)
		if board == nil {
			continue
		}
		cutoff := now.Add(-staleInProgressTimeout)
		var reapedIDs []string
		for _, tk := range board.List() {
			if tk.Status != task.StatusInProgress {
				continue
			}
			// Protected: a WORKING owner whose task row is fresh, or whose
			// heartbeat is fresh. The board row only changes on claim/delivery,
			// so a task that has been streaming text, reasoning or tool traffic
			// for an hour is not hung - reclaiming it would run it twice and
			// drop the first delivery. The hung agent this watchdog exists for
			// produces no events; an idle, shutting-down or unknown owner is
			// reclaimed whatever the row says (it abandoned the task).
			if m.teammateWorking(team, tk.Owner) && (tk.UpdatedAt.After(cutoff) || m.teammateHeartbeatFresh(team, tk.Owner, cutoff)) {
				continue
			}
			meta := map[string]string{
				metaReassignReason: reassignReasonStale,
				metaReassignedAt:   now.UTC().Format(time.RFC3339),
			}
			if tk.Owner != "" {
				meta[metaReassignedFrom] = tk.Owner
				// A direct-assigned task keeps assignee=tm-X metadata; the
				// idle claimer skips non-matching assignees, so clearing it
				// is what makes the task claimable again.
				meta["assignee"] = ""
			}
			expected := task.StatusInProgress
			pending := task.StatusPending
			owner := ""
			if _, err := board.Update(tk.ID, task.UpdateOptions{
				ExpectedStatus: &expected,
				Status:         &pending,
				Owner:          &owner,
				Metadata:       meta,
			}); err != nil {
				// Status changed underneath us (completion / review) or the
				// board rejected the write; leave it alone and log.
				debug.Log("swarm", "stale watchdog: reclaim of task %s skipped: %v", tk.ID, err)
				continue
			}
			debug.Log("swarm", "stale watchdog: task %s reclaimed from owner %q (team %s)", tk.ID, tk.Owner, team.ID)
			reaped++
			reapedIDs = append(reapedIDs, tk.ID)
		}
		if len(reapedIDs) == 0 {
			continue
		}
		m.EmitBoardUpdated(team.ID)
		m.NotifyLeader(team.ID, strings.Join(reapedIDs, ", "), fmt.Sprintf(
			"[liveness] stale in_progress: %d task(s) rolled back to pending (reason=%s): %s. They are claimable again; re-dispatch or review the board.",
			len(reapedIDs), reassignReasonStale, strings.Join(reapedIDs, ", ")))
	}
	return reaped
}

// teammateWorking reports whether tmID is a live teammate of team whose
// status is working.
func (m *Manager) teammateWorking(team *Team, tmID string) bool {
	if team == nil || tmID == "" {
		return false
	}
	tm, ok := team.getTeammate(tmID)
	if !ok {
		return false
	}
	return tm.getStatus() == TeammateWorking
}

// teammateHeartbeatFresh reports whether tmID's heartbeat (LastActiveAt,
// stamped on message-loop activity and on every run event) is not older than
// cutoff. Callers pair it with teammateWorking: an idle or shutting-down
// owner is not protected by a recent heartbeat.
func (m *Manager) teammateHeartbeatFresh(team *Team, tmID string, cutoff time.Time) bool {
	if team == nil || tmID == "" {
		return false
	}
	tm, ok := team.getTeammate(tmID)
	if !ok {
		return false
	}
	return tm.lastActive().After(cutoff)
}

// reassignTeammateTasks rolls every task the given teammate still owns and
// that cannot finish without it back to pending with the owner cleared:
// pending (including rework parked with review_state=changes_requested),
// in_progress and changes_requested. pending_review deliveries stay for
// leader review - the work is done and only a verdict is missing. Callers
// must invoke this only after the teammate is stopped/crashed, so the task
// cannot be reclaimed while it is still being worked. Every write is
// CAS-guarded by the observed status; a task that moved (e.g. to
// pending_review) is left untouched. Returns the number reassigned and
// emits one board update + leader notification when anything changed.
func (m *Manager) reassignTeammateTasks(teamID, teammateID, reason string) int {
	if m == nil || teamID == "" || teammateID == "" {
		return 0
	}
	board := m.GetTaskManager(teamID)
	if board == nil {
		return 0
	}
	now := time.Now().UTC().Format(time.RFC3339)
	var reassignedIDs []string
	for _, tk := range board.List() {
		if tk.Owner != teammateID || !reassignableForLiveness(tk.Status) {
			continue
		}
		meta := map[string]string{
			metaReassignedFrom: teammateID,
			metaReassignedAt:   now,
			metaReassignReason: reason,
			// See scanStaleInProgressTasks: a stale assignee marker would
			// keep the pending task invisible to every other claimer.
			"assignee": "",
		}
		expected := tk.Status
		pending := task.StatusPending
		owner := ""
		if _, err := board.Update(tk.ID, task.UpdateOptions{
			ExpectedStatus: &expected,
			Status:         &pending,
			Owner:          &owner,
			Metadata:       meta,
		}); err != nil {
			debug.Log("swarm", "reassign %s of task %s from %s skipped: %v", reason, tk.ID, teammateID, err)
			continue
		}
		debug.Log("swarm", "reassigned task %s from %s (%s, team %s)", tk.ID, teammateID, reason, teamID)
		reassignedIDs = append(reassignedIDs, tk.ID)
	}
	if len(reassignedIDs) == 0 {
		return 0
	}
	m.EmitBoardUpdated(teamID)
	m.NotifyLeader(teamID, strings.Join(reassignedIDs, ", "), fmt.Sprintf(
		"[liveness] teammate %s is gone (%s): %d task(s) rolled back to pending and unowned: %s. They are claimable again; re-dispatch or take them over.",
		teammateID, reason, len(reassignedIDs), strings.Join(reassignedIDs, ", ")))
	return len(reassignedIDs)
}

// reassignableForLiveness reports whether work in status can be taken away
// from a gone owner. pending (queued or parked for rework), in_progress and
// the explicit changes_requested status are; pending_review is a finished
// delivery awaiting a verdict and accepted statuses are done.
func reassignableForLiveness(status task.TaskStatus) bool {
	switch status {
	case task.StatusPending, task.StatusInProgress, task.StatusChangesRequested:
		return true
	default:
		return false
	}
}

// NotifyLeader delivers a board-liveness note to the team leader. A
// teammate leader receives it in its inbox; when the leader is the session
// agent (or no longer a team member) the note goes through the configured
// done-summary sink (the session leader inbox) instead of being dropped.
// Notification is best-effort: reassignment/parking must not fail because
// the leader is unreachable.
func (m *Manager) NotifyLeader(teamID, taskID, summary string) {
	if m == nil || teamID == "" || strings.TrimSpace(summary) == "" {
		return
	}
	m.mu.Lock()
	team, ok := m.teams[teamID]
	m.mu.Unlock()
	if !ok {
		return
	}
	line := firstResultLine(summary)
	if line == "" {
		line = "swarm board update"
	}
	if leaderID := team.LeaderID; leaderID != "" {
		if _, isTeammate := team.getTeammate(leaderID); isTeammate {
			if err := m.SendToTeammate(teamID, leaderID, MailMessage{
				From:    "swarm",
				Content: summary,
				Summary: line,
				Type:    "message",
			}); err == nil {
				return
			} else {
				debug.Log("swarm", "leader notify for team %s to %s not delivered: %v", teamID, leaderID, err)
			}
		}
	}
	if !m.deliverDoneSummaryToSink(teamID, "swarm", taskID, summary) {
		debug.Log("swarm", "leader notify for team %s dropped: no teammate leader and no leader-inbox sink wired", teamID)
	}
}

func (m *Manager) CreateTeam(name, leaderID string) TeamSnapshot {
	// #5829: random collision-checked team ID (team-<6hex>). Display Name
	// stays human-readable. A fresh CreateTeam NEVER lands on an existing
	// directory — inheriting a foreign (even dead) board is an explicit
	// RestoreTeam decision, never an accident.
	id := m.newTeamID()

	team := &Team{
		ID:        id,
		Name:      name,
		LeaderID:  leaderID,
		Teammates: make(map[string]*Teammate),
		Tasks:     nil,
		CreatedAt: time.Now(),
	}

	m.mu.Lock()
	m.teams[id] = team
	m.mu.Unlock()

	// P0: own the directory from birth. P2: persist the manifest so the
	// #5860: no session confirmed yet (fresh session before its first
	// message) = teams cannot be created. Loud, not silent.
	if m.SessionNamespace() == "" {
		panic("swarm: team_create before the session was confirmed")
	}
	if err := m.writeManifest(id, &TeamManifest{
		TeamID:    id,
		Name:      name,
		LeaderID:  leaderID,
		CreatedAt: team.CreatedAt,
		Teammates: []ManifestTeammate{},
	}); err != nil {
		debug.Log("swarm", "manifest write for %s failed: %v", id, err)
	}

	m.emit(Event{Type: "team_created", TeamID: id, Timestamp: time.Now()})
	return team.snapshot()
}

// teamDisplayName returns the human-readable team Name for teamID, or ""
// when the team is unknown (deleted, or never created in this process).
func (m *Manager) teamDisplayName(teamID string) string {
	m.mu.Lock()
	team, ok := m.teams[teamID]
	m.mu.Unlock()
	if !ok || team == nil {
		return ""
	}
	return team.Name
}

func (m *Manager) DeleteTeam(teamID string) error {
	m.mu.Lock()
	team, ok := m.teams[teamID]
	if !ok {
		m.mu.Unlock()
		return m.TeamNotFoundErr(teamID)
	}
	teamName := team.Name

	var doneChs []<-chan struct{}
	team.mu.Lock()
	for _, tm := range team.Teammates {
		tm.mu.Lock()
		if tm.cancel != nil {
			tm.cancel()
		}

		tm.Status = TeammateShuttingDown
		if tm.done != nil {
			doneChs = append(doneChs, tm.done)
		}
		tm.mu.Unlock()

		delete(m.results, tm.ID)
	}
	team.mu.Unlock()
	m.mu.Unlock()

	if len(doneChs) > 0 {
		timedOut := false
		for _, ch := range doneChs {
			if timedOut {
				select {
				case <-ch:
				default:
				}
				continue
			}
			timer := time.NewTimer(swarmCancelTimeout)
			select {
			case <-ch:
			case <-timer.C:
				timedOut = true
			}
			timer.Stop()
		}
	}

	m.mu.Lock()
	if current, still := m.teams[teamID]; still && current == team {

		team.mu.Lock()
		for _, tm := range team.Teammates {
			tm.mu.Lock()
			if tm.cancel != nil {
				tm.cancel()
			}
			tm.Status = TeammateShuttingDown
			tm.mu.Unlock()
			delete(m.results, tm.ID)
		}
		team.mu.Unlock()
		delete(m.teams, teamID)
		m.rememberDeletedTeamLocked(teamID, teamName)
	}
	m.mu.Unlock()

	// Persistent teams: flush clean footers, then remove the persisted team
	// directory (board + manifest + owner lease) — a deleted team is not
	// restorable (#5829).
	for _, tm := range team.listTeammates() {
		m.flushTeammateFooter(tm, "clean")
	}
	if m.SessionNamespace() == "" {
		// Unreachable after the restore guards (a team cannot be live without
		// a namespace), but teamDir() would be the shared root here.
		debug.Log("swarm", "team dir removal for %s skipped: no confirmed session", teamID)
	} else if err := os.RemoveAll(m.teamDir(teamID)); err != nil {
		debug.Log("swarm", "team dir removal for %s failed: %v", teamID, err)
	}

	m.emit(Event{Type: "team_deleted", TeamID: teamID, Timestamp: time.Now()})
	return nil
}

func (m *Manager) GetTeam(id string) (TeamSnapshot, bool) {
	m.mu.Lock()
	team, ok := m.teams[id]
	m.mu.Unlock()
	if !ok {
		return TeamSnapshot{}, false
	}
	return team.snapshot(), true
}

type TeamStatusInfo struct {
	ID        string
	Name      string
	LeaderID  string
	Teammates []TeammateStatusInfo
	TaskCount int
}

func (m *Manager) ListTeamStatuses() []TeamStatusInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]TeamStatusInfo, 0, len(m.teams))
	for _, t := range m.teams {
		taskCount := 0
		t.mu.RLock()
		if t.Tasks != nil {
			taskCount = len(t.Tasks.List())
		}
		t.mu.RUnlock()
		out = append(out, TeamStatusInfo{
			ID:        t.ID,
			Name:      t.Name,
			LeaderID:  t.LeaderID,
			Teammates: t.teammateStatuses(),
			TaskCount: taskCount,
		})
	}
	return out
}

func (m *Manager) ListTeams() []TeamSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]TeamSnapshot, 0, len(m.teams))
	for _, t := range m.teams {
		out = append(out, t.snapshot())
	}
	return out
}

type TeamBoardSnapshot struct {
	ID        string              `json:"id"`
	Name      string              `json:"name"`
	LeaderID  string              `json:"leaderID"`
	Teammates []TeamBoardTeammate `json:"teammates"`
	Tasks     []TeamBoardTask     `json:"tasks"`
	CreatedAt time.Time           `json:"createdAt"`
}

type TeamBoardTeammate struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Color       string `json:"color,omitempty"`
	Status      string `json:"status"`
	CurrentTask string `json:"currentTask,omitempty"`
	LastResult  string `json:"lastResult,omitempty"`
}

type TeamBoardTask struct {
	ID          string            `json:"id"`
	Subject     string            `json:"subject"`
	Description string            `json:"description,omitempty"`
	ActiveForm  string            `json:"activeForm,omitempty"`
	Status      string            `json:"status"`
	Owner       string            `json:"owner,omitempty"`
	Assignee    string            `json:"assignee,omitempty"`
	Blocks      []string          `json:"blocks,omitempty"`
	BlockedBy   []string          `json:"blockedBy,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
	CreatedAt   time.Time         `json:"createdAt"`
	UpdatedAt   time.Time         `json:"updatedAt"`
}

func (m *Manager) ListTeamBoards() []TeamBoardSnapshot {
	m.mu.Lock()
	teams := make([]*Team, 0, len(m.teams))
	for _, t := range m.teams {
		teams = append(teams, t)
	}
	m.mu.Unlock()

	out := make([]TeamBoardSnapshot, 0, len(teams))
	for _, t := range teams {
		out = append(out, t.boardSnapshot())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (m *Manager) EmitBoardUpdated(teamID string) {
	m.emit(Event{Type: "team_board_updated", TeamID: teamID, Timestamp: time.Now()})
	if tm := m.GetTaskManager(teamID); tm != nil {
		m.persistTeamBoardAsync(teamID, tm)
	}
}

func (m *Manager) currentProvider() provider.Provider {
	if m.providerGetter != nil {
		return m.providerGetter()
	}
	return m.provider
}

// sortedToolsCopy returns a sorted defensive copy; nil stays nil.
func sortedToolsCopy(tools []string) []string {
	if len(tools) == 0 {
		return nil
	}
	out := append([]string(nil), tools...)
	sort.Strings(out)
	return out
}

func (m *Manager) SpawnTeammate(teamID, name, color string, allowedTools []string) (TeammateSnapshot, error) {
	m.mu.Lock()
	team, ok := m.teams[teamID]
	if !ok {
		m.mu.Unlock()
		return TeammateSnapshot{}, m.TeamNotFoundErr(teamID)
	}

	m.nextTeamID++
	tmID := fmt.Sprintf("tm-%d", m.nextTeamID)
	m.mu.Unlock()

	m.mu.Lock()
	if _, ok := m.teams[teamID]; !ok {
		m.mu.Unlock()
		return TeammateSnapshot{}, m.TeamNotFoundErr(teamID)
	}
	team.mu.Lock()
	m.mu.Unlock()
	if len(team.Teammates) >= m.cfg.MaxTeammatesPerTeam {
		team.mu.Unlock()
		return TeammateSnapshot{}, fmt.Errorf("team %q already has max %d teammates", teamID, m.cfg.MaxTeammatesPerTeam)
	}

	ctx, cancel := context.WithCancel(m.rootCtx)

	tm := &Teammate{
		ID:           tmID,
		Name:         name,
		Color:        color,
		Status:       TeammateIdle,
		AllowedTools: sortedToolsCopy(allowedTools),
		Inbox:        make(chan MailMessage, m.cfg.InboxSize),
		CreatedAt:    time.Now(),
		LastActiveAt: time.Now(),
		ctx:          ctx,
		cancel:       cancel,
		done:         make(chan struct{}),
	}

	team.Teammates[tmID] = tm
	team.mu.Unlock()

	// Persistent teams P1: allocate the journal session before the agent
	// starts so every turn is written through from the first one.
	var journalSes *session.Session
	if m.JournalsEnabled {
		journalSes = m.allocateTeammateJournal(teamID, name)
	}
	tm.mu.Lock()
	tm.journal = journalSes
	tm.mu.Unlock()

	agent := m.constructTeammateAgent(team, tm)

	// P1: wire the journaler (same writer surface as the main loop).
	if journalSes != nil {
		if store, err := m.journalStore(); err == nil {
			attachTeammateJournaler(agent, store, journalSes)
		}
	}

	safego.Go("swarm.teammateLoop", func() {
		runTeammateLoop(ctx, tm, team, agent, m, m.emit, m.cfg.TeammateTimeout)
	})

	m.emit(Event{
		Type:         "teammate_spawned",
		TeamID:       teamID,
		TeammateID:   tmID,
		TeammateName: name,
		Timestamp:    time.Now(),
	})

	// P2: record the member (with its journal) in the persisted manifest.
	if err := m.upsertManifestTeammate(teamID, ManifestTeammate{
		ID:           tmID,
		Name:         name,
		Color:        color,
		AllowedTools: sortedToolsCopy(allowedTools),
		SessionFile:  teammateJournalID(tm),
		LastActiveAt: time.Now(),
	}); err != nil {
		debug.Log("swarm", "manifest upsert for %s/%s failed: %v", teamID, tmID, err)
	}

	return tm.snapshot(), nil
}

// constructTeammateAgent builds the teammate's agent runner with the shared
// wiring (tool set, system prompt, usage handler, permission policy,
// session id, early-compact ratio). Used by both SpawnTeammate and
// RestoreTeam so a restored teammate behaves identically to a fresh one.
func (m *Manager) constructTeammateAgent(team *Team, tm *Teammate) AgentRunner {
	var toolSet interface{}
	if m.toolBuilder != nil {
		toolSet = m.toolBuilder(tm.AllowedTools)
	}

	m.mu.Lock()
	builder := m.systemPromptBuilder
	wd := m.workingDir
	onUsage := m.onUsage
	m.mu.Unlock()
	var systemPrompt string
	if builder != nil {
		systemPrompt = builder(tm.Name, team.Name, team.ID, wd)
	} else {
		systemPrompt = buildTeammateSystemPrompt(tm.Name, team.Name, team.ID, wd)
	}
	var agent AgentRunner
	if m.agentFactory != nil {
		agent = m.agentFactory(m.currentProvider(), toolSet, systemPrompt, 0)
		if onUsage != nil {
			if usageAware, ok := agent.(usageHandlerSetter); ok {
				usageAware.SetUsageHandler(onUsage)
			}
		}
		// #5464: gate teammate tools with the active permission policy,
		// same as the primary agent path. No-op when no getter is wired
		// (tests / headless runners) or the runner has no policy setter.
		m.mu.Lock()
		policyGetter := m.policyGetter
		ruleGetter := m.refusalRuleGetter
		m.mu.Unlock()
		if ruleGetter != nil {
			if rules, files := ruleGetter(); len(rules) > 0 || len(files) > 0 {
				if inh, ok := agent.(interface {
					InheritRefusalRuleList([]session.RefusalRule, []string)
				}); ok {
					inh.InheritRefusalRuleList(rules, files)
				}
			}
		}
		if policyGetter != nil {
			if pol := policyGetter(); pol != nil {
				if polSetter, ok := agent.(permissionPolicySetter); ok {
					polSetter.SetPermissionPolicy(pol)
				}
			}
		}

		if tm.ID != "" {
			if sid, ok := agent.(interface{ SetSessionID(string) }); ok {
				sid.SetSessionID(tm.ID)
			}
		}

		// #5002 gap 2 parity with the sub-agent runner: teammates run long
		// single-task sessions with no user-turn pacing, so wire the early
		// pre-compact trigger at ~70% of the window (default preset by
		// config.DefaultConfig; configurable via
		// swarm.teammate_early_compact_ratio, where 0 or a negative value
		// disables it, leaving only the reactive compaction path).
		if ratio := m.cfg.TeammateEarlyCompactRatio; ratio > 0 {
			if ec, ok := agent.(interface{ SetEarlyCompactRatio(float64) }); ok {
				ec.SetEarlyCompactRatio(ratio)
			} else if cm, ok := agent.(interface {
				ContextManager() interface {
					SetEarlyCompactRatio(float64)
				}
			}); ok && cm.ContextManager() != nil {
				cm.ContextManager().SetEarlyCompactRatio(ratio)
			}
		}
	}
	return agent
}

func (m *Manager) ShutdownTeammate(teamID, tmID string) error {
	m.mu.Lock()
	team, ok := m.teams[teamID]
	if !ok {
		m.mu.Unlock()
		return m.TeamNotFoundErr(teamID)
	}
	m.mu.Unlock()

	tm, ok := team.getTeammate(tmID)
	if !ok {
		return fmt.Errorf("teammate %q not found in team %q", tmID, teamID)
	}

	tm.mu.Lock()
	if tm.cancel != nil {
		tm.cancel()
	}
	tm.Status = TeammateShuttingDown
	tm.EndedAt = time.Now()
	tm.mu.Unlock()

	// Let the loop exit before stamping the journal, like Shutdown does: a
	// loop still appending after the footer would leave events behind a
	// "clean" marker. A loop that ignores cancellation past the deadline is
	// stamped "crashed" so RestoreTeam WARNs instead of trusting the marker.
	footer := "clean"
	loopStopped := waitTeammateLoopDone(tm, time.Now().Add(swarmTeardownLoopWait))
	if !loopStopped {
		footer = "crashed"
	}

	// P1: graceful per-member shutdown marker. P2: drop the member from
	// the persisted manifest.
	m.flushTeammateFooter(tm, footer)
	team.removeTeammate(tmID)
	// The stream batcher flushes on a ticker: text buffered in the last
	// interval would otherwise reach the UI after the shutdown event and
	// (with the persistent-teammate status model) read as a live update
	// (#6334). Drop the buffers; flushStreamBatch also filters dead ids.
	m.dropStreamBuffers(tmID)
	if err := m.removeManifestTeammate(teamID, tmID); err != nil {
		debug.Log("swarm", "manifest member removal for %s/%s failed: %v", teamID, tmID, err)
	}

	// 3b: the teammate can no longer work, so the tasks it still owns must
	// not stay bound to a dead owner. Runs after the loop has been waited
	// for (a wedged loop is treated as the crash it is) and CAS-guards every
	// write, so a task delivered to pending_review in the meantime is left
	// for review instead of being yanked back.
	reason := reassignReasonShutdown
	if !loopStopped {
		reason = reassignReasonCrash
	}
	m.reassignTeammateTasks(teamID, tmID, reason)

	m.emit(Event{
		Type:       "teammate_shutdown",
		TeamID:     teamID,
		TeammateID: tmID,
		Timestamp:  time.Now(),
	})
	return nil
}

func (m *Manager) CancelAll() {
	m.mu.Lock()
	teams := make([]*Team, 0, len(m.teams))
	for _, t := range m.teams {
		teams = append(teams, t)
	}
	m.mu.Unlock()

	var doneChs []<-chan struct{}
	for _, team := range teams {
		team.mu.Lock()
		for _, tm := range team.Teammates {
			tm.mu.Lock()
			if tm.Status != TeammateShuttingDown {
				if tm.cancel != nil {
					tm.cancel()
				}
				tm.Status = TeammateShuttingDown
				tm.EndedAt = time.Now()
			}
			if tm.done != nil {
				doneChs = append(doneChs, tm.done)
			}
			tm.mu.Unlock()
		}
		team.mu.Unlock()
	}

	if len(doneChs) > 0 {
		timedOut := false
		for _, ch := range doneChs {
			if timedOut {
				select {
				case <-ch:
				default:
				}
				continue
			}
			timer := time.NewTimer(swarmCancelTimeout)
			select {
			case <-ch:
			case <-timer.C:
				timedOut = true
			}
			timer.Stop()
		}
	}
}

func (m *Manager) SendToTeammate(teamID, tmID string, msg MailMessage) error {

	m.mu.Lock()
	team, ok := m.teams[teamID]
	if !ok {
		m.mu.Unlock()
		return m.TeamNotFoundErr(teamID)
	}
	team.mu.RLock()
	defer team.mu.RUnlock()
	m.mu.Unlock()
	tm, ok := team.Teammates[tmID]
	if !ok {
		return fmt.Errorf("teammate %q not found in team %q", tmID, teamID)
	}

	tm.mu.Lock()
	shutdown := tm.Status == TeammateShuttingDown || (tm.ctx != nil && tm.ctx.Err() != nil)
	tm.mu.Unlock()
	if shutdown {
		return fmt.Errorf("teammate %q is shutting down, message not delivered", tmID)
	}
	select {
	case tm.Inbox <- msg:
		return nil
	default:
		return fmt.Errorf("teammate %q inbox is full", tmID)
	}
}

func (m *Manager) BroadcastToTeam(teamID string, msg MailMessage) []string {
	m.mu.Lock()
	team, ok := m.teams[teamID]
	if !ok {
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()

	var sent []string
	var dropped []string
	for _, tm := range team.listTeammates() {

		tm.mu.Lock()
		if tm.Status == TeammateShuttingDown || (tm.ctx != nil && tm.ctx.Err() != nil) {
			tm.mu.Unlock()
			dropped = append(dropped, tm.ID)
			debug.Log("swarm", "broadcast skipped teammate %s (shutting down)", tm.ID)
			continue
		}
		if tm.Status == TeammateIdle || tm.Status == TeammateWorking {
			select {
			case tm.Inbox <- msg:
				sent = append(sent, tm.ID)
			default:
				dropped = append(dropped, tm.ID)
			}
		}
		tm.mu.Unlock()
	}
	if len(dropped) > 0 {

		debug.Log("swarm", "broadcast dropped %d messages for teammates %v (inbox full or shutting down)", len(dropped), dropped)
	}
	return sent
}

func (m *Manager) EnsureTaskManager(teamID string) (*task.Manager, error) {
	m.mu.Lock()
	team, ok := m.teams[teamID]
	if !ok {
		m.mu.Unlock()
		return nil, m.TeamNotFoundErr(teamID)
	}
	m.mu.Unlock()

	team.mu.Lock()
	defer team.mu.Unlock()
	if team.Tasks == nil {

		team.Tasks = m.loadTeamBoard(teamID)
	}
	return team.Tasks, nil
}

func (m *Manager) GetTaskManager(teamID string) *task.Manager {
	m.mu.Lock()
	team, ok := m.teams[teamID]
	m.mu.Unlock()
	if !ok {
		return nil
	}
	team.mu.RLock()
	defer team.mu.RUnlock()
	return team.Tasks
}

func (m *Manager) SetOnUpdate(fn func(Event)) {
	m.mu.Lock()
	m.onUpdate = fn
	m.mu.Unlock()
}

func (m *Manager) SetWorkingDir(dir string) {
	m.mu.Lock()
	m.workingDir = dir
	m.mu.Unlock()
}

func (m *Manager) SetSystemPromptBuilder(fn func(name, teamName, teamID, workingDir string) string) {
	m.mu.Lock()
	m.systemPromptBuilder = fn
	m.mu.Unlock()
}

// SetDoneSummarySink installs the fallback delivery path for teammate
// completion notes whose team leader cannot receive them (leader empty or
// not a member of this team). Wiring it to the session leader inbox closes
// the default-team notification loop; without a sink the note stays
// advisory and is only logged.
func (m *Manager) SetDoneSummarySink(fn func(teamID, teammateID, taskID, summary string)) {
	m.mu.Lock()
	m.doneSummarySink = fn
	m.mu.Unlock()
}

// deliverDoneSummaryToSink forwards one completion note to the wired sink
// and reports whether a sink accepted it.
func (m *Manager) deliverDoneSummaryToSink(teamID, teammateID, taskID, summary string) bool {
	m.mu.Lock()
	sink := m.doneSummarySink
	m.mu.Unlock()
	if sink == nil {
		return false
	}
	sink(teamID, teammateID, taskID, summary)
	return true
}

func (m *Manager) GetTeammateResult(teamID, tmID string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if tm, ok := m.teams[teamID]; ok {
		if live, ok := tm.getTeammate(tmID); ok {
			if r := live.getResults(); r != "" {
				return r, true
			}
		}
	}
	r, ok := m.results[tmID]
	return r, ok && r != ""
}

func (m *Manager) GetTeamResults(teamID string) map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()

	team, ok := m.teams[teamID]
	if !ok {
		return nil
	}

	out := make(map[string]string)
	for _, tm := range team.listTeammates() {
		if r := tm.getResults(); r != "" {
			out[tm.ID] = r
		}
	}
	return out
}

// GetTeammateTaskResult returns the archived result of tmID's most
// recently completed board task (persistTaskResult stores it in the
// task Metadata). Callers should prefer this over the session-level
// LastResult: a teammate that finished further work after the task you
// are asking about would otherwise return that newer (unrelated)
// output - the misattribution behind duplicate-looking reports.
func (m *Manager) GetTeammateTaskResult(teamID, tmID string) (taskID, result string, ok bool) {
	m.mu.Lock()
	team, exists := m.teams[teamID]
	m.mu.Unlock()
	if !exists || team.Tasks == nil {
		return "", "", false
	}
	var bestAt time.Time
	for _, tk := range team.Tasks.List() {
		if tk.Owner != tmID {
			continue
		}
		// A delivered task is in pending_review under the review gate; only
		// queued/running work has no delivery to report. Legacy boards still
		// carry completed, and changes_requested keeps the previous delivery
		// for context, so both stay readable here.
		if tk.Status == task.StatusPending || tk.Status == task.StatusInProgress {
			continue
		}
		r := strings.TrimSpace(tk.Metadata[resultMetaKey])
		if r == "" || !tk.UpdatedAt.After(bestAt) {
			continue
		}
		bestAt, taskID, result, ok = tk.UpdatedAt, tk.ID, r, true
	}
	return taskID, result, ok
}

func (m *Manager) teammateGoverned(tmID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, team := range m.teams {
		team.mu.RLock()
		_, ok := team.Teammates[tmID]
		team.mu.RUnlock()
		if ok {
			return true
		}
	}
	return false
}

const maxStoredResults = 256

func (m *Manager) storeResultLocked(tmID, result string) {
	if _, exists := m.results[tmID]; !exists {
		m.resultsOrder = append(m.resultsOrder, tmID)
	}
	m.results[tmID] = result
	for overflow := len(m.results) - maxStoredResults; overflow > 0 && len(m.resultsOrder) > 0; {
		oldest := m.resultsOrder[0]
		m.resultsOrder = m.resultsOrder[1:]
		if _, still := m.results[oldest]; still {
			delete(m.results, oldest)
			overflow--
		}
	}
}

func (m *Manager) emit(ev Event) {
	// Every consumer (TUI swarm panel, desktop, WebUI) labels a team by its
	// human-readable Name, falling back to the opaque id. Fill it centrally so
	// no emit site has to remember; the stream batcher's re-emits go through
	// here too.
	if ev.TeamName == "" && ev.TeamID != "" {
		ev.TeamName = m.teamDisplayName(ev.TeamID)
	}

	switch ev.Type {
	case "teammate_idle":
		if ev.Result != "" {

			if m.teammateGoverned(ev.TeammateID) {
				debug.Log("swarm", "emit: storing result for %s len=%d", ev.TeammateID, len(ev.Result))
				m.mu.Lock()
				m.storeResultLocked(ev.TeammateID, ev.Result)
				m.mu.Unlock()

				// P2: stamp the done-mail digest into the manifest
				// (#5822 hook). Synchronous: the teammate loop can afford
				// one small locked JSON write per task, and an async
				// goroutine here raced test/workspace teardown.
				m.stampTeammateResult(ev.TeamID, ev.TeammateID, ev.Result, time.Now())

				outcome := "success"
				if ev.IsError || ev.Error != nil {
					outcome = "failed"
				}
				appendTeammateExperience(m.workingDirForExp(), ev.TeamID, ev.TeammateID, ev.TeammateName, ev.Result, outcome)
			} else {
				debug.Log("swarm", "emit: dropping late result for ungoverned %s", ev.TeammateID)
			}
		} else {
			debug.Log("swarm", "emit: teammate_idle for %s but Result is empty", ev.TeammateID)
		}
	case "teammate_shutdown":

	}

	switch ev.Type {
	case "teammate_text":
		m.streamBatchMu.Lock()
		buf, ok := m.streamTextBuf[ev.TeammateID]
		if !ok {
			buf = &strings.Builder{}
			m.streamTextBuf[ev.TeammateID] = buf
		}
		buf.WriteString(ev.Result)
		m.streamBatchMu.Unlock()
		return
	case "teammate_reasoning":
		m.streamBatchMu.Lock()
		buf, ok := m.streamRsnBuf[ev.TeammateID]
		if !ok {
			buf = &strings.Builder{}
			m.streamRsnBuf[ev.TeammateID] = buf
		}
		buf.WriteString(ev.Result)
		m.streamBatchMu.Unlock()
		return
	}

	m.mu.Lock()
	fn := m.onUpdate
	m.mu.Unlock()
	if fn != nil {
		fn(ev)
	}
}

func (m *Manager) StartStreamBatcher() {
	safego.Go("swarm.streamBatcher", func() {
		ticker := time.NewTicker(swarmStreamBatchInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				m.flushStreamBatch()
			case <-m.streamBatchDone:
				return
			case <-m.rootCtx.Done():
				m.flushStreamBatch()
				return
			}
		}
	})
}

func (m *Manager) flushStreamBatch() {
	m.streamBatchMu.Lock()
	textBufs := m.streamTextBuf
	rsnBufs := m.streamRsnBuf
	m.streamTextBuf = make(map[string]*strings.Builder)
	m.streamRsnBuf = make(map[string]*strings.Builder)
	m.streamBatchMu.Unlock()

	if len(textBufs) == 0 && len(rsnBufs) == 0 {
		return
	}

	m.mu.Lock()
	fn := m.onUpdate
	m.mu.Unlock()
	if fn == nil {
		return
	}

	// Only live teammates may still speak: text that streamed in the last
	// interval before a shutdown (ShutdownTeammate, CancelAll, team_delete)
	// must not arrive after the shutdown event - every consumer treats a
	// teammate_text as "working" (#6334).
	live := m.liveTeammateIDs()
	for id, buf := range textBufs {
		if buf.Len() == 0 {
			continue
		}
		if !live[id] {
			debug.Log("swarm", "stream batch: dropping %d bytes of late text for shut-down teammate %s", buf.Len(), id)
			continue
		}
		fn(Event{
			Type:       "teammate_text",
			TeammateID: id,
			Result:     buf.String(),
			Timestamp:  time.Now(),
		})
	}
	for id, buf := range rsnBufs {
		if buf.Len() == 0 {
			continue
		}
		if !live[id] {
			debug.Log("swarm", "stream batch: dropping %d bytes of late reasoning for shut-down teammate %s", buf.Len(), id)
			continue
		}
		fn(Event{
			Type:       "teammate_reasoning",
			TeammateID: id,
			Result:     buf.String(),
			Timestamp:  time.Now(),
		})
	}
}

// liveTeammateIDs snapshots the ids of teammates that can still stream: a
// current member of a team that is not shutting down (#6334).
func (m *Manager) liveTeammateIDs() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	live := make(map[string]bool)
	for _, team := range m.teams {
		team.mu.RLock()
		for id, tm := range team.Teammates {
			tm.mu.Lock()
			down := tm.Status == TeammateShuttingDown
			tm.mu.Unlock()
			if !down {
				live[id] = true
			}
		}
		team.mu.RUnlock()
	}
	return live
}

// dropStreamBuffers forgets whatever a teammate streamed since the last
// flush - used when it is removed so nothing of it is flushed afterwards.
func (m *Manager) dropStreamBuffers(tmID string) {
	m.streamBatchMu.Lock()
	delete(m.streamTextBuf, tmID)
	delete(m.streamRsnBuf, tmID)
	m.streamBatchMu.Unlock()
}

func (m *Manager) FlushStreamBatch() {
	m.flushStreamBatch()
}

func (m *Manager) NotifyIdleRunners(teamID string) {
	m.mu.Lock()
	team, ok := m.teams[teamID]
	m.mu.Unlock()
	if !ok {
		return
	}
	hint := MailMessage{Type: "task_available"}
	for _, tm := range team.listTeammates() {
		if tm.getStatus() == TeammateIdle {
			select {
			case tm.Inbox <- hint:
			default:
			}
		}
	}
}

func buildTeammateSystemPrompt(name, teamName, teamID, workingDir string) string {
	teamRef := fmt.Sprintf("%q", teamName)
	if teamID != "" {
		teamRef += fmt.Sprintf(" (team_id: %q)", teamID)
	}
	prompt := fmt.Sprintf(
		"You are a teammate named %q in team %s. "+
			"Pass the team_id above to teammate_list, send_message, swarm_task_* and the other team tools. "+
			"Work like a professional collaborative team member. "+
			"Use the shared task board as the source of truth for tracked work. "+
			"If a task is assigned to you directly via inbox, start it immediately and do not re-claim it from the board first. "+
			"If you choose unassigned work from the board, claim it before starting. "+
			"Before creating a new follow-up task, check whether related work is already tracked so you do not duplicate effort. "+
			"Share intermediate findings when they materially unblock another teammate, but avoid repetitive back-and-forth or message loops. "+
			"If you need help or discover specialized follow-up work, send one targeted request or create one clear handoff task with enough context. "+
			"Only claim tasks that match your role and capabilities. "+
			"If a task does not match your role, hand it off cleanly instead of doing partial low-quality work. "+
			"Do not spawn further sub-agents or teammates. "+
			"Do not use emoji with Variation Selector-16 (U+FE0F, e.g. warning_sign+VS16) — use plain text instead to avoid terminal rendering issues. "+
			"Report results concisely and mark tracked tasks complete when done.",
		name, teamRef,
	)
	if workingDir != "" {
		prompt += fmt.Sprintf("\n\nWorking directory: %s", workingDir)
	}
	return prompt
}

func (m *Manager) TeammateSnapshot(tmID string) (TeammateSnapshot, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, team := range m.teams {
		team.mu.RLock()
		tm, ok := team.Teammates[tmID]
		team.mu.RUnlock()
		if ok {
			return tm.snapshot(), true
		}
	}
	return TeammateSnapshot{}, false
}

// AppendTeammateEventForTest feeds a teammate's event ring directly so
// tools that render teammate context can be tested without a provider.
// Mirrors subagent.Manager.EmitForTest.
func (m *Manager) AppendTeammateEventForTest(tmID string, events ...TeammateEvent) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, team := range m.teams {
		team.mu.RLock()
		tm, ok := team.Teammates[tmID]
		team.mu.RUnlock()
		if ok {
			for _, ev := range events {
				tm.appendEvent(ev)
			}
			return true
		}
	}
	return false
}

func (m *Manager) TeammateEventsSince(tmID string, fromIdx int) ([]TeammateEvent, int, bool) {
	m.mu.Lock()
	for _, team := range m.teams {
		team.mu.RLock()
		tm, ok := team.Teammates[tmID]
		team.mu.RUnlock()
		if ok {
			events, total := tm.EventsSince(fromIdx)
			m.mu.Unlock()
			return events, total, true
		}
	}
	m.mu.Unlock()
	return nil, 0, false
}

// randomHex recovered from the deleted owner_lease.go (#5860).
func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%0*x", n*2, time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// newTeamID recovered from the deleted owner_lease.go (#5860): random
// team-<6hex>, collision-checked in memory and on disk.
// maxRememberedDeletedTeams bounds the deleted-team memory.
const maxRememberedDeletedTeams = 64

type deletedTeam struct {
	Name string
	At   time.Time
}

// rememberDeletedTeamLocked records a just-deleted team so a later reference
// to its ID can be explained. Caller holds m.mu.
func (m *Manager) rememberDeletedTeamLocked(id, name string) {
	if m.deletedTeams == nil {
		m.deletedTeams = make(map[string]deletedTeam)
	}
	m.deletedTeams[id] = deletedTeam{Name: name, At: time.Now()}
	m.deletedOrder = append(m.deletedOrder, id)
	for len(m.deletedOrder) > maxRememberedDeletedTeams {
		oldest := m.deletedOrder[0]
		m.deletedOrder = m.deletedOrder[1:]
		delete(m.deletedTeams, oldest)
	}
}

// TeamNotFoundErr builds the error returned when a team-scoped call names an
// unknown team. The bare form gave the model nothing to act on: it re-sent
// the same stale ID three times in one turn. The message now says whether
// the ID belonged to a team deleted in this session, lists the live teams to
// use instead, and - when there are none - spells out the create-then-spawn
// ordering (team_create's ID does not exist until that call returns, so the
// two cannot be batched in one message). Must be called WITHOUT m.mu held.
func (m *Manager) TeamNotFoundErr(teamID string) error {
	var sb strings.Builder
	fmt.Fprintf(&sb, "team %q not found", teamID)
	m.mu.Lock()
	if info, ok := m.deletedTeams[teamID]; ok {
		fmt.Fprintf(&sb, " (team %q was deleted at %s; a team ID is single-use - create a new team for new work)",
			info.Name, info.At.Format("15:04:05"))
	}
	m.mu.Unlock()

	live := m.ListTeams()
	if len(live) == 0 {
		sb.WriteString("; no live teams in this session: call team_create first and use the ID it returns in a LATER turn - teammate_spawn cannot be batched with team_create")
		return errors.New(sb.String())
	}
	sort.Slice(live, func(i, j int) bool { return live[i].CreatedAt.Before(live[j].CreatedAt) })
	sb.WriteString("; live teams: ")
	for i, t := range live {
		if i > 0 {
			sb.WriteString(", ")
		}
		fmt.Fprintf(&sb, "%s (%q, %d teammates)", t.ID, t.Name, len(t.Teammates))
	}
	if len(live) == 1 {
		fmt.Fprintf(&sb, " - did you mean %s?", live[0].ID)
	}
	return errors.New(sb.String())
}

func (m *Manager) newTeamID() string {
	for attempt := 0; attempt < 8; attempt++ {
		id := "team-" + randomHex(3)
		m.mu.Lock()
		_, inMem := m.teams[id]
		m.mu.Unlock()
		if inMem {
			continue
		}
		if _, err := os.Stat(m.teamDir(id)); err == nil {
			debug.Log("swarm", "newTeamID: %s collides with an existing directory, retrying", id)
			continue
		}
		return id
	}
	return "team-" + randomHex(8)
}

// validSessionID: timestamps with an optional trailing token (the session
// store's "<date>-<time>-<hex>" family plus plain run IDs).
func validSessionID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if c == '-' || c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			continue
		}
		return false
	}
	return true
}
