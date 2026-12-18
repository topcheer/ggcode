package agent

import (
	"strings"
	"sync"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
)

const (
	adaptiveEffortWindow = 6

	// adaptiveEffortDwell is how many consecutive evaluations a recommendation
	// must hold before it is applied. The provider keeps a separate prompt
	// cache per reasoning_effort value (verified 2026-12-07 against the live
	// endpoint: byte-identical messages, one changed parameter, cached_tokens
	// drops to zero), so every switch sends a cold request and the restore
	// after it lands one turn behind. A recommendation that flickers with the
	// tool-result window must not be followed request by request.
	adaptiveEffortDwell = 3

	// adaptiveEffortSwitchBudget caps the automatic non-error adjustments per
	// run. Each costs a cold request; past the budget the run keeps its
	// current effort. Escalations after a failed edit are exempt: recovery is
	// a correctness matter, not an optimization.
	adaptiveEffortSwitchBudget = 2
)

type toolComplexity int

const (
	complexityLow toolComplexity = iota
	complexityMedium
	complexityHigh
)

var effortReadOnlyTools = map[string]bool{
	"read_file":       true,
	"read_file_range": true,
	"multi_file_read": true,
	"search_files":    true,
	"grep":            true,
	"glob":            true,
	"list_directory":  true,
	"list_dir":        true,
	"git_status":      true,
	"git_diff":        true,
	"git_log":         true,
	"git_show":        true,
	"git_blame":       true,
	"git_branch_list": true,
	"git_remote":      true,
	"git_stash_list":  true,
	"lsp_symbols":     true,
	"lsp_hover":       true,
	"lsp_references":  true,
	"lsp_definition":  true,
	"lsp_diagnostics": true,
	"code_search":     true,
	"code_health":     true,
	"web_search":      true,
	"web_fetch":       true,
	"runtime":         true,

	"task_list":                  true,
	"task_get":                   true,
	"debug_log":                  true,
	"lsp_workspace_symbols":      true,
	"lsp_implementation":         true,
	"lsp_code_actions":           true,
	"lsp_prepare_call_hierarchy": true,
	"lsp_incoming_calls":         true,
	"lsp_outgoing_calls":         true,
	"lsp_document_highlights":    true,

	"dep_graph":  true,
	"scan_todos": true,
	"screenshot": true,
}

var editTools = sourceMutatingTools

var errorRecoverySignals = sourceMutatingTools

var paramFormatFailureMarkers = []string{
	"not found",
	"no match",
	"old_text",
	"does not match",
	"failed to plan",
	"invalid input",
	"no edits",
	"nothing to",
}

func isParamFormatEditFailure(toolName, lowerErrText string) bool {
	if !errorRecoverySignals[toolName] || lowerErrText == "" {
		return false
	}
	for _, m := range paramFormatFailureMarkers {
		if strings.Contains(lowerErrText, m) {
			return true
		}
	}
	return false
}

type effortEntry struct {
	toolName string
	isError  bool
	errText  string
}

type adaptiveEffortState struct {
	mu              sync.Mutex
	entries         []effortEntry
	userOverrideSet bool

	// Hysteresis bookkeeping, all per run (cleared by reset).
	candidate      string // recommendation being tracked for dwell
	candidateSince int    // consecutive evaluations recommending candidate
	switches       int    // non-error adjustments applied this run
	lastHold       string // last held recommendation, for one log line per change
}

func newAdaptiveEffortState() *adaptiveEffortState {
	return &adaptiveEffortState{}
}

func (s *adaptiveEffortState) recordToolResultErr(toolName string, isError bool, errText string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	et := ""
	if isError {
		et = strings.ToLower(errText)
		if len(et) > 160 {
			et = et[:160]
		}
	}
	s.entries = append(s.entries, effortEntry{toolName: toolName, isError: isError, errText: et})
	if len(s.entries) > adaptiveEffortWindow {
		s.entries = s.entries[len(s.entries)-adaptiveEffortWindow:]
	}
}

func newAdaptiveEffortStateDetectOverride(p provider.Provider) *adaptiveEffortState {
	s := newAdaptiveEffortState()
	if p == nil {
		return s
	}
	if ep, ok := p.(provider.ReasoningEffortProvider); ok {
		if strings.TrimSpace(ep.ReasoningEffort()) != "" {
			s.userOverrideSet = true
		}
	}
	return s
}

func (s *adaptiveEffortState) setUserOverride(set bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.userOverrideSet = set
}

