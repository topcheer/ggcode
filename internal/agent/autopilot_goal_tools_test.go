package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// registerGoalTools gives the test agent the three autopilot goal tools the
// runtime registers together.
func registerGoalTools(t *testing.T, a *Agent) {
	t.Helper()
	if err := a.ToolRegistry().Register(&tool.SetGoalTool{Setter: a.SetAutopilotGoalFromTool}); err != nil {
		t.Fatalf("register set_goal: %v", err)
	}
	if err := a.ToolRegistry().Register(&tool.CompleteGoalTool{Completer: a.CompleteAutopilotGoalFromTool}); err != nil {
		t.Fatalf("register complete_goal: %v", err)
	}
	if err := a.ToolRegistry().Register(&tool.WaitForExternalTool{Waiter: a.WaitForExternalFromTool}); err != nil {
		t.Fatalf("register wait_for_external: %v", err)
	}
}

// goalToolsChatCalls is how many non-stream Chat calls the mock served - the
// strategist is the only one in these runs.
func goalToolsChatCalls(m *mockProvider) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.chatCalls
}

func TestCompleteAutopilotGoalFromToolClearsTheGoal(t *testing.T) {
	a := newAutopilotTestAgent()
	// A scheduled (cron) run often calls complete_goal without ever calling
	// set_goal: the run still ends, nothing is cleared, and the announcement
	// must not claim a goal was achieved.
	ok, reply := a.CompleteAutopilotGoalFromTool("nothing to do")
	if !ok {
		t.Fatalf("complete without an open goal refused: %q", reply)
	}
	if !strings.Contains(reply, "No autopilot goal was open") {
		t.Fatalf("reply should say no goal was open: %q", reply)
	}
	end := a.takeAutopilotToolEnd()
	if end == nil || end.kind != autopilotToolEndComplete || end.hadGoal || end.text != "nothing to do" {
		t.Fatalf("tool end = %+v, want a goal-less complete end carrying the summary", end)
	}
	if a.takeAutopilotToolEnd() != nil {
		t.Fatal("the tool end must be consumed once")
	}
	a.SetAutopilotGoal("ship the goal tools")
	ok, reply = a.CompleteAutopilotGoalFromTool("  Tests pass;   PR merged. ")
	if !ok {
		t.Fatalf("complete refused: %q", reply)
	}
	if a.hasAutopilotGoal() {
		t.Fatal("the goal must be cleared by complete_goal")
	}
	end = a.takeAutopilotToolEnd()
	if end == nil || end.kind != autopilotToolEndComplete || !end.hadGoal || end.text != "Tests pass; PR merged." {
		t.Fatalf("tool end = %+v, want a complete end carrying the summary", end)
	}
	// A second call (the model kept working and completed again) ends the run
	// too, without a goal to clear.
	if ok, reply := a.CompleteAutopilotGoalFromTool("again"); !ok || a.hasAutopilotGoal() {
		t.Fatalf("a second complete must end the run benignly (ok=%v reply=%q)", ok, reply)
	}
	if end := a.takeAutopilotToolEnd(); end == nil || end.hadGoal {
		t.Fatalf("second tool end = %+v, want a goal-less complete end", end)
	}
}

func TestCompleteAutopilotGoalFromToolOutsideAutopilotIsRefused(t *testing.T) {
	a := newAutopilotTestAgent()
	a.SetPermissionPolicy(permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.SupervisedMode))
	if ok, _ := a.CompleteAutopilotGoalFromTool("x"); ok {
		t.Fatal("complete_goal must be refused outside autopilot")
	}
	if ok, _ := a.WaitForExternalFromTool("x"); ok {
		t.Fatal("wait_for_external must be refused outside autopilot")
	}
}

func TestWaitForExternalFromToolKeepsTheGoal(t *testing.T) {
	a := newAutopilotTestAgent()
	// Without an open goal the run still ends on the model's request; nothing
	// is parked and the reply says so.
	ok, reply := a.WaitForExternalFromTool("CI")
	if !ok || !strings.Contains(reply, "nothing is parked") {
		t.Fatalf("wait without an open goal = (%v, %q), want a benign end", ok, reply)
	}
	if end := a.takeAutopilotToolEnd(); end == nil || end.kind != autopilotToolEndWait || end.hadGoal {
		t.Fatalf("tool end = %+v, want a goal-less wait end", end)
	}
	a.SetAutopilotGoal("ship the goal tools")
	ok, reply = a.WaitForExternalFromTool("Waiting for CI.")
	if !ok {
		t.Fatalf("wait refused: %q", reply)
	}
	if !a.hasAutopilotGoal() {
		t.Fatal("the goal must stay open across a wait")
	}
	end := a.takeAutopilotToolEnd()
	if end == nil || end.kind != autopilotToolEndWait || !end.hadGoal || end.text != "Waiting for CI." {
		t.Fatalf("tool end = %+v, want a wait end carrying the reason", end)
	}
	if !strings.Contains(reply, "cron_create(one_shot=true") {
		t.Fatalf("the reply should point at scheduling the resume: %q", reply)
	}
}

