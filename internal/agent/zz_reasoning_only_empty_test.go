package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// reasoningOnlyStream reproduces the GGAiAce turn of 2026-11-30 17:48:05: the
// model streamed 1,124 chars of reasoning and then stopped with an empty
// content array. Reasoning is billed as output tokens, so OutputTokens > 0.
func reasoningOnlyStream(reasoning string, outTokens int) []provider.StreamEvent {
	return []provider.StreamEvent{
		{Type: provider.StreamEventReasoning, Text: reasoning},
		{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 280000, OutputTokens: outTokens}},
	}
}

func TestRunStreamReasoningOnlyResponseIsRetriedNotSilentFinish(t *testing.T) {
	longReasoning := strings.Repeat("让我想想这个覆盖层应该怎么改。", 64) // ~1.1K chars
	mp := &mockProvider{
		streamEvents: [][]provider.StreamEvent{
			reasoningOnlyStream(longReasoning, 312),
			streamEventsFromResponse(&provider.ChatResponse{
				Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("done: overlay restyled")}},
			}),
		},
	}
	a := NewAgent(mp, tool.NewRegistry(), t.TempDir(), 10)

	var systemTexts []string
	var finalText string
	err := a.RunStream(context.Background(), "restyle the loading overlay", func(ev provider.StreamEvent) {
		switch ev.Type {
		case provider.StreamEventSystem:
			systemTexts = append(systemTexts, ev.Text)
		case provider.StreamEventText:
			finalText += ev.Text
		}
	})
	if err != nil {
		t.Fatalf("RunStream() error = %v", err)
	}
	if mp.streamCallCount() != 2 {
		t.Fatalf("reasoning-only turn must be retried: expected 2 stream calls, got %d", mp.streamCallCount())
	}
	if !strings.Contains(finalText, "overlay restyled") {
		t.Fatalf("recovered text missing, got %q", finalText)
	}

	// The user must see WHY the turn did not end there (the screenshot showed
	// a tool result followed by "Finished" and nothing else).
	joined := strings.Join(systemTexts, "\n")
	if !strings.Contains(joined, "only internal reasoning and no answer or tool call - retrying (1/3)") {
		t.Fatalf("expected a visible retry notice, got %q", joined)
	}

	// The nudge on the SECOND request must say what was wrong, not just "empty".
	mp.mu.Lock()
	captured := mp.capturedMsgs
	mp.mu.Unlock()
	if len(captured) < 2 {
		t.Fatalf("expected >=2 stream requests, got %d", len(captured))
	}
	found := false
	for _, msg := range captured[1] {
		for _, blk := range msg.Content {
			if blk.Type == "text" && strings.Contains(blk.Text, "only internal reasoning and no answer text or tool call") {
				found = true
			}
		}
	}
	if !found {
		t.Error("reasoning-only nudge not present in the SECOND request")
	}
}

func TestRunStreamThreeReasoningOnlyResponsesAbort(t *testing.T) {
	r := reasoningOnlyStream("thinking...", 200)
	mp := &mockProvider{streamEvents: [][]provider.StreamEvent{r, r, r, r}}
	a := NewAgent(mp, tool.NewRegistry(), t.TempDir(), 10)

	var aborted string
	err := a.RunStream(context.Background(), "do something", func(ev provider.StreamEvent) {
		if ev.Type == provider.StreamEventText {
			aborted += ev.Text
		}
	})
	if err == nil || !strings.Contains(err.Error(), "3 consecutive empty responses") {
		t.Fatalf("three reasoning-only turns must abort with the empty-response error, got: %v", err)
	}
	if !strings.Contains(aborted, "run aborted") {
		t.Fatalf("abort notice must be shown to the user, got %q", aborted)
	}
}

// A truncated reasoning-only turn (thinking ate the whole output budget) keeps
// the pre-existing truncation continuation: it re-feeds the thinking and asks
// the model to continue, instead of being treated as an empty response.
func TestRunStreamTruncatedReasoningOnlyUsesContinuationPath(t *testing.T) {
	truncated := []provider.StreamEvent{
		{Type: provider.StreamEventReasoning, Text: "partial thinking"},
		{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 10, OutputTokens: 4096}, Truncated: true},
	}
	mp := &mockProvider{
		streamEvents: [][]provider.StreamEvent{
			truncated,
			streamEventsFromResponse(&provider.ChatResponse{
				Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("continued")}},
			}),
		},
	}
	a := NewAgent(mp, tool.NewRegistry(), t.TempDir(), 10)

	var systemTexts []string
	if err := a.RunStream(context.Background(), "go", func(ev provider.StreamEvent) {
		if ev.Type == provider.StreamEventSystem {
			systemTexts = append(systemTexts, ev.Text)
		}
	}); err != nil {
		t.Fatalf("RunStream() error = %v", err)
	}
	joined := strings.Join(systemTexts, "\n")
	if !strings.Contains(joined, "truncated by output length limit") {
		t.Fatalf("truncated reasoning-only turn must take the continuation path, got %q", joined)
	}
	if strings.Contains(joined, "only internal reasoning") {
		t.Fatalf("truncated turn must not be reported as an empty response: %q", joined)
	}
}