func (s *adaptiveEffortState) hasUserOverride() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.userOverrideSet
}

func (s *adaptiveEffortState) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = s.entries[:0]
	s.candidate, s.candidateSince = "", 0
	s.switches = 0
	s.lastHold = ""
}

// recommendLocked derives the recommendation from the tool-result window:
// "high" while an edit failed on something other than its parameters
// (recovery needs reasoning), "medium" while edits are in flight, "low"
// only when a FULL window is read-only, "" otherwise. The caller holds s.mu.
func (s *adaptiveEffortState) recommendLocked() (effort string, reason string) {
	if s.userOverrideSet || len(s.entries) == 0 {
		return "", ""
	}

	recentErrors := 0
	editCount := 0
	readOnlyCount := 0

	for _, e := range s.entries {
		if e.isError {
			if errorRecoverySignals[e.toolName] && !isParamFormatEditFailure(e.toolName, e.errText) {
				recentErrors++
			}
			continue
		}
		if editTools[e.toolName] {
			editCount++
		} else if effortReadOnlyTools[e.toolName] {
			readOnlyCount++
		}
	}

	switch {
	case recentErrors > 0:
		return "high", "error-recovery"
	case editCount > 0:
		return "medium", "editing"
	case len(s.entries) == adaptiveEffortWindow && readOnlyCount == adaptiveEffortWindow:
		// A downgrade pays the same switch cost as an escalation and only
		// saves reasoning tokens, so it takes a full window of read-only
		// results, not a partially filled one.
		return "low", "read-only"
	}
	return "", ""
}

// decide is the hysteresis gate: it reports the recommendation, why, and
// whether it may be applied now.
func (s *adaptiveEffortState) decide() (effort string, reason string, apply bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	effort, reason = s.recommendLocked()
	if effort == "" {
		s.candidate, s.candidateSince, s.lastHold = "", 0, ""
		return "", "", false
	}
	// Recovery from a failed edit escalates at once, dwell and budget
	// notwithstanding.
	if reason == "error-recovery" {
		return effort, reason, true
	}
	if s.switches >= adaptiveEffortSwitchBudget {
		s.holdLocked(effort, "switch budget spent")
		return "", "", false
	}
	if effort != s.candidate {
		s.candidate, s.candidateSince = effort, 1
	} else {
		s.candidateSince++
	}
	if s.candidateSince < adaptiveEffortDwell {
		s.holdLocked(effort, "dwell")
		return "", "", false
	}
	return effort, reason, true
}

// applied records that an adjustment went out and returns the run's usage.
func (s *adaptiveEffortState) applied() (used int, budget int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.switches++
	// The next adjustment has to prove stability again, so two budgeted
	// switches do not land on consecutive requests.
	s.candidateSince = 0
	s.lastHold = ""
	return s.switches, adaptiveEffortSwitchBudget
}

// holdLocked notes a recommendation that was not applied, once per distinct
// recommendation. The caller holds s.mu.
func (s *adaptiveEffortState) holdLocked(effort, why string) {
	if s.lastHold == effort {
		return
	}
	s.lastHold = effort
	debug.Log("adaptive-effort", "holding effort: recommendation %q not applied (%s)", effort, why)
}

func (a *Agent) applyAdaptiveEffort() (applied string, previous string) {
	if a.effortAdapter == nil {
		return "", ""
	}

	recommended, reason, apply := a.effortAdapter.decide()
	if !apply {
		return "", ""
	}

	p, ok := a.Provider().(interface {
		ReasoningEffort() string
	})
	if !ok {
		return "", ""
	}
	previous = p.ReasoningEffort()

	if recommended == previous {
		return "", previous
	}

	if a.setReasoningEffortInternal(recommended) {
		used, budget := a.effortAdapter.applied()
		// history is what a cold request costs here: the whole prefix is
		// re-sent uncached when the effort value changes.
		history := 0
		if a.contextManager != nil {
			history = a.contextManager.TokenCount()
		}
		debug.Log("adaptive-effort", "adjusted effort: %s → %s (reason=%s, history=%d tokens, switches=%d/%d)",
			previous, recommended, reason, history, used, budget)
		return recommended, previous
	}
	return "", ""
}

func (a *Agent) restoreEffort(previous string) {

	if a.effortAdapter != nil && a.effortAdapter.hasUserOverride() {
		debug.Log("adaptive-effort", "skip restore: user override landed during the call")
		return
	}

	a.setReasoningEffortInternal(previous)
	debug.Log("adaptive-effort", "restored effort to: %q", previous)
}
