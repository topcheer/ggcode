package agent

import (
	"sync"
)

const (
	failedEditSoftThreshold = 3
	failedEditHardThreshold = 5
	failedEditEscThreshold  = 7
)

type repetitionTracker struct {
	mu sync.Mutex

	failedEditsByFile map[string]int

	firedLevels map[string]bool

	readAfterFailedEdit map[string]int
}

func newRepetitionTracker() *repetitionTracker {
	return &repetitionTracker{
		failedEditsByFile:   make(map[string]int),
		firedLevels:         make(map[string]bool),
		readAfterFailedEdit: make(map[string]int),
	}
}

// #5254: apply_patch (Responses-native) edit attempts count for
// repeated-failed-edit tracking (its args carry a top-level path that
// extractFilePathFromArgs already reads).

func (rt *repetitionTracker) failedEditSnapshot() map[string]int {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	out := make(map[string]int, len(rt.failedEditsByFile))
	for f, n := range rt.failedEditsByFile {
		out[f] = n
	}
	return out
}

func (rt *repetitionTracker) reset() {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.failedEditsByFile = make(map[string]int)
	rt.firedLevels = make(map[string]bool)
	rt.readAfterFailedEdit = make(map[string]int)
}

// #5290: fold case only where the filesystem is case-insensitive
// (darwin/windows), mirroring normalizeBatchPath semantics. The
// former unconditional strings.ToLower merged case-distinct sibling
// files on Linux, inflating repetition warnings and letting the
// premature-commit guard miss unread-file edits. ASCII-only fold
// matches batch_conflict (no Unicode fold divergence).

// runeBoundaryCeil returns the smallest index >= i that is a rune start
// boundary (or len(s)). #5776 companion to runeBoundaryFloor.

func (a *Agent) resetRepetitionTracker() {
	if a.repetition == nil {
		return
	}
	a.repetition.reset()
}
