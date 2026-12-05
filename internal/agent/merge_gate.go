package agent

// mergeGateState: the configurable merge completion gate (gates.merge).
// Recovered from irrev_gate.go during the advisory-gate removal sweep:
// this is the merge_preflight snapshot data plane (MergeGatePreflightStatus
// feeds the merge_preflight tool and config gates.test), NOT an advisory
// injector - user-configured, fires only on merge-shaped commands.
import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

type mergeGateState struct {
	mu        sync.Mutex
	snapshots map[int]mergePassSnapshot
	cfgFn     func() config.MergeGateConfig
	now       func() time.Time
}

type mergePassSnapshot struct {
	headSHA string
	at      time.Time
}

func newMergeGateState() *mergeGateState {
	return &mergeGateState{
		snapshots: make(map[int]mergePassSnapshot),
		now:       time.Now,
	}
}

// SetMergeGateConfigProvider wires a live gates config reader (set by the
// runtime once the config access layer exists). Nil/never-set means the
// built-in defaults: enabled, ["gh pr merge", "gh pr close"], 60s TTL.
func (s *mergeGateState) SetMergeGateConfigProvider(fn func() config.MergeGateConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfgFn = fn
}

func (s *mergeGateState) mergeGateConfig() config.MergeGateConfig {
	s.mu.Lock()
	fn := s.cfgFn
	s.mu.Unlock()
	if fn == nil {
		return config.MergeGateConfig{}
	}
	return fn()
}

// RecordPreflightResult parses a merge_preflight tool result and, when the
// verdict is PASS, records a freshness snapshot for that PR and head.
// The first output line of the tool is the machine-readable report JSON.
func (s *mergeGateState) RecordPreflightResult(toolName, content string) {
	if toolName != "merge_preflight" {
		return
	}
	first := content
	if i := strings.IndexByte(content, '\n'); i >= 0 {
		first = content[:i]
	}
	first = strings.TrimSpace(first)
	if !strings.HasPrefix(first, "{") {
		return
	}
	var report struct {
		PR      int    `json:"pr"`
		HeadSHA string `json:"head_sha"`
		Verdict string `json:"verdict"`
	}
	if err := json.Unmarshal([]byte(first), &report); err != nil {
		return
	}
	if report.Verdict != "PASS" || report.PR <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshots[report.PR] = mergePassSnapshot{headSHA: report.HeadSHA, at: s.now()}
}

// preflightFresh reports whether a PASS snapshot for pr is younger than
// ttl, plus the head SHA it pinned.
func (s *mergeGateState) preflightFresh(pr int, ttl time.Duration) (bool, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap, ok := s.snapshots[pr]
	if !ok {
		return false, ""
	}
	if s.now().Sub(snap.at) > ttl {
		return false, ""
	}
	return true, snap.headSHA
}

// #5401: selector-less/branch forms ("gh pr merge", "gh pr merge <branch>")
// gate with PR 0 - the agent must resolve the target PR first instead of
// preflighting PR number 0.

// SetMergeGateConfigProvider wires a live gates.merge config reader into
// the agent's completion gate (called by the runtime after startup and on
// config reload).
func (a *Agent) SetMergeGateConfigProvider(fn func() config.MergeGateConfig) {
	if a.mergeGate == nil {
		return
	}
	a.mergeGate.SetMergeGateConfigProvider(fn)
}

// MergeGatePreflightStatus reports whether a fresh PREFLIGHT: PASS
// snapshot exists for the PR (within the configured TTL) and the head SHA
// it pinned. Exported for the merge_preflight tool's test action.
func (a *Agent) MergeGatePreflightStatus(prNumber int) (fresh bool, headSHA string) {
	if a.mergeGate == nil || prNumber <= 0 {
		return false, ""
	}
	cfg := a.mergeGate.mergeGateConfig()
	return a.mergeGate.preflightFresh(prNumber, cfg.EffectivePreflightTTL())
}
