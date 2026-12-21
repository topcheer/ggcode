package subagent

// #5013 Ask-2: same-file repeated-read circuit breaker. Task-contract prose
// has zero enforcement power; a sub-agent that loops on reads burns tokens
// until a human cancels (sa-2: 173 reads / sa-3: 181 reads). This breaker is
// deterministic: more than rereadBreakerLimit re-reads of the SAME LINES with
// no intervening edit trip it, and the runner terminates the run with a
// partial result. Edits reset the window because re-reading a file you just
// changed is legitimate verification, not a loop.
//
// A read counts as a re-read only when at least rereadOverlapFraction of its
// line window was already read in this run. Paging through a large file with
// successive offsets (380/180, 560/120, 680/130, 810/300) never overlaps, so
// it never counts; the first version keyed on the path alone and killed a
// code-review run on its fourth page, wasting everything the run had spent.
//
// #5737: the strict calibration conflates "same path read again" with "loop"
// for read-only research runs, where re-reading a file across iterations IS
// the task shape (hover-check, cross-reference, verify-before-claim) and no
// edit can ever reset the window - an incident run was scrapped after 4
// reads of one file. The breaker is now policy-aware: RereadPolicyResearch
// (read-only/read-heavy runs) raises the per-path threshold, warns once
// (surfaced to the model via the run mailbox so it can course-correct), and
// terminates only on continued escalation. Runs whose effective toolset
// contains no edit-class tool get the research calibration automatically
// (RereadPolicyAuto) - a run that cannot edit can never produce the
// edit-reset signal that justifies the tight limit.

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

const rereadBreakerLimit = 3

// #5737 research calibration: a read-heavy run may legitimately re-open the
// same file across iterations, so the warn threshold is far above the strict
// trip point and the hard stop sits beyond it, leaving room for one parallel
// batch of reads after the warning. max_tool_calls still bounds the run.
const (
	rereadResearchWarnLimit = 12
	rereadResearchTripLimit = 24
)

// rereadOverlapFraction is the share of a read's line window that must have
// been read before for the read to count as a re-read. Half: a window that
// merely straddles a page boundary (the last lines of the previous page plus
// new ones) is forward progress, while the same window - or a window that
// drifted a few lines over the same lines - is the loop shape.
const rereadOverlapFraction = 0.5

// rereadEOF marks a window that runs to the end of the file (no limit).
const rereadEOF = math.MaxInt32

var rereadBreakerReadTools = map[string]bool{
	"read_file":       true,
	"multi_file_read": true,
}

var rereadBreakerEditTools = map[string]bool{
	"edit_file": true, "multi_edit_file": true, "write_file": true,
	"multi_file_edit": true, "multi_file_write": true, "file_ops": true,
	"batch_replace": true, "notebook_edit": true,
	// #5790: apply_patch is the OpenAI Responses-native patch executor
	// (internal/tool/apply_patch.go). It mutates source exactly like the
	// tools above, so it must reset the same-path reread window - without
	// it, a Responses-native run's read -> apply_patch -> verify-read
	// workflow tripped the breaker on the 4th read of the file.
	// internal/agent already counts it via mutatingSourceEdit (#5254).
	"apply_patch": true,
}

// RereadPolicy selects the #5013 same-file reread breaker calibration for a
// run (#5737). The zero value (RereadPolicyAuto) keeps the strict #5013
// behavior for every run that can edit files and grants the research
// calibration to structurally read-only runs.
type RereadPolicy int

const (
	// RereadPolicyAuto resolves from the run's effective toolset: no
	// edit-class tool available => research calibration, else strict.
	RereadPolicyAuto RereadPolicy = iota

	// RereadPolicyDefault forces the strict #5013 breaker (trip after
	// rereadBreakerLimit same-lines reads with no intervening edit)
	// regardless of the toolset.
	RereadPolicyDefault

	// RereadPolicyResearch raises the per-path threshold, warns once
	// before acting, and terminates only past rereadResearchTripLimit.
	RereadPolicyResearch
)

type rereadAction int

const (
	rereadNone rereadAction = iota
	rereadWarn
	rereadTrip
)

