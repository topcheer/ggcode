package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/provider"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// recordingSink captures every emission the run mirror drives.
type recordingSink struct {
	texts    []string
	echoes   []string // "text|excludeAdapter"
	statuses []string
	events   []im.OutboundEvent
	rounds   []string
	askTexts []string
	askCards []string
}

func (r *recordingSink) EmitText(text string) error {
	r.texts = append(r.texts, text)
	return nil
}

func (r *recordingSink) EmitUserTextExcept(text, excludeAdapter string) {
	r.echoes = append(r.echoes, text+"|"+excludeAdapter)
}

func (r *recordingSink) EmitToolStatus(toolName, rawArgs string) {
	r.statuses = append(r.statuses, toolName)
}

func (r *recordingSink) EmitEvent(event im.OutboundEvent) {
	r.events = append(r.events, event)
}

func (r *recordingSink) EmitRoundSummary(text string, toolCalls, toolSuccesses, toolFailures int) {
	r.rounds = append(r.rounds, text)
}

func (r *recordingSink) EmitAskUser(text string) {
	r.askTexts = append(r.askTexts, text)
}

func (r *recordingSink) EmitAskUserInteractive(title string, q toolpkg.AskUserQuestion, fallbackText string) map[string]string {
	r.askCards = append(r.askCards, title+"|"+q.Title)
	return nil
}

func (r *recordingSink) FormatAskUserPrompt(rawArgs string) string {
	return "formatted:" + rawArgs
}

func TestTUI2IMMirrorRoundSummaryAndToolEvents(t *testing.T) {
	sink := &recordingSink{}
	m := newTUI2IMMirror(sink, "en")

	m.HandleEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "Hello "})
	m.HandleEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "from agent"})
	m.HandleEvent(provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{Name: "run_command", Arguments: []byte(`{"command":"ls"}`)}})
	m.HandleEvent(provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{Name: "run_command", Arguments: []byte(`{"command":"ls"}`)}, Result: "a.txt"})
	m.HandleEvent(provider.StreamEvent{Type: provider.StreamEventDone})

	if len(sink.rounds) != 1 || sink.rounds[0] != "Hello from agent" {
		t.Fatalf("round summaries = %q, want one summary with the streamed text", sink.rounds)
	}
	if len(sink.statuses) != 1 || sink.statuses[0] != "run_command" {
		t.Fatalf("tool statuses = %v, want [run_command]", sink.statuses)
	}
	// One tool result for the verbose channels, then (at Done) the compact
	// summary for the quiet / summary channels; no failures, so one event
	// carries both masks.
	if len(sink.events) != 2 || sink.events[0].Kind != im.OutboundEventToolResult || sink.events[1].ModeMask != im.ModeQuiet|im.ModeSummary {
		t.Fatalf("events = %+v, want one tool_result then the compact summary masked quiet|summary", sink.events)
	}
	if got := sink.events[0].ToolRes.Detail; got == "" {
		t.Fatalf("tool result Detail is empty; want a described detail")
	}

	// A second round must not replay the first round's text.
	m.HandleEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "Second"})
	m.HandleEvent(provider.StreamEvent{Type: provider.StreamEventDone})
	if len(sink.rounds) != 2 || sink.rounds[1] != "Second" {
		t.Fatalf("round summaries after second round = %q", sink.rounds)
	}
}

// The mirror no longer decides by one effective mode: every tool result is
// emitted with the mask of the modes that want it and the manager filters per
// adapter at delivery. The mask keeps the legacy per-mode semantics: a success
// is verbose-only, a failure also goes to quiet, the final text to everyone.
func TestTUI2IMMirrorToolResultsCarryOutputModeMask(t *testing.T) {
	sink := &recordingSink{}
	m := newTUI2IMMirror(sink, "en")
	m.HandleEvent(provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{Name: "read_file"}})
	m.HandleEvent(provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{Name: "read_file"}, Result: "ok"})
	if len(sink.events) != 1 || sink.events[0].ModeMask != im.ModeVerbose {
		t.Fatalf("successful tool result = %+v, want one event masked to verbose", sink.events)
	}
	m.HandleEvent(provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{Name: "read_file"}})
	m.HandleEvent(provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{Name: "read_file"}, Result: "boom", IsError: true})
	if len(sink.events) != 2 || sink.events[1].ModeMask != im.ModeVerbose|im.ModeQuiet {
		t.Fatalf("failed tool result = %+v, want one event masked to verbose|quiet", sink.events)
	}
	if got := sink.events[1].ModeMask & im.ModeSummary; got != 0 {
		t.Fatalf("summary mode must not get per-tool results: mask = %b", sink.events[1].ModeMask)
	}
	if len(m.round.PendingTools) != 2 {
		t.Fatalf("PendingTools = %d, want both results kept for the round summary", len(m.round.PendingTools))
	}
	// At Done the compact summary follows for the non-verbose modes only:
	// every tool for summary, the successes alone for quiet.
	m.HandleEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "done"})
	m.HandleEvent(provider.StreamEvent{Type: provider.StreamEventDone})
	if len(sink.events) != 4 {
		t.Fatalf("events after Done = %+v, want two results and two summary events", sink.events)
	}
	// read_file ran twice, once failed: the full list marks it ⚠ (partly
	// failed), the success-only list ✓.
	if got := sink.events[2]; got.Kind != im.OutboundEventText || got.ModeMask != im.ModeSummary || !strings.Contains(got.Text, "2 tool calls (1 ok, 1 failed)") || !strings.Contains(got.Text, "⚠ Read") {
		t.Fatalf("summary-mode summary = %+v, want every tool masked to summary", got)
	}
	if got := sink.events[3]; got.Kind != im.OutboundEventText || got.ModeMask != im.ModeQuiet || !strings.Contains(got.Text, "✓ Read") || strings.Contains(got.Text, "⚠") {
		t.Fatalf("quiet-mode summary = %+v, want the successes alone masked to quiet", got)
	}
	if sink.events[0].ModeMask&im.ModeSummary != 0 || sink.events[2].ModeMask&im.ModeVerbose != 0 {
		t.Fatal("verbose channels must get the results and never the summary; summary channels the reverse")
	}
	if len(sink.rounds) != 1 || sink.rounds[0] != "done" {
		t.Fatalf("final text must still reach every mode: %q", sink.rounds)
	}
}

