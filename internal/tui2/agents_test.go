package tui2

import (
	"context"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/provider"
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
	waitText(t, app, sim, "first chunk")
	waitText(t, app, sim, "AGENT · subagent")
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

func TestSwarmTeammateUpdateStreamsInTranscript(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "swarm", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	sh.HandleAgentUpdate(AgentUpdate{ID: "tm-2", Name: "coder", Kind: "teammate", TeamID: "team-1", Status: "working"})
	sh.HandleAgentUpdate(AgentUpdate{ID: "tm-2", Kind: "teammate", StreamKind: "text", Text: "hello from teammate"})
	waitText(t, app, sim, "AGENT · teammate · coder · working")
	waitText(t, app, sim, "hello from teammate")
	sh.HandleAgentUpdate(AgentUpdate{ID: "tm-2", Kind: "teammate", Status: "done", Result: "teammate done", Done: true})
	waitText(t, app, sim, "teammate done")
	waitForUI(t, app, "teammate snapshot done", func() bool {
		snaps := sh.AgentSnapshot()
		return len(snaps) == 1 && snaps[0].Done && snaps[0].Kind == "teammate" && snaps[0].TeamID == "team-1"
	})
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