// rereadWindow is a 1-based inclusive line range a read asks for;
// end == rereadEOF means "to the end of the file".
type rereadWindow struct{ start, end int }

// rereadTarget is one (path, line window) pair of a read-class call.
type rereadTarget struct {
	path   string
	window rereadWindow
}

type rereadBreaker struct {
	counts  map[string]int
	tripped string
	warned  map[string]bool
	policy  RereadPolicy
	// covered remembers, per path, the line ranges this run has already
	// read (merged, sorted): only reads of lines already covered count.
	covered map[string][]rereadWindow
}

func newRereadBreakerWithPolicy(policy RereadPolicy) *rereadBreaker {
	return &rereadBreaker{
		counts:  make(map[string]int),
		warned:  make(map[string]bool),
		covered: make(map[string][]rereadWindow),
		policy:  policy,
	}
}

// rereadBreakerTargets extracts the (path, line window) pairs a read-class
// call asks for (best effort: JSON parse failures yield nothing and never
// trip). offset is 1-based (0 or omitted = from the first line); limit 0 or
// omitted = to the end of the file.
func rereadBreakerTargets(toolName, rawArgs string) []rereadTarget {
	if !rereadBreakerReadTools[toolName] || strings.TrimSpace(rawArgs) == "" {
		return nil
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
		return nil
	}
	var targets []rereadTarget
	if p, ok := args["path"].(string); ok && strings.TrimSpace(p) != "" {
		targets = append(targets, rereadTarget{path: strings.TrimSpace(p), window: rereadWindowOf(args["offset"], args["limit"])})
	}
	if files, ok := args["files"].([]any); ok {
		for _, f := range files {
			if fm, ok := f.(map[string]any); ok {
				if p, ok := fm["path"].(string); ok && strings.TrimSpace(p) != "" {
					targets = append(targets, rereadTarget{path: strings.TrimSpace(p), window: rereadWindowOf(fm["offset"], fm["limit"])})
				}
			}
		}
	}
	return targets
}

// rereadWindowOf turns read_file's offset/limit arguments into a line window.
func rereadWindowOf(offsetRaw, limitRaw any) rereadWindow {
	start := rereadArgInt(offsetRaw)
	if start < 1 {
		start = 1
	}
	if limit := rereadArgInt(limitRaw); limit > 0 {
		return rereadWindow{start: start, end: start + limit - 1}
	}
	return rereadWindow{start: start, end: rereadEOF}
}

// rereadArgInt reads an integer argument as json.Unmarshal delivers it
// (float64) or as a Go int.
func rereadArgInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	}
	return 0
}

// recordAction observes one tool call and reports the breaker's verdict:
// rereadWarn (research calibration crossed its warn threshold - the run may
// continue), rereadTrip (terminate), or rereadNone.
func (b *rereadBreaker) recordAction(toolName, rawArgs string) (path string, count int, action rereadAction) {
	if b.tripped != "" {
		return "", 0, rereadNone
	}
	if rereadBreakerEditTools[toolName] {
		// A mutation makes subsequent reads of the same file legitimate
		// verification - reset the window (and any pending warning).
		b.reset()
		return "", 0, rereadNone
	}
	for _, t := range rereadBreakerTargets(toolName, rawArgs) {
		reread := rereadIsReread(b.covered[t.path], t.window)
		b.covered[t.path] = rereadMergeWindow(b.covered[t.path], t.window)
		if !reread {
			// Forward progress: lines the run has not seen yet. The first
			// read of a path still opens its count, so the limits keep the
			// documented meaning ("read more than 3 times"): a whole-file
			// loop trips on its 4th read, not its 5th.
			if b.counts[t.path] == 0 {
				b.counts[t.path] = 1
			}
			continue
		}
		b.counts[t.path]++
		n := b.counts[t.path]
		if b.policy == RereadPolicyResearch {
			if n >= rereadResearchTripLimit {
				b.tripped = t.path
				return t.path, n, rereadTrip
			}
			if n > rereadResearchWarnLimit && !b.warned[t.path] {
				b.warned[t.path] = true
				return t.path, n, rereadWarn
			}
			continue
		}
		if n > rereadBreakerLimit {
			b.tripped = t.path
			return t.path, n, rereadTrip
		}
	}
	return "", 0, rereadNone
}

