package tui2

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/go-opentui/opentui"
)

func TestComposerUpDownRecallsPromptHistory(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	sh := New(Options{App: app, SessionName: "hist", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "first prompt")
	waitForUI(t, app, "first done", func() bool { return !sh.running })
	waitForUI(t, app, "focus after first", func() bool { return app.Focused() == sh.composer.Node })
	typeAndEnter(sim, "second prompt")
	waitForUI(t, app, "second done", func() bool { return !sh.running })
	waitForUI(t, app, "focus after second", func() bool { return app.Focused() == sh.composer.Node })

	sim.InjectKey(tcell.KeyUp, 0, 0)
	waitForUI(t, app, "up recalls newest", func() bool { return sh.composer.Value() == "second prompt" })
	sim.InjectKey(tcell.KeyUp, 0, 0)
	waitForUI(t, app, "up recalls older", func() bool { return sh.composer.Value() == "first prompt" })
	sim.InjectKey(tcell.KeyDown, 0, 0)
	waitForUI(t, app, "down returns newer", func() bool { return sh.composer.Value() == "second prompt" })
	sim.InjectKey(tcell.KeyDown, 0, 0)
	waitForUI(t, app, "down clears at end", func() bool { return sh.composer.Value() == "" })

	// Editing recalled text leaves history browse mode.
	sim.InjectKey(tcell.KeyUp, 0, 0)
	waitForUI(t, app, "recall before edit", func() bool { return sh.composer.Value() == "second prompt" })
	sim.InjectKeyBytes([]byte(" edited"))
	waitForUI(t, app, "editing exits history mode", func() bool {
		return sh.composer.Value() == "second prompt edited" && sh.historyNav == -1
	})
}

func TestCheckpointsPanelAndUndoCommands(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{checkpoints: []CheckpointInfo{
		{ID: "c2", Path: "/tmp/b.go", ToolCall: "edit_file", RunID: "r1"},
		{ID: "c1", Path: "/tmp/a.go", ToolCall: "write_file"},
	}}
	sh := New(Options{App: app, SessionName: "cp", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/checkpoints")
	waitText(t, app, sim, "File checkpoints")
	waitText(t, app, sim, "b.go")
	waitText(t, app, sim, "a.go")
	// Enter reverts the selected (newest) checkpoint.
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "revert selected checkpoint", func() bool {
		backend.mu.Lock()
		defer backend.mu.Unlock()
		return len(backend.checkpointOps) == 1 && backend.checkpointOps[0] == "revert:c2"
	})
	waitForUI(t, app, "reverted row removed", func() bool {
		return sh.checkpointsPanel != nil && len(sh.checkpointsPanel.sel.Items) == 1 && sh.checkpointsPanel.sel.Items[0].ID == "c1"
	})
	// Ctrl+Z undoes the next latest checkpoint.
	sim.InjectKey(tcell.KeyCtrlZ, 0, 0)
	waitForUI(t, app, "undo latest from panel", func() bool {
		backend.mu.Lock()
		defer backend.mu.Unlock()
		return len(backend.checkpointOps) == 2 && backend.checkpointOps[1] == "undo:c1"
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "composer focus after checkpoints", func() bool { return app.Focused() == sh.composer.Node })

	// /undo with no checkpoints reports an error row (no panic).
	typeAndEnter(sim, "/undo")
	waitText(t, app, sim, "Undo failed: nothing to undo")
	waitForUI(t, app, "composer focus after undo", func() bool { return app.Focused() == sh.composer.Node })
}

func TestDebugPanelShowsRingEntries(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "debug", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	debug.Log("tui2", "debug probe value=%d", 7)
	typeAndEnter(sim, "/debug")
	waitText(t, app, sim, "Debug log")
	waitText(t, app, sim, "debug probe value=7")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "composer focus after debug", func() bool { return app.Focused() == sh.composer.Node })
}
