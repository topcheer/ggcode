package tui2

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// toolEntryNames lists the main-transcript tool rows on the UI thread.
func toolEntryNames(t *testing.T, app *opentui.App, sh *Shell) []string {
	t.Helper()
	return uiEval(t, app, func() []string {
		var names []string
		for _, e := range sh.entries {
			if e.Kind == EntryTool {
				names = append(names, e.Tool.Name)
			}
		}
		return names
	})
}

// waitTextRe waits until the screen matches re (like waitText, for patterns).
func waitTextRe(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, re *regexp.Regexp) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		last = uiText(t, app, sim)
		if re.MatchString(last) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q; screen:\n%s", re, last)
}

// --- A. Hidden agent-orchestration rows ---------------------------------------

func TestHiddenAgentToolPredicate(t *testing.T) {
	cases := []struct {
		name   string
		hidden bool
	}{
		{"spawn_agent", true},
		{"list_agents", true},
		{"team_create", true},
		{"teammate_spawn", true},
		{"teammate_shutdown", true},
		{"cancel_agent", true},
		{"subagent_context", true},
		{"task_create", true},
		{"swarm_task_create", true},
		{"cron_create", true},
		{"use_namedagent", true},
		{"SPAWN_AGENT", true},
		{"  spawn_agent  ", true},
		// Keep-list: results the user reads in the transcript.
		{"delegate", false},
		{"leader_inbox", false},
		{"teammate_results", false},
		{"team_review_digest", false},
		{"wait_agent", false},
		// Unrelated families and unknown names stay visible.
		{"read_file", false},
		{"run_command", false},
		{"mcp__server__tool", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := hiddenAgentTool(tc.name); got != tc.hidden {
			t.Errorf("hiddenAgentTool(%q) = %v, want %v", tc.name, got, tc.hidden)
		}
	}
}

func TestAgentOrchestrationToolsRenderNoTranscriptRow(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "hidden-tools", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	uiEval(t, app, func() bool {
		for _, name := range []string{"spawn_agent", "list_agents", "team_create"} {
			args := []byte(`{"task":"investigate"}`)
			sh.applyToolChunk(provider.ToolCallDelta{ID: "c-" + name, Name: name, Arguments: args})
			sh.applyToolCallDone(provider.ToolCallDelta{ID: "c-" + name, Name: name, Arguments: args})
			sh.applyToolResult(provider.ToolCallDelta{ID: "c-" + name, Name: name}, "ok", false)
		}
		// A nameless first chunk creates a placeholder row; once the name
		// arrives the hidden tool must drop it again.
		sh.applyToolChunk(provider.ToolCallDelta{ID: "c-late", Arguments: []byte(`{`)})
		sh.applyToolChunk(provider.ToolCallDelta{ID: "c-late", Name: "teammate_spawn", Arguments: []byte(`{}`)})
		sh.applyToolResult(provider.ToolCallDelta{ID: "c-late", Name: "teammate_spawn"}, `{"ID":"tm-1"}`, false)
		for _, name := range []string{"delegate", "leader_inbox"} {
			sh.applyToolResult(provider.ToolCallDelta{ID: "r-" + name, Name: name, Arguments: []byte(`{}`)}, name+" result", false)
		}
		return true
	})
	if got, want := toolEntryNames(t, app, sh), []string{"delegate", "leader_inbox"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("tool rows = %v, want %v", got, want)
	}
	waitText(t, app, sim, "Delegate")
	waitText(t, app, sim, "Leader Inbox")
	for _, unwanted := range []string{"spawn_agent", "list_agents", "team_create", "teammate_spawn"} {
		waitNoText(t, app, sim, unwanted)
	}
}

func TestRestoredHistoryDropsAgentOrchestrationTools(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "restore", Backend: &fakeBackend{}, Messages: []Message{
		{Role: "user", Text: "hi"},
		{Role: "tool", ToolName: "spawn_agent", ToolResult: "spawned"},
		{Role: "tool", ToolName: "delegate", ToolResult: "delegated"},
	}})
	startRun(t, app)
	if got, want := toolEntryNames(t, app, sh), []string{"delegate"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("restored tool rows = %v, want %v", got, want)
	}
	// Shell methods mutate the node tree; with App.Run rendering on its own
	// goroutine they must run on the UI thread, as production events do.
	uiEval(t, app, func() bool {
		sh.SetMessages([]Message{
			{Role: "tool", ToolName: "team_create", ToolResult: "ok"},
			{Role: "tool", ToolName: "wait_agent", ToolResult: "done"},
		})
		return true
	})
	if got, want := toolEntryNames(t, app, sh), []string{"wait_agent"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("switched tool rows = %v, want %v", got, want)
	}
	uiEval(t, app, func() bool {
		sh.AppendMessage(Message{Role: "tool", ToolName: "list_agents", ToolResult: "[]"})
		return true
	})
	if got, want := toolEntryNames(t, app, sh), []string{"wait_agent"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("append hidden tool changed rows to %v, want %v", got, want)
	}
	uiEval(t, app, func() bool {
		sh.AppendMessage(Message{Role: "tool", ToolName: "teammate_results", ToolResult: "x"})
		return true
	})
	if got, want := toolEntryNames(t, app, sh), []string{"wait_agent", "teammate_results"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("append keep-list tool rows = %v, want %v", got, want)
	}
}

