package tui2

import (
	"context"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

func TestSubagentStreamingEntryAndPanel(t *testing.T) {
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
	waitText(t, app, sim, "subagent · sa-1")
	waitText(t, app, sim, "click")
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
}

func TestSwarmTeammateUpdateStreamsInLivePanel(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "swarm", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	sh.HandleAgentUpdate(AgentUpdate{ID: "tm-2", Name: "coder", Kind: "teammate", TeamID: "team-1", Status: "working"})
	sh.HandleAgentUpdate(AgentUpdate{ID: "tm-2", Kind: "teammate", StreamKind: "text", Text: "hello from teammate"})
	waitText(t, app, sim, "teammate · coder · working")
	waitNoText(t, app, sim, "hello from teammate")
	idx := uiEval(t, app, func() int {
		for i, e := range sh.entries {
			if e.Kind == EntrySubagent && e.Agent.ID == "tm-2" {
				return i
			}
		}
		return -1
	})
	if idx < 0 {
		t.Fatal("teammate row not found")
	}
	uiEval(t, app, func() bool {
		row := sh.buildEntryRow(idx)
		row.EventFunc(row, &core.Event{Type: core.EventMouse, Mouse: core.MouseEvent{Action: core.MouseClick}})
		return true
	})
	waitForUI(t, app, "teammate live panel opens", func() bool { return sh.agentLivePanel != nil })
	waitText(t, app, sim, "hello from teammate")
	sh.HandleAgentUpdate(AgentUpdate{ID: "tm-2", Kind: "teammate", Status: "done", Result: "teammate done", Done: true})
	waitText(t, app, sim, "teammate done")
	waitForUI(t, app, "teammate snapshot done", func() bool {
		snaps := sh.AgentSnapshot()
		return len(snaps) == 1 && snaps[0].Done && snaps[0].Kind == "teammate" && snaps[0].TeamID == "team-1"
	})
}

func TestSubagentRowClickOpensLivePanelAndFollowsOutput(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "agent-click", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	sh.HandleAgentUpdate(AgentUpdate{ID: "sa-click", Name: "explorer", Kind: "subagent", Status: "working", StreamKind: "text", Text: "first line"})
	waitText(t, app, sim, "click")

	idx := uiEval(t, app, func() int {
		for i, e := range sh.entries {
			if e.Kind == EntrySubagent {
				return i
			}
		}
		return -1
	})
	if idx < 0 {
		t.Fatal("subagent row not found")
	}
	clicked := uiEval(t, app, func() bool {
		row := sh.buildEntryRow(idx)
		if row.EventFunc == nil {
			return false
		}
		row.EventFunc(row, &core.Event{Type: core.EventMouse, Mouse: core.MouseEvent{Action: core.MouseClick}})
		return true
	})
	if !clicked {
		t.Fatal("subagent row is not clickable")
	}
	waitForUI(t, app, "agent loop panel opens", func() bool { return sh.agentLivePanel != nil })
	waitText(t, app, sim, "Agent loop")
	if got := uiEval(t, app, func() string {
		item, ok := sh.agentLivePanel.selected()
		if !ok {
			return ""
		}
		return item.ID
	}); got != "sa-click" {
		t.Fatalf("selected agent = %q, want sa-click", got)
	}
	waitText(t, app, sim, "first line")

	long := strings.Repeat("stream line\n", 60) + "tail line"
	sh.HandleAgentUpdate(AgentUpdate{ID: "sa-click", Kind: "subagent", StreamKind: "text", Text: long})
	waitText(t, app, sim, "tail line")
	waitForUI(t, app, "agent loop follows output", func() bool {
		sc := sh.agentLivePanel.detailScroll
		return sc != nil && sc.MaxOffset() > 0 && sc.Offset() == sc.MaxOffset()
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "agent loop closes", func() bool { return sh.agentLivePanel == nil })
	waitForUI(t, app, "focus returns to composer", func() bool { return app.Focused() == sh.composer.Node })
}

func TestSpawnToolRowClickOpensAgentLoop(t *testing.T) {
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
			startRun(t, app)
			waitText(t, app, sim, "Ask a question")
			uiEval(t, app, func() bool {
				sh.applyToolResult(provider.ToolCallDelta{
					ID:        "tool-" + tc.name,
					Name:      tc.tool,
					Arguments: []byte(`{"task":"investigate"}`),
				}, tc.result, false)
				return true
			})
			sh.HandleAgentUpdate(AgentUpdate{ID: tc.agentID, Name: tc.agentID, Kind: tc.agentKnd, Status: "working", StreamKind: "text", Text: "agent output"})
			waitForUI(t, app, "spawn agent tracked", func() bool {
				return sh.agents[tc.agentID] != nil
			})
			idx := uiEval(t, app, func() int {
				for i, e := range sh.entries {
					if e.Kind == EntryTool && e.Tool.Name == tc.tool {
						return i
					}
				}
				return -1
			})
			if idx < 0 {
				t.Fatalf("%s row not found", tc.tool)
			}
			uiEval(t, app, func() bool {
				row := sh.buildEntryRow(idx)
				row.EventFunc(row, &core.Event{Type: core.EventMouse, Mouse: core.MouseEvent{Action: core.MouseClick}})
				return true
			})
			waitForUI(t, app, "spawn tool live panel opens", func() bool { return sh.agentLivePanel != nil })
			if got := uiEval(t, app, func() string {
				item, ok := sh.agentLivePanel.selected()
				if !ok {
					return ""
				}
				return item.ID
			}); got != tc.agentID {
				t.Fatalf("selected agent = %q, want %q", got, tc.agentID)
			}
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
	md := uiEval(t, app, func() string { return sh.transcriptMarkdown() })
	for _, want := range []string{"### Agent", "researcher", "searching docs", "found answer"} {
		if !strings.Contains(md, want) {
			t.Fatalf("export missing %q:\n%s", want, md)
		}
	}
	hay := uiEval(t, app, func() string {
		for _, e := range sh.entries {
			if e.Kind == EntrySubagent {
				return sh.entrySearchText(e) + " " + sh.searchRoleLabel(e)
			}
		}
		return ""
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
