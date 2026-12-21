package tui2

import (
	"strings"
	"testing"
	"time"

	"github.com/topcheer/go-opentui/opentui"
)

// The SubAgents section is a stacked list between the TODO list and the stats
// block. Each boundary gets one structural blank row so the three blocks never
// read as a single list; the rows exist only while both neighbours are shown.
func TestSidebarStructuralGapsAroundSubAgents(t *testing.T) {
	sim := newSim(t, 100, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "gaps", Backend: &fakeBackend{}})
	sh.elapsedTickInterval = 20 * time.Millisecond
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	if sh.sidebarGapAgentsDash == nil || sh.sidebarGapTodoAgents == nil {
		t.Fatal("structural gap nodes missing from the sidebar")
	}
	if sh.sidebarGapAgentsDash.Visible || sh.sidebarGapTodoAgents.Visible {
		t.Fatal("SubAgents gaps visible while the SubAgents section is hidden")
	}

	sh.HandleAgentUpdate(AgentUpdate{ID: "a-1", Name: "explorer", Kind: "subagent", Status: "working", CurrentTool: "read_file"})
	waitText(t, app, sim, "SUBAGENTS 1/1")
	if !uiEval(t, app, func() bool { return sh.sidebarGapAgentsDash.Visible }) {
		t.Fatal("no blank row between the SubAgents list and the stats block")
	}
	if uiEval(t, app, func() bool { return sh.sidebarGapTodoAgents.Visible }) {
		t.Fatal("TODO gap visible without a TODO section")
	}

	uiEval(t, app, func() bool {
		sh.syncTodosFromTool("todo_write", todoArgs("pending|write tests", "completed|ship"))
		return true
	})
	waitText(t, app, sim, "TODO 1/2")
	if !uiEval(t, app, func() bool { return sh.sidebarGapTodoAgents.Visible }) {
		t.Fatal("no blank row between the TODO list and the SubAgents section")
	}

	// Geometry: the blank rows really sit between the neighbouring sections.
	text := uiText(t, app, sim)
	yTodo := rowContaining(text, "TODO 1/2")
	yLastTodo := rowContaining(text, "ship")
	yAgents := rowContaining(text, "SUBAGENTS")
	yInput := rowContaining(text, "input")
	if yTodo < 0 || yLastTodo <= yTodo || yAgents <= yLastTodo+1 || yInput <= yAgents+1 {
		t.Fatalf("sections touch: TODO at %d, last todo at %d, SUBAGENTS at %d, stats at %d:\n%s", yTodo, yLastTodo, yAgents, yInput, text)
	}
	lines := strings.Split(text, "\n")
	// Only the sidebar column (right of the "│" separator) must be blank; the
	// chat panel on the left keeps rendering its own text on those rows.
	sidebarPart := func(y int) string {
		if _, right, ok := strings.Cut(lines[y], "│"); ok {
			return strings.TrimSpace(right)
		}
		return strings.TrimSpace(lines[y])
	}
	if sidebarPart(yLastTodo+1) != "" {
		t.Fatalf("row below the TODO list is not blank: %q", lines[yLastTodo+1])
	}
	if sidebarPart(yInput-1) != "" {
		t.Fatalf("row above the stats block is not blank: %q", lines[yInput-1])
	}
}

// A short column shrinks the SubAgents section first; once it is gone its gaps
// must go with it so no orphan blank rows eat the remaining rows.
func TestSidebarStructuralGapsFollowSubAgentsVisibility(t *testing.T) {
	sim := newSim(t, 100, 12)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "gaps-dense", Backend: &fakeBackend{}})
	sh.elapsedTickInterval = 20 * time.Millisecond
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	sh.HandleAgentUpdate(AgentUpdate{ID: "a-1", Name: "explorer", Kind: "subagent", Status: "working", CurrentTool: "read_file"})
	uiEval(t, app, func() bool {
		sh.rebuildSidebar()
		return true
	})
	agentsShown := uiEval(t, app, func() bool { return sh.agentSidebar.node.Visible && sh.agentSidebar.node.Bounds.H > 0 })
	gapShown := uiEval(t, app, func() bool { return sh.sidebarGapAgentsDash.Visible })
	if agentsShown != gapShown {
		t.Fatalf("SubAgents shown=%v but its gap shown=%v; the gap must track the section", agentsShown, gapShown)
	}
}