func TestFindJumpsFromAgentHitToFullScreenView(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "agents-find", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	sh.HandleAgentUpdate(AgentUpdate{ID: "sa-find", Name: "sleuth", Kind: "subagent", Status: "streaming", StreamKind: "text", Text: "needle in agent output"})
	waitForUI(t, app, "agent tracked", func() bool { return sh.agents["sa-find"] != nil })
	// Not a transcript row, yet find still indexes it.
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
	sim.InjectKey(tcell.KeyCtrlF, 0, 0)
	waitText(t, app, sim, "Find in transcript")
	sim.InjectKeyBytes([]byte("needle in agent"))
	waitText(t, app, sim, "AGENT \u00b7 sleuth")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "agent view opens from find", func() bool {
		return sh.agentView != nil && sh.agentView.agentID == "sa-find" && !sh.findOpen
	})
	waitText(t, app, sim, "needle in agent output")
	waitNoText(t, app, sim, "Find in transcript")
}

// --- B. Sidebar SubAgents section ---------------------------------------------

// assertSidebarSectionsDoNotOverlap checks that the sidebar column stacks its
// visible sections without overlap. Node bounds are written by App.Run's
// layout pass, so they are read on the UI thread (race-clean).
func assertSidebarSectionsDoNotOverlap(t *testing.T, app *opentui.App, sh *Shell) {
	t.Helper()
	var overlap string
	uiEval(t, app, func() bool {
		var prev *core.Node
		for _, ch := range sh.sidebarWrap.ChildNodes {
			if !ch.Visible || ch.Bounds.H <= 0 {
				continue
			}
			if prev != nil && ch.Bounds.Y < prev.Bounds.Bottom() {
				overlap = fmt.Sprintf("sidebar overlap: %s (bottom %d) vs %s (top %d)", prev.ID, prev.Bounds.Bottom(), ch.ID, ch.Bounds.Y)
				return true
			}
			prev = ch
		}
		return true
	})
	if overlap != "" {
		t.Fatal(overlap)
	}
}