// A pending tool end does not survive a mode switch out of autopilot: the
// next run in supervised mode must not end on a stale complete_goal.
func TestModeSwitchDropsThePendingToolEnd(t *testing.T) {
	a := newAutopilotTestAgent()
	a.SetAutopilotGoal("ship it")
	if ok, _ := a.WaitForExternalFromTool("CI"); !ok {
		t.Fatal("wait refused")
	}
	a.SetPermissionPolicy(permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.SupervisedMode))
	if a.takeAutopilotToolEnd() != nil {
		t.Fatal("a pending tool end must be dropped with the goal")
	}
}

// The model calls complete_goal after its work; the run ends at its final
// text turn without the strategist being consulted, the goal is cleared and
// the completion is announced.
func TestCompleteGoalToolEndsTheRunWithoutTheStrategist(t *testing.T) {
	mp := &mockProvider{
		chatErr: errors.New("the strategist must not be consulted"),
		streamEvents: [][]provider.StreamEvent{
			streamEventsFromResponse(&provider.ChatResponse{Message: provider.Message{
				Role: "assistant",
				Content: []provider.ContentBlock{
					provider.ToolUseBlock("call_1", "set_goal", []byte(`{"goal":"ship the goal tools"}`)),
				},
			}}),
			streamEventsFromResponse(&provider.ChatResponse{Message: provider.Message{
				Role: "assistant",
				Content: []provider.ContentBlock{
					provider.ToolUseBlock("call_2", "complete_goal", []byte(`{"summary":"Tests pass and the PR is merged."}`)),
				},
			}}),
			streamEventsFromResponse(&provider.ChatResponse{Message: provider.Message{
				Role:    "assistant",
				Content: []provider.ContentBlock{provider.TextBlock("Done: shipped and merged.")},
			}}),
		},
	}
	a := newCruiseAgentForGoal(mp)
	registerGoalTools(t, a)

	var events []string
	if err := a.RunStream(context.Background(), "ship it", func(ev provider.StreamEvent) {
		if ev.Type == provider.StreamEventSystem {
			events = append(events, ev.Text)
		}
	}); err != nil {
		t.Fatalf("RunStream: %v", err)
	}
	if got := goalToolsChatCalls(mp); got != 0 {
		t.Fatalf("strategist consultations = %d, want 0 (complete_goal is deterministic)", got)
	}
	if a.hasAutopilotGoal() {
		t.Fatal("the goal must be cleared")
	}
	joined := strings.Join(events, "\n")
	if !strings.Contains(joined, "[Goal achieved (declared with complete_goal) - autopilot complete. Tests pass and the PR is merged.]") {
		t.Fatalf("the completion must be announced with the summary; events:\n%s", joined)
	}
	if strings.Contains(joined, "Strategist") {
		t.Fatalf("the strategist must not appear in a run ended by complete_goal; events:\n%s", joined)
	}
}

// wait_for_external ends the run at the model's final text turn, keeps the
// goal, says how it resumes, and skips the strategist.
func TestWaitForExternalToolEndsTheRunAndKeepsTheGoal(t *testing.T) {
	mp := &mockProvider{
		chatErr: errors.New("the strategist must not be consulted"),
		streamEvents: [][]provider.StreamEvent{
			streamEventsFromResponse(&provider.ChatResponse{Message: provider.Message{
				Role: "assistant",
				Content: []provider.ContentBlock{
					provider.ToolUseBlock("call_1", "set_goal", []byte(`{"goal":"ship the goal tools"}`)),
				},
			}}),
			streamEventsFromResponse(&provider.ChatResponse{Message: provider.Message{
				Role: "assistant",
				Content: []provider.ContentBlock{
					provider.ToolUseBlock("call_2", "wait_for_external", []byte(`{"reason":"Waiting for PR review."}`)),
				},
			}}),
			streamEventsFromResponse(&provider.ChatResponse{Message: provider.Message{
				Role:    "assistant",
				Content: []provider.ContentBlock{provider.TextBlock("PR is open; waiting for review.")},
			}}),
		},
	}
	a := newCruiseAgentForGoal(mp)
	registerGoalTools(t, a)

	var events []string
	if err := a.RunStream(context.Background(), "ship it", func(ev provider.StreamEvent) {
		if ev.Type == provider.StreamEventSystem {
			events = append(events, ev.Text)
		}
	}); err != nil {
		t.Fatalf("RunStream: %v", err)
	}
	if got := goalToolsChatCalls(mp); got != 0 {
		t.Fatalf("strategist consultations = %d, want 0", got)
	}
	if !a.hasAutopilotGoal() {
		t.Fatal("the goal must stay open")
	}
	joined := strings.Join(events, "\n")
	for _, want := range []string{
		"[Waiting for external state (declared with wait_for_external) - Waiting for PR review.]",
		"Autopilot goal kept open - it resumes on your next message or on a scheduled cron",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q; events:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "goal achieved") {
		t.Fatalf("a wait must not render as completion; events:\n%s", joined)
	}
}

