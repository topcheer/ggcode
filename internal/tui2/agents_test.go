package tui2

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

// clickSidebarAgentRow clicks the sidebar SubAgents row whose text contains
// name and returns the row's line.
func clickSidebarAgentRow(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, name string) string {
	t.Helper()
	text := waitText(t, app, sim, name)
	lines := strings.Split(text, "\n")
	y := rowContaining(text, name)
	if y < 0 {
		t.Fatalf("sidebar row %q not found:\n%s", name, text)
	}
	line := lines[y]
	clickCell(t, sim, strings.Index(line, name)+1, y)
	return line
}

func TestSubagentStreamingFeedsSidebarAndPanel(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	release := make(chan struct{})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventSubagentDelta, Subagent: &provider.SubagentEvent{ID: "sa-1", Kind: "text", Text: "first chunk "}})
		<-release
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventSubagentDelta, Subagent: &provider.SubagentEvent{ID: "sa-1", Kind: "text", Text: "second chunk"}})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventSubagentDone, Subagent: &provider.SubagentEvent{ID: "sa-1", Result: "final report"}})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "leader done"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "agents", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "delegate")
	// Progress shows in the sidebar SubAgents section and the status strip,
	// never as a main-transcript row.
	waitText(t, app, sim, "SUBAGENTS 1/1")
	waitText(t, app, sim, "sa-1")
	waitText(t, app, sim, "\u25c6 1 agents")
	waitNoText(t, app, sim, "subagent \u00b7 sa-1")
	if got := uiEval(t, app, func() int {
		n := 0
		for _, e := range sh.entries {
			if e.Kind == EntrySubagent {
				n++
			}
		}
		return n
	}); got != 0 {
		t.Fatalf("subagent progress rendered %d transcript rows, want 0", got)
	}
	if got := uiEval(t, app, func() int { return len(sh.agentEntries) }); got != 1 {
		t.Fatalf("tracked agent entries = %d, want 1", got)
	}
	// Open the live panel while the subagent is still streaming.
	typeAndEnter(sim, "/agents")
	waitText(t, app, sim, "Agents & teams")
	waitText(t, app, sim, "first chunk")
	close(release)
	waitForUI(t, app, "subagent completes in panel", func() bool {
		snaps := sh.AgentSnapshot()
		return len(snaps) == 1 && snaps[0].Done && snaps[0].Text == "first chunk second chunk" && snaps[0].Result == "final report"
	})
	waitText(t, app, sim, "second chunk")
	waitText(t, app, sim, "final report")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Agents & teams")
	waitText(t, app, sim, "leader done")
	// The frozen duration is stamped on completion.
	if got := uiEval(t, app, func() time.Duration { return sh.agents["sa-1"].Duration }); got <= 0 {
		t.Fatalf("completed agent duration = %v, want > 0", got)
	}
}

func TestSwarmTeammateUpdateStreamsInSidebarAndView(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "swarm", Backend: &fakeBackend{}})
	sh.elapsedTickInterval = 20 * time.Millisecond
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	sh.HandleAgentUpdate(AgentUpdate{ID: "tm-2", Name: "coder", Kind: "teammate", TeamID: "team-1", Status: "working"})
	sh.HandleAgentUpdate(AgentUpdate{ID: "tm-2", Kind: "teammate", StreamKind: "text", Text: "hello from teammate"})
	waitText(t, app, sim, "SUBAGENTS 1/1")
	waitNoText(t, app, sim, "hello from teammate")
	if got := uiEval(t, app, func() int {
		n := 0
		for _, e := range sh.entries {
			if e.Kind == EntrySubagent {
				n++
			}
		}
		return n
	}); got != 0 {
		t.Fatalf("teammate progress rendered %d transcript rows, want 0", got)
	}
	clickSidebarAgentRow(t, app, sim, "coder")
	waitForUI(t, app, "teammate view opens", func() bool { return sh.agentView != nil && sh.agentView.agentID == "tm-2" })
	waitText(t, app, sim, "coder \u00b7 working")
	waitText(t, app, sim, "teammate")
	waitText(t, app, sim, "hello from teammate")
	sh.HandleAgentUpdate(AgentUpdate{ID: "tm-2", Kind: "teammate", Status: "done", Result: "teammate done", Done: true})
	waitText(t, app, sim, "teammate done")
	waitForUI(t, app, "teammate snapshot done", func() bool {
		snaps := sh.AgentSnapshot()
		return len(snaps) == 1 && snaps[0].Done && snaps[0].Kind == "teammate" && snaps[0].TeamID == "team-1"
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "teammate view closes", func() bool { return sh.agentView == nil })
	waitNoText(t, app, sim, "hello from teammate")
}