func TestSidebarSubAgentsSectionListsAgents(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "agents-sidebar", Backend: &fakeBackend{}})
	sh.elapsedTickInterval = 20 * time.Millisecond
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	// Hidden while no agent is tracked.
	waitNoText(t, app, sim, "SUBAGENTS")
	if uiEval(t, app, func() bool { return sh.agentSidebar.node.Visible }) {
		t.Fatal("SubAgents section visible without agents")
	}

	sh.HandleAgentUpdate(AgentUpdate{ID: "a-1", Name: "explorer", Kind: "subagent", Status: "working", CurrentTool: "read_file"})
	sh.HandleAgentUpdate(AgentUpdate{ID: "a-2", Name: "writer", Kind: "teammate", TeamID: "t", Status: "done", Done: true})
	uiEval(t, app, func() bool {
		sh.agents["a-1"].StartedAt = time.Now().Add(-65 * time.Second)
		sh.refreshAgentPanels()
		return true
	})
	waitText(t, app, sim, "SUBAGENTS 1/2")
	text := uiText(t, app, sim)
	lines := strings.Split(text, "\n")
	y1 := rowContaining(text, "explorer")
	y2 := rowContaining(text, "writer")
	if y1 < 0 || y2 < 0 {
		t.Fatalf("agent rows missing:\n%s", text)
	}
	if row := lines[y1]; !strings.Contains(row, "\u25cf") || !strings.Contains(row, "1m5s") || !strings.Contains(row, "read_file") {
		t.Fatalf("running row = %q, want status dot, elapsed and current tool", row)
	}
	if row := lines[y2]; !strings.Contains(row, "\u2713") || !strings.Contains(row, "done") {
		t.Fatalf("done row = %q, want check mark and done status", row)
	}
	if !uiEval(t, app, func() bool { return sh.agentTickStop != nil }) {
		t.Fatal("elapsed ticker not running while an agent works")
	}
	// The elapsed column advances on the ticker alone: no agent update is
	// pushed here, only the clock moves (simulated through StartedAt).
	uiEval(t, app, func() bool {
		sh.agents["a-1"].StartedAt = time.Now().Add(-125 * time.Second)
		return true
	})
	waitText(t, app, sim, "2m5s")
	waitNoText(t, app, sim, "1m5s")
	assertSidebarSectionsDoNotOverlap(t, app, sh)
	// The section sits between the History list and the dashboard.
	if got := uiEval(t, app, func() bool {
		return sh.agentSidebar.node.Bounds.Bottom() <= sh.sidebarDash.Bounds.Y && sh.agentSidebar.node.Bounds.Y >= sh.sidebarList.Node.Bounds.Bottom()
	}); !got {
		t.Fatal("SubAgents section is not between History and the dashboard")
	}

	// Row click opens that agent's full-screen view.
	clickCell(t, sim, strings.Index(lines[y1], "explorer")+1, y1)
	waitForUI(t, app, "agent view opens from sidebar row", func() bool {
		return sh.agentView != nil && sh.agentView.agentID == "a-1"
	})
	waitText(t, app, sim, "Agent view")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "agent view closes", func() bool { return sh.agentView == nil })

	// Header click opens the agent list.
	text = uiText(t, app, sim)
	yh := rowContaining(text, "SUBAGENTS")
	clickCell(t, sim, strings.Index(strings.Split(text, "\n")[yh], "SUBAGENTS")+2, yh)
	waitText(t, app, sim, "Agents & teams")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Agents & teams")

	// Alt+A opens the agent list from anywhere.
	sim.InjectKey(tcell.KeyRune, 'a', tcell.ModAlt)
	waitText(t, app, sim, "Agents & teams")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Agents & teams")

	// More than six agents collapse into "+N more"; the exact N depends on how
	// many rows the height budget grants the section.
	for i := 3; i <= 9; i++ {
		sh.HandleAgentUpdate(AgentUpdate{ID: fmt.Sprintf("a-%d", i), Name: fmt.Sprintf("agent-%d", i), Kind: "subagent", Status: "working"})
	}
	waitText(t, app, sim, "SUBAGENTS 8/9")
	waitTextRe(t, app, sim, regexp.MustCompile(`\+\d+ more`))
	if got := uiEval(t, app, func() bool {
		for _, r := range sh.agentSidebar.visibleRows(sh.agentSidebar.node.Bounds.H) {
			if r.agentID == "a-9" {
				return true
			}
		}
		return false
	}); got {
		t.Fatal("ninth agent rendered inline instead of folding into +N more")
	}
	if got := uiEval(t, app, func() int { return sh.agentSidebar.node.Bounds.H }); got < 2 || got > 8 {
		t.Fatalf("section height = %d, want between 2 (header + more) and 8 (header + 6 rows + more)", got)
	}

	// A tight but sidebar-visible terminal keeps the column stacked; the
	// narrow auto-hide rule still applies below 72 columns.
	resizeSim(t, sim, 76, 22)
	waitForUI(t, app, "layout applied after resize", func() bool { return sh.sidebarTerminalH == 22 && sh.agentSidebar.node.Bounds.W > 0 })
	assertSidebarSectionsDoNotOverlap(t, app, sh)
	if !uiEval(t, app, func() bool {
		return sh.agentSidebar.node.Visible && sh.agentSidebar.node.Bounds.H >= 1 && sh.agentSidebar.node.Bounds.H <= 6
	}) {
		t.Fatal("SubAgents section did not yield on a short terminal")
	}
	resizeSim(t, sim, 50, 22)
	waitForUI(t, app, "sidebar auto-hidden when narrow", func() bool { return !sh.sidebarWrap.Visible })
	resizeSim(t, sim, 100, 30)
	waitForUI(t, app, "sidebar restored", func() bool { return sh.sidebarWrap.Visible && sh.agentSidebar.node.Visible })
	waitText(t, app, sim, "SUBAGENTS 8/9")
}