// A scheduled (cron) run in cruise mode often never calls set_goal and ends
// with complete_goal anyway (the harvest loop pattern): the run must end
// cleanly, the strategist must not be consulted, and the announcement must
// not claim a goal was achieved.
func TestCompleteGoalToolWithoutAnOpenGoalEndsTheRun(t *testing.T) {
	mp := &mockProvider{
		chatErr: errors.New("the strategist must not be consulted"),
		streamEvents: [][]provider.StreamEvent{
			streamEventsFromResponse(&provider.ChatResponse{Message: provider.Message{
				Role: "assistant",
				Content: []provider.ContentBlock{
					provider.ToolUseBlock("call_1", "complete_goal", []byte(`{"summary":"Harvest done read-only: inbox empty."}`)),
				},
			}}),
			streamEventsFromResponse(&provider.ChatResponse{Message: provider.Message{
				Role:    "assistant",
				Content: []provider.ContentBlock{provider.TextBlock("Harvest done.")},
			}}),
		},
	}
	a := newCruiseAgentForGoal(mp)
	registerGoalTools(t, a)

	var events []string
	if err := a.RunStream(context.Background(), "harvest", func(ev provider.StreamEvent) {
		if ev.Type == provider.StreamEventSystem {
			events = append(events, ev.Text)
		}
	}); err != nil {
		t.Fatalf("RunStream: %v", err)
	}
	if got := goalToolsChatCalls(mp); got != 0 {
		t.Fatalf("strategist consultations = %d, want 0", got)
	}
	if a.hasAutopilotGoal() {
		t.Fatal("no goal may be open after the run")
	}
	joined := strings.Join(events, "\n")
	if !strings.Contains(joined, "[Run ended (declared with complete_goal; no autopilot goal was open). Harvest done read-only: inbox empty.]") {
		t.Fatalf("the goal-less end must be announced truthfully; events:\n%s", joined)
	}
	if strings.Contains(joined, "Goal achieved") {
		t.Fatalf("no goal was open, so nothing was achieved; events:\n%s", joined)
	}
}

// The same for wait_for_external: a goal-less wait ends the run and says
// that no goal is kept open, never that one resumes.
func TestWaitForExternalToolWithoutAnOpenGoalEndsTheRun(t *testing.T) {
	mp := &mockProvider{
		chatErr: errors.New("the strategist must not be consulted"),
		streamEvents: [][]provider.StreamEvent{
			streamEventsFromResponse(&provider.ChatResponse{Message: provider.Message{
				Role: "assistant",
				Content: []provider.ContentBlock{
					provider.ToolUseBlock("call_1", "wait_for_external", []byte(`{"reason":"Waiting for CI."}`)),
				},
			}}),
			streamEventsFromResponse(&provider.ChatResponse{Message: provider.Message{
				Role:    "assistant",
				Content: []provider.ContentBlock{provider.TextBlock("Waiting.")},
			}}),
		},
	}
	a := newCruiseAgentForGoal(mp)
	registerGoalTools(t, a)

	var events []string
	if err := a.RunStream(context.Background(), "check CI", func(ev provider.StreamEvent) {
		if ev.Type == provider.StreamEventSystem {
			events = append(events, ev.Text)
		}
	}); err != nil {
		t.Fatalf("RunStream: %v", err)
	}
	if got := goalToolsChatCalls(mp); got != 0 {
		t.Fatalf("strategist consultations = %d, want 0", got)
	}
	joined := strings.Join(events, "\n")
	for _, want := range []string{
		"[Waiting for external state (declared with wait_for_external) - Waiting for CI.]",
		"No autopilot goal is open - the next user message or scheduled cron starts a fresh run.",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q; events:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "goal kept open") {
		t.Fatalf("no goal is kept open; events:\n%s", joined)
	}
}

// Where the end tools are registered the goal tail names them; where they are
// not, the strategist stays the only one who declares completion.
func TestAutopilotGoalTailNamesTheEndToolsOnlyWhenRegistered(t *testing.T) {
	a := newAutopilotTestAgent()
	a.SetAutopilotGoal("ship it")
	if got := a.autopilotGoalTurnContext(); strings.Contains(got, "complete_goal") {
		t.Fatalf("without the tools the tail must not name them:\n%s", got)
	}
	registerGoalTools(t, a)
	if got := a.autopilotGoalTurnContext(); !strings.Contains(got, "complete_goal") || !strings.Contains(got, "wait_for_external") {
		t.Fatalf("with the tools the tail must name them:\n%s", got)
	}
}