func TestSidebarAgentRowClickOpensViewAndFollowsOutput(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "agent-click", Backend: &fakeBackend{}})
	sh.elapsedTickInterval = 20 * time.Millisecond
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	sh.HandleAgentUpdate(AgentUpdate{ID: "sa-click", Name: "explorer", Kind: "subagent", Status: "working", StreamKind: "text", Text: "first line"})
	line := clickSidebarAgentRow(t, app, sim, "explorer")
	if !strings.Contains(line, "\u25cf") {
		t.Fatalf("running agent row lacks its status dot: %q", line)
	}
	waitForUI(t, app, "agent view opens", func() bool { return sh.agentView != nil && sh.agentView.agentID == "sa-click" })
	waitText(t, app, sim, "Agent view")
	waitText(t, app, sim, "first line")

	long := strings.Repeat("stream line\n\n", 60) + "tail line"
	sh.HandleAgentUpdate(AgentUpdate{ID: "sa-click", Kind: "subagent", StreamKind: "text", Text: long})
	waitText(t, app, sim, "tail line")
	waitForUI(t, app, "agent view follows output", func() bool {
		l := sh.agentView.list
		return l.MaxOffset() > 0 && l.Offset() == l.MaxOffset()
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "agent view closes", func() bool { return sh.agentView == nil })
	waitForUI(t, app, "focus returns to composer", func() bool { return app.Focused() == sh.composer.Node })
}

func TestSpawnToolResultsStayOutOfTranscriptAndAgentOpensFromSidebar(t *testing.T) {
	cases := []struct {
		name     string
		tool     string
		result   string
		agentID  string
		agentKnd string
	}{
		{
			name:     "spawn_agent",
			tool:     "spawn_agent",
			result:   "Sub-agent spawned with ID: sa-tool\nIt runs asynchronously.",
			agentID:  "sa-tool",
			agentKnd: "subagent",
		},
		{
			name:     "teammate_spawn",
			tool:     "teammate_spawn",
			result:   `{"ID":"tm-tool","Name":"coder","Status":"idle"}`,
			agentID:  "tm-tool",
			agentKnd: "teammate",
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			sim := newSim(t, 110, 32)
			app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
			sh := New(Options{App: app, SessionName: "spawn-tool-" + tc.name, Backend: &fakeBackend{}})
			sh.elapsedTickInterval = 20 * time.Millisecond
			startRun(t, app)
			waitText(t, app, sim, "Ask a question")
			uiEval(t, app, func() bool {
				sh.applyToolChunk(provider.ToolCallDelta{ID: "tool-" + tc.name, Name: tc.tool, Arguments: []byte(`{"task":"investigate"}`)})
				sh.applyToolCallDone(provider.ToolCallDelta{ID: "tool-" + tc.name, Name: tc.tool, Arguments: []byte(`{"task":"investigate"}`)})
				sh.applyToolResult(provider.ToolCallDelta{
					ID:        "tool-" + tc.name,
					Name:      tc.tool,
					Arguments: []byte(`{"task":"investigate"}`),
				}, tc.result, false)
				return true
			})
			if got := uiEval(t, app, func() int {
				n := 0
				for _, e := range sh.entries {
					if e.Kind == EntryTool && e.Tool.Name == tc.tool {
						n++
					}
				}
				return n
			}); got != 0 {
				t.Fatalf("%s rendered %d transcript rows, want 0", tc.tool, got)
			}
			sh.HandleAgentUpdate(AgentUpdate{ID: tc.agentID, Name: tc.agentID, Kind: tc.agentKnd, Status: "working", StreamKind: "text", Text: "agent output"})
			waitForUI(t, app, "spawn agent tracked", func() bool {
				return sh.agents[tc.agentID] != nil
			})
			clickSidebarAgentRow(t, app, sim, tc.agentID)
			waitForUI(t, app, "agent view opens", func() bool { return sh.agentView != nil && sh.agentView.agentID == tc.agentID })
			waitText(t, app, sim, "agent output")
		})
	}
}