// --- C. Full-screen agent view ------------------------------------------------

func TestAgentViewRendersSnapshotAndToggles(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	result := "package a\n" + strings.Repeat("// note line filling the preview\n", 20)
	backend.setAgentContext("sa-view",
		AgentContextEvent{Kind: AgentContextReasoning, Text: "weighing options"},
		AgentContextEvent{Kind: AgentContextText, Text: "**bold** plan"},
		AgentContextEvent{Kind: AgentContextToolCall, ToolID: "t1", ToolName: "read_file", ToolArgs: `{"path":"/tmp/a.go"}`},
		AgentContextEvent{Kind: AgentContextToolResult, ToolID: "t1", ToolName: "read_file", ToolResult: result},
	)
	sh := New(Options{App: app, SessionName: "view", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	sh.HandleAgentUpdate(AgentUpdate{ID: "sa-view", Name: "explorer", Kind: "subagent", Status: "working"})
	uiEval(t, app, func() bool { sh.OpenAgentView("sa-view"); return true })
	waitForUI(t, app, "agent view opens", func() bool { return sh.agentView != nil })
	waitText(t, app, sim, "Agent view")
	waitText(t, app, sim, "explorer \u00b7 working")
	waitText(t, app, sim, "subagent")
	// Text renders as Markdown; thinking starts collapsed while tool rows
	// show the same 12-line preview as the main panel.
	waitText(t, app, sim, "bold plan")
	waitText(t, app, sim, "Thinking \u00b7 16 chars")
	text := waitText(t, app, sim, "Read /tmp/a.go")
	if !strings.Contains(text, "click") {
		t.Fatalf("tool header missing the expand hint:\n%s", text)
	}
	waitText(t, app, sim, "package a")
	waitNoText(t, app, sim, "weighing options")
	waitText(t, app, sim, "esc back \u00b7 click rows to expand")
	waitNoText(t, app, sim, "structured events unavailable")

	// Clicking the tool row expands the full body with the main panel's
	// renderer (the hidden-line count leaves the header); clicking again
	// returns to the preview.
	hidden := regexp.MustCompile(`\+\d+ lines`).FindString(text)
	if hidden == "" {
		t.Fatalf("preview header missing the hidden-line count:\n%s", text)
	}
	clickCell(t, sim, 40, settledRowContaining(t, app, sim, "Read /tmp/a.go"))
	waitNoText(t, app, sim, hidden)
	waitNoText(t, app, sim, "weighing options")
	// The expanded body pushes the header off screen on a 32-row terminal;
	// the whole row is the click target, so click a visible body line.
	clickCell(t, sim, 40, settledRowContaining(t, app, sim, "// note line filling the preview"))
	waitText(t, app, sim, hidden)

	// Clicking the thinking row expands it as muted Markdown.
	clickCell(t, sim, 40, settledRowContaining(t, app, sim, "Thinking"))
	waitText(t, app, sim, "weighing options")

	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "agent view closes on esc", func() bool { return sh.agentView == nil })
	waitNoText(t, app, sim, "esc back")
	waitForUI(t, app, "focus returns to composer", func() bool { return app.Focused() == sh.composer.Node })
	// A fresh view starts from the preview again: the result's first line is
	// visible, the thinking block is collapsed.
	uiEval(t, app, func() bool { sh.OpenAgentView("sa-view"); return true })
	waitForUI(t, app, "agent view reopens", func() bool { return sh.agentView != nil })
	waitText(t, app, sim, "package a")
	waitNoText(t, app, sim, "weighing options")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "agent view closes", func() bool { return sh.agentView == nil })
}