func TestTUI2IMMirrorSkipsSubAgentBookkeeping(t *testing.T) {
	sink := &recordingSink{}
	m := newTUI2IMMirror(sink, "en")
	m.HandleEvent(provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{Name: "spawn_agent"}})
	m.HandleEvent(provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{Name: "spawn_agent"}, Result: "agent-1"})
	m.HandleEvent(provider.StreamEvent{Type: provider.StreamEventDone})
	if len(sink.events) != 0 {
		t.Fatalf("spawn_agent result must not be mirrored as a tool result: %+v", sink.events)
	}
	if len(sink.rounds) != 0 {
		t.Fatalf("empty round must not emit a summary: %q", sink.rounds)
	}
}

func TestTUI2IMMirrorFlushTurnEmitsTrailingText(t *testing.T) {
	sink := &recordingSink{}
	m := newTUI2IMMirror(sink, "en")
	m.HandleEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "tail without done"})
	m.FlushTurn()
	if len(sink.rounds) != 1 || sink.rounds[0] != "tail without done" {
		t.Fatalf("FlushTurn must emit trailing text exactly once: %q", sink.rounds)
	}
	m.FlushTurn()
	if len(sink.rounds) != 1 {
		t.Fatalf("FlushTurn must not re-emit: %q", sink.rounds)
	}
}

func TestTUI2IMMirrorPromptEchoAndErrorAndCron(t *testing.T) {
	sink := &recordingSink{}
	m := newTUI2IMMirror(sink, "zh-CN")

	m.UserPrompt("fix the bug", "qq")
	m.UserPrompt("local", "")
	if len(sink.echoes) != 2 || sink.echoes[0] != "fix the bug|qq" || sink.echoes[1] != "local|" {
		t.Fatalf("echoes = %v", sink.echoes)
	}

	m.TurnError(errors.New("rate limited"))
	if len(sink.texts) != 1 || !strings.HasPrefix(sink.texts[0], "错误: ") {
		t.Fatalf("error text = %q, want zh-CN prefixed user-facing error", sink.texts)
	}

	m.CronFiring("[cron] firing (10:00)")
	if sink.texts[len(sink.texts)-1] != "[cron] firing (10:00)" {
		t.Fatalf("cron text not mirrored: %q", sink.texts)
	}
}

func TestTUI2IMMirrorAskUserPrompts(t *testing.T) {
	sink := &recordingSink{}
	m := newTUI2IMMirror(sink, "en")
	req := toolpkg.AskUserRequest{Title: "DB", Questions: []toolpkg.AskUserQuestion{
		{ID: "q1", Title: "Which DB?", Prompt: "Pick one", Choices: []toolpkg.AskUserChoice{{ID: "pg", Label: "Postgres"}}},
		{ID: "q2", Title: "Name", Prompt: "Project name?", Kind: toolpkg.AskUserKindText},
	}}
	m.AskUserQuestion(req, 0)
	m.AskUserQuestion(req, 1)
	if len(sink.askCards) != 1 || sink.askCards[0] != "DB|Which DB?" {
		t.Fatalf("interactive cards = %v", sink.askCards)
	}
	if len(sink.askTexts) != 1 || !strings.HasPrefix(sink.askTexts[0], "formatted:") {
		t.Fatalf("text fallbacks = %q", sink.askTexts)
	}

	m.AskUserResolved(req, toolpkg.AskUserResponse{Answers: []toolpkg.AskUserAnswer{
		{Answered: true, SelectedChoices: []string{"Postgres"}},
		{Answered: true, FreeformText: "acme"},
	}})
	if len(sink.askTexts) != 2 {
		t.Fatalf("resolved summary not emitted: %q", sink.askTexts)
	}
	summary := sink.askTexts[1]
	// Question text prefers Prompt over Title, matching the legacy summary.
	for _, want := range []string{"DB", "Pick one", "Postgres", "Project name?", "acme"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary %q missing %q", summary, want)
		}
	}
}

func TestTUI2IMMirrorCancelledQuestionnaireIsTerminal(t *testing.T) {
	sink := &recordingSink{}
	m := newTUI2IMMirror(sink, "en")
	m.AskUserResolved(toolpkg.AskUserRequest{Title: "Setup"}, toolpkg.AskUserResponse{Status: toolpkg.AskUserStatusCancelled})
	if len(sink.askTexts) != 1 || !strings.Contains(sink.askTexts[0], "cancelled") {
		t.Fatalf("cancelled questionnaire notification = %q, want a terminal cancelled message", sink.askTexts)
	}
}