func TestSubagentEntriesIncludedInExportFindAndInfo(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "agents-export", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	sh.HandleAgentUpdate(AgentUpdate{ID: "sa-9", Name: "researcher", Kind: "subagent", Status: "streaming", StreamKind: "text", Text: "searching docs"})
	sh.HandleAgentUpdate(AgentUpdate{ID: "sa-9", Name: "researcher", Kind: "subagent", Status: "done", Result: "found answer", Done: true})
	waitForUI(t, app, "agent done", func() bool {
		snaps := sh.AgentSnapshot()
		return len(snaps) == 1 && snaps[0].Done && snaps[0].Result == "found answer"
	})
	// No transcript row, but the tracked entry keeps the agent's output.
	if got := uiEval(t, app, func() int {
		n := 0
		for _, e := range sh.entries {
			if e.Kind == EntrySubagent {
				n++
			}
		}
		return n
	}); got != 0 {
		t.Fatalf("agent progress rendered %d transcript rows, want 0", got)
	}
	md := uiEval(t, app, func() string { return sh.transcriptMarkdown() })
	for _, want := range []string{"### Agent", "researcher", "searching docs", "found answer"} {
		if !strings.Contains(md, want) {
			t.Fatalf("export missing %q:\n%s", want, md)
		}
	}
	hay := uiEval(t, app, func() string {
		e := sh.agentEntries["sa-9"]
		if e == nil {
			return ""
		}
		return sh.entrySearchText(e) + " " + sh.searchRoleLabel(e)
	})
	for _, want := range []string{"researcher", "searching docs", "found answer", "AGENT"} {
		if !strings.Contains(hay, want) {
			t.Fatalf("find search text missing %q: %q", want, hay)
		}
	}
	info := uiEval(t, app, func() string { return sh.sessionInfoText() })
	if !strings.Contains(info, "1 agent") {
		t.Fatalf("session info missing agent count:\n%s", info)
	}
}

// TestAgentViewOpenersCoverListPanelsAndAgentsDialog pins the keyboard path
// into the full-screen view: Enter inside the agent list panels and the
// /agents overview closes the list and opens the selected/primary agent.
func TestAgentViewOpenersCoverListPanelsAndAgentsDialog(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "agent-openers", Backend: &fakeBackend{}})
	sh.elapsedTickInterval = 20 * time.Millisecond
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	// Shell methods mutate the node tree; with App.Run rendering on its own
	// goroutine they run on the UI thread, as production events do.
	uiEval(t, app, func() bool {
		sh.HandleAgentUpdate(AgentUpdate{ID: "a-running", Name: "runner", Kind: "subagent", Status: "working", StreamKind: "text", Text: "running text"})
		sh.HandleAgentUpdate(AgentUpdate{ID: "a-done", Name: "finisher", Kind: "subagent", Status: "done", Result: "finished text", Done: true})
		return true
	})

	// Subagents list panel: Enter opens the selected (first) agent.
	uiEval(t, app, func() bool { sh.OpenSubagents(); return true })
	waitText(t, app, sim, "Subagents")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "view opens from subagents panel", func() bool {
		return sh.agentView != nil && sh.agentView.agentID == "a-running" && sh.subagentsPanel == nil
	})
	waitText(t, app, sim, "running text")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "view closes", func() bool { return sh.agentView == nil })

	// /agents overview: Enter opens the first running agent.
	uiEval(t, app, func() bool { sh.OpenAgents(); return true })
	waitText(t, app, sim, "Agents & teams")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "view opens from agents dialog", func() bool {
		return sh.agentView != nil && sh.agentView.agentID == "a-running" && !sh.agentsOpen
	})
	waitNoText(t, app, sim, "Agents & teams")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "view closes", func() bool { return sh.agentView == nil })

	// With nothing running, Enter targets the most recent agent.
	uiEval(t, app, func() bool {
		sh.agents["a-running"].Done = true
		sh.agents["a-running"].Status = "done"
		return true
	})
	uiEval(t, app, func() bool { sh.OpenAgents(); return true })
	waitText(t, app, sim, "Agents & teams")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "view opens for the latest agent", func() bool {
		return sh.agentView != nil && sh.agentView.agentID == "a-done"
	})
}