// The ring coalesces deltas only within a 50 ms window, so a slow stream
// arrives as one reasoning event per chunk. The view must still show one
// thinking block per model block (like the main panel), not one row per
// chunk; a text event in between starts a new block.
func TestAgentViewMergesConsecutiveThinkingChunks(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.setAgentContext("sa-think",
		AgentContextEvent{Kind: AgentContextReasoning, Text: "The user "},
		AgentContextEvent{Kind: AgentContextReasoning, Text: "wants a "},
		AgentContextEvent{Kind: AgentContextReasoning, Text: "review."},
		AgentContextEvent{Kind: AgentContextText, Text: "Reading the diff first."},
		AgentContextEvent{Kind: AgentContextReasoning, Text: "Second thought"},
	)
	sh := New(Options{App: app, SessionName: "view-think", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	sh.HandleAgentUpdate(AgentUpdate{ID: "sa-think", Name: "reviewer", Kind: "subagent", Status: "working"})
	uiEval(t, app, func() bool { sh.OpenAgentView("sa-think"); return true })
	waitForUI(t, app, "agent view opens", func() bool { return sh.agentView != nil })
	text := waitText(t, app, sim, "Reading the diff first.")
	// One collapsed header per block, sized by the merged text (24 and 14
	// chars); the per-chunk sizes must not appear.
	for _, want := range []string{"Thinking \u00b7 24 chars", "Thinking \u00b7 14 chars"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing merged thinking header %q:\n%s", want, text)
		}
	}
	for _, stray := range []string{"Thinking \u00b7 9 chars", "Thinking \u00b7 8 chars", "Thinking \u00b7 7 chars"} {
		if strings.Contains(text, stray) {
			t.Fatalf("per-chunk thinking row %q leaked into the view:\n%s", stray, text)
		}
	}
	if n := strings.Count(text, "Thinking ·"); n != 2 {
		t.Fatalf("thinking rows = %d, want 2 (one per block):\n%s", n, text)
	}
	// Expanding the first block shows the merged text.
	clickCell(t, sim, 40, settledRowContaining(t, app, sim, "Thinking \u00b7 24 chars"))
	waitText(t, app, sim, "The user wants a review.")
}

func TestAgentViewFallsBackToLiveTextWithoutEventRing(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "view-fallback", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	sh.HandleAgentUpdate(AgentUpdate{ID: "sa-fb", Name: "solo", Kind: "subagent", Status: "thinking", StreamKind: "reasoning", Text: "quiet thoughts"})
	uiEval(t, app, func() bool { sh.OpenAgentView("sa-fb"); return true })
	waitForUI(t, app, "agent view opens", func() bool { return sh.agentView != nil })
	// The runtime exposed no ring: the view says so and shows the stream.
	waitText(t, app, sim, "structured events unavailable")
	waitText(t, app, sim, "Thinking \u00b7 14 chars")
	clickCell(t, sim, 40, rowContaining(uiText(t, app, sim), "Thinking"))
	waitText(t, app, sim, "quiet thoughts")
	if !uiEval(t, app, func() bool { return sh.agentView.fallback }) {
		t.Fatal("view did not record the fallback")
	}
	// Unknown IDs fall back to the agent list instead of opening an empty view.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "agent view closes", func() bool { return sh.agentView == nil })
	uiEval(t, app, func() bool { sh.OpenAgentView("nobody"); return true })
	waitText(t, app, sim, "Agents & teams")
	waitForUI(t, app, "no view for unknown id", func() bool { return sh.agentView == nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Agents & teams")
}

func TestAgentViewLiveUpdateFollowsBottomAndKeepsScrollWhenReading(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	sh := New(Options{App: app, SessionName: "view-live", Backend: backend})
	sh.elapsedTickInterval = 20 * time.Millisecond
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	sh.HandleAgentUpdate(AgentUpdate{ID: "sa-live", Name: "streamer", Kind: "subagent", Status: "streaming", StreamKind: "text", Text: "first line"})
	uiEval(t, app, func() bool { sh.OpenAgentView("sa-live"); return true })
	waitForUI(t, app, "agent view opens", func() bool { return sh.agentView != nil })
	waitText(t, app, sim, "first line")
	waitText(t, app, sim, "structured events unavailable")

	// Long output: the view follows the bottom.
	sh.HandleAgentUpdate(AgentUpdate{ID: "sa-live", Kind: "subagent", StreamKind: "text", Text: "\n\n" + strings.Repeat("filler line\n\n", 60) + "tail line"})
	waitText(t, app, sim, "tail line")
	waitForUI(t, app, "agent view follows output", func() bool {
		l := sh.agentView.list
		return l.MaxOffset() > 0 && l.Offset() == l.MaxOffset()
	})

	// Scrolled up to read: a live update must not yank the viewport down.
	uiEval(t, app, func() bool { sh.agentView.list.ScrollToTop(); return true })
	waitForUI(t, app, "scrolled to top", func() bool { return sh.agentView.list.Offset() == 0 })
	callsBefore := uiEval(t, app, func() int { return backend.agentCtxCall })
	sh.HandleAgentUpdate(AgentUpdate{ID: "sa-live", Kind: "subagent", StreamKind: "text", Text: "\n\nnewest line"})
	waitForUI(t, app, "live update applied", func() bool {
		v := sh.agentView
		return v != nil && len(v.rows) > 0 && strings.Contains(v.rows[len(v.rows)-1].text, "newest line")
	})
	if got := uiEval(t, app, func() bool { l := sh.agentView.list; return l.Offset() < l.MaxOffset() }); !got {
		t.Fatal("viewport jumped to the bottom while the user was reading")
	}
	// Updates inside the throttle window coalesce into one re-fetch per tick.
	if calls := uiEval(t, app, func() int { return backend.agentCtxCall }); calls-callsBefore > 3 {
		t.Fatalf("agent context fetched %d times for one burst, want <= 3", calls-callsBefore)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "agent view closes", func() bool { return sh.agentView == nil })
}

// --- D. Bottom status strip ---------------------------------------------------

func TestStatusStripShowsAgentsAndOpensList(t *testing.T) {
	sim := newSim(t, 110, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "strip", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	if uiEval(t, app, func() bool { return sh.agentsStrip.Node.Visible }) {
		t.Fatal("agents strip visible without agents")
	}
	waitNoText(t, app, sim, "\u25c6")
	sh.HandleAgentUpdate(AgentUpdate{ID: "s-1", Name: "one", Kind: "subagent", Status: "working"})
	sh.HandleAgentUpdate(AgentUpdate{ID: "s-2", Name: "two", Kind: "subagent", Status: "done", Done: true})
	waitText(t, app, sim, "\u25c6 2 agents")
	if !uiEval(t, app, func() bool {
		return sh.agentsStrip.Node.Visible && sh.agentsStrip.Style.Bold && !sh.agentsStrip.Style.Dim
	}) {
		t.Fatal("strip should be emphasized while an agent is running")
	}
	// Mode and model controls stay on screen with the strip visible.
	resizeSim(t, sim, 80, 24)
	waitForUI(t, app, "strip still visible at 80 cols", func() bool { return sh.agentsStrip.Node.Visible && sh.modeText.Node.Bounds.W > 0 })
	if got := uiEval(t, app, func() bool {
		return sh.modeText.Node.Bounds.Right() <= 80 && sh.modelText.Node.Bounds.Right() <= 80 && sh.agentsStrip.Node.Bounds.Right() <= sh.modeText.Node.Bounds.X
	}); !got {
		t.Fatal("strip pushes the mode/model controls off-screen at 80 cols")
	}
	// Narrow terminals hide it so the controls survive.
	resizeSim(t, sim, 58, 24)
	waitForUI(t, app, "strip hidden when narrow", func() bool { return !sh.agentsStrip.Node.Visible })
	waitNoText(t, app, sim, "2 agents")
	resizeSim(t, sim, 110, 30)
	waitForUI(t, app, "strip visible again", func() bool { return sh.agentsStrip.Node.Visible })

	// Click opens the agent list.
	clickStatusSegment(t, app, sim, sh.agentsStrip.Node)
	waitText(t, app, sim, "Agents & teams")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Agents & teams")

	// Once everything finished the strip dims but stays as an entry point.
	uiEval(t, app, func() bool {
		sh.agents["s-1"].Done = true
		sh.agents["s-1"].Status = "done"
		sh.refreshAgentPanels()
		return true
	})
	waitForUI(t, app, "strip dims when idle", func() bool { return sh.agentsStrip.Style.Dim && !sh.agentsStrip.Style.Bold })
	waitText(t, app, sim, "\u25c6 2 agents")
}
