package tui2

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestGoalSlashSetsStrategistAutopilotGoal(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	sh := New(Options{App: app, SessionName: "goal", Backend: backend, GoalProvider: func() string {
		return "# Goal graph\n\n1/2 nodes complete"
	}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/goal Make the opentui TUI the flagship interface")
	waitForUI(t, app, "goal set", func() bool {
		if len(sh.entries) == 0 {
			return false
		}
		last := sh.entries[len(sh.entries)-1]
		if last.Kind != EntrySystem || !strings.Contains(last.Text, "Autopilot goal set: Make the opentui TUI") {
			return false
		}
		backend.mu.Lock()
		defer backend.mu.Unlock()
		return backend.goal == "Make the opentui TUI the flagship interface"
	})

	// /goal with no argument shows the active autopilot goal and the graph.
	typeAndEnter(sim, "/goal")
	waitText(t, app, sim, "Goal graph")
	waitText(t, app, sim, "Active autopilot goal")
	waitText(t, app, sim, "Make the opentui TUI the flagship interface")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "goal dialog closed", func() bool { return !sh.goalOpen })

	typeAndEnter(sim, "/goal clear")
	waitForUI(t, app, "goal cleared", func() bool {
		backend.mu.Lock()
		defer backend.mu.Unlock()
		return backend.goal == "" && strings.Contains(sh.entries[len(sh.entries)-1].Text, "Autopilot goal cleared")
	})
}