// reset forgets every read so far (an edit makes re-reading legitimate).
func (b *rereadBreaker) reset() {
	b.counts = make(map[string]int)
	b.warned = make(map[string]bool)
	b.covered = make(map[string][]rereadWindow)
}

// rereadIsReread reports whether at least rereadOverlapFraction of w was
// already covered. A window that runs to the end of the file covers every
// previously read line from its start on, so any overlap makes it a re-read.
func rereadIsReread(covered []rereadWindow, w rereadWindow) bool {
	overlapped := 0
	for _, c := range covered {
		s := max(c.start, w.start)
		e := min(c.end, w.end)
		if e >= s {
			overlapped += e - s + 1
		}
	}
	if overlapped == 0 {
		return false
	}
	if w.end == rereadEOF {
		return true
	}
	return float64(overlapped) >= rereadOverlapFraction*float64(w.end-w.start+1)
}

// rereadMergeWindow adds w to the sorted, merged covered ranges of a path.
func rereadMergeWindow(covered []rereadWindow, w rereadWindow) []rereadWindow {
	out := append(append([]rereadWindow(nil), covered...), w)
	// Insertion sort by start: the lists are tiny (pages of a few files).
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].start < out[j-1].start; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	merged := out[:0]
	for _, cur := range out {
		if n := len(merged); n > 0 && cur.start <= merged[n-1].end+1 {
			if cur.end > merged[n-1].end {
				merged[n-1].end = cur.end
			}
			continue
		}
		merged = append(merged, cur)
	}
	return merged
}

func (b *rereadBreaker) reason() string {
	if b.tripped == "" {
		return ""
	}
	if b.policy == RereadPolicyResearch {
		return fmt.Sprintf("same-file reread loop: %q read %d times with no intervening edit despite a prior warning (#5013 reread breaker, #5737 research policy)",
			b.tripped, b.counts[b.tripped])
	}
	return fmt.Sprintf("same-file reread loop: %q read %d times with no intervening edit (#5013 reread breaker)",
		b.tripped, b.counts[b.tripped])
}

// warning is the #5737 research-calibration advisory emitted at the warn
// threshold; the runner surfaces it as an event and (best effort) injects it
// into the run's mailbox so the model can course-correct before the hard
// stop.
func (b *rereadBreaker) warning(path string, count int) string {
	return fmt.Sprintf("same-file reread warning: %q has been read %d times with no intervening edit; re-reading the same lines further will terminate the run at %d reads - derive what you need from the reads already in your context (#5737 reread breaker, research policy)",
		path, count, rereadResearchTripLimit)
}

// ResearchRereadLimits returns the (warn, trip) same-file read counts of
// the #5737 research calibration, for disclosure surfaces (spawn results,
// docs).
func ResearchRereadLimits() (warn, trip int) {
	return rereadResearchWarnLimit, rereadResearchTripLimit
}

// rereadPolicyForRun resolves the effective breaker policy (#5737): an
// explicit policy wins; RereadPolicyAuto inspects the run's effective
// toolset - a run with no edit-class tool available can never produce the
// edit-reset signal, so it gets the research calibration.
func rereadPolicyForRun(explicit RereadPolicy, allowedTools []string, allTools []ToolInfo) RereadPolicy {
	switch explicit {
	case RereadPolicyDefault, RereadPolicyResearch:
		return explicit
	}
	if runIsReadOnly(allowedTools, allTools) {
		return RereadPolicyResearch
	}
	return RereadPolicyDefault
}

// runIsReadOnly reports whether the run's effective toolset contains no
// edit-class tool. A restricted toolset (allowedTools non-empty) is read-only
// when none of the allowed names is an edit-class tool; an unrestricted run
// inherits the parent registry minus blocked tools, so it is read-only only
// when the registry itself has no edit-class tool.
func runIsReadOnly(allowedTools []string, allTools []ToolInfo) bool {
	if len(allowedTools) > 0 {
		for _, name := range allowedTools {
			if rereadBreakerEditTools[name] {
				return false
			}
		}
		return true
	}
	for _, ti := range allTools {
		if rereadBreakerEditTools[ti.Name()] {
			return false
		}
	}
	return true
}
