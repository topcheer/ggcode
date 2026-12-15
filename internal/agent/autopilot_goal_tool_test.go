package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// The goal of an autopilot session is declared with the set_goal tool. The
// instruction says so; a line of text is only what a turn without the call
// falls back to.
func TestAutopilotGoalCollectionAsksForTheTool(t *testing.T) {
	a := newAutopilotTestAgent()
	if err := a.ToolRegistry().Register(&tool.SetGoalTool{Setter: a.SetAutopilotGoalFromTool}); err != nil {
		t.Fatalf("register set_goal: %v", err)
	}
	a.maybeInjectAutopilotGoalCollection()
	instruction := textOf(a.contextManager.Messages()[len(a.contextManager.Messages())-1])
	if !strings.Contains(instruction, "set_goal") {
		t.Fatalf("the instruction does not name the tool:\n%s", instruction)
	}
	if strings.Contains(instruction, "GOAL:") {
		t.Fatalf("the instruction still asks for a line of text:\n%s", instruction)
	}
}

// A runtime that did not register set_goal must not ask for it: the
// instruction asks for the line there, which the fallback still reads.
func TestAutopilotGoalCollectionWithoutTheToolAsksForTheLine(t *testing.T) {
	a := newAutopilotTestAgent()
	a.maybeInjectAutopilotGoalCollection()
	instruction := textOf(a.contextManager.Messages()[len(a.contextManager.Messages())-1])
	if !strings.Contains(instruction, "GOAL:") {
		t.Fatalf("without the tool the instruction does not ask for the line:\n%s", instruction)
	}
	if strings.Contains(instruction, "set_goal") {
		t.Fatalf("without the tool the instruction still names it:\n%s", instruction)
	}
}

func TestSetAutopilotGoalFromTool(t *testing.T) {
	a := newAutopilotTestAgent()
	ok, reply := a.SetAutopilotGoalFromTool("  ship the goal tool  ")
	if !ok || !a.hasAutopilotGoal() || a.GetAutopilotGoal() != "ship the goal tool" {
		t.Fatalf("goal = %q (set=%v, ok=%v), want the tool's goal", a.GetAutopilotGoal(), a.hasAutopilotGoal(), ok)
	}
	if !strings.Contains(reply, "ship the goal tool") {
		t.Fatalf("reply = %q, want it to echo the goal", reply)
	}

	// The model asks again only when the goal itself must change.
	ok, reply = a.SetAutopilotGoalFromTool("ship it with tests")
	if !ok || a.GetAutopilotGoal() != "ship it with tests" {
		t.Fatalf("second call: goal = %q, ok=%v", a.GetAutopilotGoal(), ok)
	}
	if !strings.Contains(reply, "updated") {
		t.Fatalf("reply = %q, want it to say the goal was updated", reply)
	}
}

func TestSetAutopilotGoalFromToolRefusesBadInput(t *testing.T) {
	a := newAutopilotTestAgent()
	for _, goal := range []string{"", "   ", "\n"} {
		if ok, _ := a.SetAutopilotGoalFromTool(goal); ok || a.hasAutopilotGoal() {
			t.Fatalf("goal %q was taken (ok=%v)", goal, ok)
		}
	}
}

func TestSetAutopilotGoalFromToolOutsideAutopilot(t *testing.T) {
	a := NewAgent(nil, tool.NewRegistry(), "", 1)
	ok, reply := a.SetAutopilotGoalFromTool("ship it")
	if ok || a.hasAutopilotGoal() || a.GetAutopilotGoal() != "" {
		t.Fatalf("outside autopilot the goal was recorded: %q", a.GetAutopilotGoal())
	}
	if !strings.Contains(reply, "autopilot") {
		t.Fatalf("reply = %q, want it to say why nothing was recorded", reply)
	}
}

// The tool sets the goal when it is called; the GOAL: line in the same turn's
// text is not read at all.
func TestAutopilotGoalToolCallWinsOverTheGoalLine(t *testing.T) {
	mp := &mockProvider{
		chatErr: errors.New("strategist unavailable"),
		streamEvents: [][]provider.StreamEvent{
			streamEventsFromResponse(&provider.ChatResponse{Message: provider.Message{
				Role: "assistant",
				Content: []provider.ContentBlock{
					provider.TextBlock("GOAL: the goal line in the text"),
					provider.ToolUseBlock("call_1", "set_goal", []byte(`{"goal":"the goal from the tool"}`)),
				},
			}}),
			streamEventsFromResponse(&provider.ChatResponse{Message: provider.Message{
				Role:    "assistant",
				Content: []provider.ContentBlock{provider.TextBlock("done")},
			}}),
		},
	}
	a := newCruiseAgentForGoal(mp)
	if err := a.ToolRegistry().Register(&tool.SetGoalTool{Setter: a.SetAutopilotGoalFromTool}); err != nil {
		t.Fatalf("register set_goal: %v", err)
	}
	if err := a.RunStream(context.Background(), "ship it", func(provider.StreamEvent) {}); err != nil {
		t.Fatalf("RunStream: %v", err)
	}
	if got := a.GetAutopilotGoal(); got != "the goal from the tool" {
		t.Fatalf("goal = %q, want the tool's", got)
	}
	// The tool's reply goes back to the model as the call's result.
	var confirmation string
	for _, msg := range agentMessages(t, a) {
		for _, block := range msg.Content {
			if block.Type == "tool_result" && strings.Contains(block.Output, "Goal set") {
				confirmation = block.Output
			}
		}
	}
	if !strings.Contains(confirmation, "the goal from the tool") {
		t.Fatalf("the tool result does not confirm the goal: %q", confirmation)
	}
}

// A turn that does not call the tool still hands over a GOAL: line: that is
// the fallback, for a runtime without the tool or a model that ignores it.
func TestAutopilotGoalLineStillSetsTheGoalWithoutTheToolCall(t *testing.T) {
	mp := &mockProvider{
		chatErr: errors.New("strategist unavailable"),
		streamEvents: [][]provider.StreamEvent{
			streamEventsFromResponse(&provider.ChatResponse{Message: provider.Message{
				Role:    "assistant",
				Content: []provider.ContentBlock{provider.TextBlock("GOAL: the goal from the line")},
			}}),
			streamEventsFromResponse(&provider.ChatResponse{Message: provider.Message{
				Role:    "assistant",
				Content: []provider.ContentBlock{provider.TextBlock("done")},
			}}),
		},
	}
	a := newCruiseAgentForGoal(mp)
	if err := a.RunStream(context.Background(), "ship it", func(provider.StreamEvent) {}); err != nil {
		t.Fatalf("RunStream: %v", err)
	}
	if got := a.GetAutopilotGoal(); got != "the goal from the line" {
		t.Fatalf("goal = %q, want the line's", got)
	}
}
