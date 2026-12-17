package tui2

import (
	"strings"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

func TestUndoSlashRestoresCheckpointThenReportsNothing(t *testing.T) {
	sim := newSim(t, 96, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{checkpoints: []CheckpointInfo{{ID: "c1", Path: "notes.txt"}}}
	sh := New(Options{App: app, SessionName: "undo", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/undo")
	waitForUI(t, app, "checkpoint undone", func() bool {
		backend.mu.Lock()
		defer backend.mu.Unlock()
		return len(backend.checkpointOps) == 1 && backend.checkpointOps[0] == "undo:c1" &&
			strings.Contains(strings.Join(entriesText(sh), "\n"), "Undid last checkpoint: notes.txt")
	})
	uiEval(t, app, func() bool { sh.Submit("/undo"); return true })
	waitForUI(t, app, "nothing to undo", func() bool {
		return strings.Contains(strings.Join(entriesText(sh), "\n"), "Nothing to undo.")
	})
}
