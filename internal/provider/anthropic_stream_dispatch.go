package provider

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/topcheer/ggcode/internal/debug"

	anthropic "github.com/anthropics/anthropic-sdk-go"
)

func (p *AnthropicProvider) sleepBeforeRetry(ctx context.Context, ch chan<- StreamEvent, budget *retryBudget, cause error, attempt int) (bool, error) {

	if isTimeoutClassError(cause) {
		budget.unlimited = true
	}
	delay := retryDelay(cause, attempt)
	if !p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventSystem, Text: fmt.Sprintf("[Retry %d/%d, waiting %v...] ", attempt+1, p.policy.attempts(), delay)}) {
		return false, nil
	}
	if notice := TimeoutRetryNotice(cause, attempt); notice != "" {
		if !p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventSystem, Text: notice}) {
			return false, nil
		}
	}
	if sleepErr := budget.sleep(ctx, delay); sleepErr != nil {

		if sleepErr == errRetryBudgetExhausted {
			sleepErr = fmt.Errorf("%w: %w", errRetryBudgetExhausted, cause)
		}
		return false, sleepErr
	}
	return true, nil
}

// handleContentBlockStart emits the events a content_block_start implies and
// reports whether anything was emitted and whether the consumer is still
// listening (ok=false means the ctx-aware send gave up: stop reading the stream).
func (p *AnthropicProvider) handleContentBlockStart(ctx context.Context, ch chan<- StreamEvent, toolCalls map[int]*ToolCallDelta, event anthropic.MessageStreamEventUnion) (emitted, ok bool) {
	cb := event.ContentBlock
	switch cb.Type {
	case "tool_use":
		idx := int(event.Index)
		tc := &ToolCallDelta{Index: idx, ID: cb.ID, Name: cb.Name}
		if tu := cb.AsToolUse(); tu.JSON.Caller.Valid() {
			tc.Caller = callerRawOf(tu.Caller)
		}
		toolCalls[idx] = tc
		debug.Log("anthropic", "content_block_start tool_use id=%s name=%s idx=%d", cb.ID, cb.Name, idx)
	case "server_tool_use":

		idx := int(event.Index)
		toolCalls[idx] = &ToolCallDelta{Index: idx, ID: cb.ID, Name: cb.Name, ServerTool: true}
	case "web_search_tool_result", "web_fetch_tool_result", "tool_search_tool_result":

		return true, p.sendEvent(ctx, ch, StreamEvent{
			Type:  StreamEventServerTool,
			Block: ContentBlock{Type: cb.Type, Raw: json.RawMessage(cb.RawJSON())},
		})
	case "code_execution_tool_result":

		return true, p.sendEvent(ctx, ch, StreamEvent{
			Type:  StreamEventServerTool,
			Block: ContentBlock{Type: cb.Type, Raw: json.RawMessage(cb.RawJSON())},
		})
	case "thinking":
		debug.Log("anthropic", "content_block_start thinking idx=%d sig_len=%d", event.Index, len(cb.Signature))
		toolCalls[int(event.Index)] = &ToolCallDelta{
			Index: int(event.Index),
			ID:    cb.Signature,
		}

		return true, p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventReasoning, ThinkingSignature: cb.Signature})
	case "redacted_thinking":
		debug.Log("anthropic", "content_block_start redacted_thinking idx=%d data_len=%d", event.Index, len(cb.Data))

		toolCalls[int(event.Index)] = &ToolCallDelta{
			Index: int(event.Index),
			ID:    cb.Data,
		}

		return true, p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventReasoning, Text: "__redacted_thinking__", ThinkingSignature: cb.Data})
	}
	return false, true
}

// handleContentBlockStop closes the block at idx, emitting the matching tool
// call / server tool event. ok=false means the consumer went away mid-send.
func (p *AnthropicProvider) handleContentBlockStop(ctx context.Context, ch chan<- StreamEvent, toolCalls map[int]*ToolCallDelta, idx int) (chars int, emitted, ok bool) {
	if tc, found := toolCalls[idx]; found && tc.ServerTool {
		debug.Log("anthropic", "content_block_stop server_tool_use id=%s name=%s", tc.ID, tc.Name)
		if tc.Name == "code_execution" {

			if !p.sendEvent(ctx, ch, StreamEvent{
				Type: StreamEventServerTool,
				Block: ContentBlock{
					Type:      "tool_use",
					ToolID:    tc.ID,
					ToolName:  tc.Name,
					Input:     tc.Arguments,
					CallerRaw: tc.Caller,
				},
			}) {
				return 0, false, false
			}
		} else {
			if !p.sendEvent(ctx, ch, StreamEvent{
				Type: StreamEventServerTool,
				Block: ContentBlock{
					Type: "server_tool_use",
					ID:   tc.ID,
					Raw:  serverToolUseRaw(tc.ID, tc.Name, tc.Arguments),
				},
			}) {
				return 0, false, false
			}
		}
		delete(toolCalls, idx)
		return 0, true, true
	} else if tc, found := toolCalls[idx]; found && tc.Name != "" {
		debug.Log("anthropic", "content_block_stop tool_call id=%s name=%s args=%s", tc.ID, tc.Name, string(tc.Arguments))
		if !p.sendEvent(ctx, ch, StreamEvent{
			Type: StreamEventToolCallDone,
			Tool: *tc,
		}) {
			return 0, false, false
		}
		delete(toolCalls, idx)
		return len(tc.Name) + len(tc.Arguments), true, true
	}
	return 0, false, true
}
