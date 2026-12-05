package agent

import (
	"path/filepath"
)

const (
	driftRecurrenceNewDirThreshold = 4

	driftRecurrenceMinEditsPostWarn = 3

	driftRecurrencePostWarnWindow = 8
)

type driftRecurrenceState struct {
	preWarnDirs     map[string]bool
	preWarnBaseline int

	postWarnDirs map[string]bool

	warned bool

	warnIteration int

	postWarnEdits int

	postWarnVerifies int

	fired bool

	currentIteration int
}

func newDriftRecurrenceState() *driftRecurrenceState {
	return &driftRecurrenceState{
		preWarnDirs:  make(map[string]bool),
		postWarnDirs: make(map[string]bool),
	}
}

func (d *driftRecurrenceState) reset() {
	d.preWarnDirs = make(map[string]bool)
	d.postWarnDirs = make(map[string]bool)
	d.warned = false
	d.warnIteration = 0
	d.postWarnEdits = 0
	d.postWarnVerifies = 0
	d.fired = false
	d.currentIteration = 0
}

func (d *driftRecurrenceState) recordIteration(iteration int) {
	d.currentIteration = iteration
}

func (d *driftRecurrenceState) recordEdit(filePath string) {
	if filePath == "" {
		return
	}
	fp := filepath.Clean(filePath)
	dir := filepath.Dir(fp)
	sig := dirSignature(dir)
	if sig == "" {
		return
	}

	if d.warned {
		d.postWarnDirs[sig] = true
		d.postWarnEdits++
	} else {
		d.preWarnDirs[sig] = true
	}
}

func (d *driftRecurrenceState) recordVerification() {
	if d.warned {
		d.postWarnVerifies++
	}
}

func (a *Agent) driftRecurrenceRecord(toolName string, fileHint string, args string, ok bool) {
	if a.driftRecurrence == nil {
		return
	}

	if productiveEditTools[toolName] && ok {
		a.driftRecurrence.recordEdit(fileHint)
	}
	if toolName == "run_command" {
		if classifyDebtAction(toolName, args) == debtVerifying {
			a.driftRecurrence.recordVerification()
		}
		return
	}
	if verificationDebtTools[toolName] == debtVerifying {
		a.driftRecurrence.recordVerification()
	}
}

func (a *Agent) resetDriftRecurrence() {
	if a.driftRecurrence != nil {
		a.driftRecurrence.reset()
	}
}
