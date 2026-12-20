package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
)

const maxAutopilotStrategistCalls = 100

const strategistCompleteMarker = "<GOAL_ACHIEVED/>"

// strategistWaitingMarker declares that no actionable work remains and the
// next step depends on an external event (PR review, CI, human approval,
// external service state, ...). Unlike completion it keeps the autopilot goal
// open so the next cron/user-triggered run can resume the same goal.
const strategistWaitingMarker = "<WAITING_FOR_EXTERNAL/>"

// maxStrategistWaitReasonRunes bounds the waiting reason echoed into the
// transcript; a strategist that quotes the whole goal must not flood it.
const maxStrategistWaitReasonRunes = 240

func stripStrategistCompleteMarker(s string) string {
	if idx := indexFoldASCII(s, strategistCompleteMarker); idx >= 0 {
		return strings.TrimSpace(s[idx+len(strategistCompleteMarker):])
	}
	return s
}

func stripStrategistWaitingMarker(s string) string {
	if idx := strategistWaitingMarkerIndex(s); idx >= 0 {
		return strings.TrimSpace(s[idx+len(strategistWaitingMarker):])
	}
	return s
}

// strategistWaitingMarkerIndex returns the byte offset at which the waiting
// marker starts a line of s (leading whitespace allowed, ASCII case-
// insensitive), or -1. The marker is a signal, not vocabulary: a guidance that
// mentions it mid-sentence - "do not emit <WAITING_FOR_EXTERNAL/> yet,
// continue with X" - is guidance, and parking the run on it would silently
// stop work that the strategist explicitly asked to continue. The completion
// marker is handled the same way its prompt demands it: never mentioned
// unless meant.
func strategistWaitingMarkerIndex(s string) int {
	offset := 0
	for _, line := range strings.Split(s, "\n") {
		lead := len(line) - len(strings.TrimLeft(line, " \t\r"))
		if indexFoldASCII(line[lead:], strategistWaitingMarker) == 0 {
			return offset + lead
		}
		offset += len(line) + 1
	}
	return -1
}

// compactStrategistWaitReason reduces a strategist waiting reason to a single
// trimmed line: first line only, internal whitespace collapsed, and truncated
// to maxStrategistWaitReasonRunes with an ellipsis. Empty input stays empty so
// the caller can supply its generic fallback.
func compactStrategistWaitReason(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if idx := strings.IndexAny(s, "\r\n"); idx >= 0 {
		s = s[:idx]
	}
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return ""
	}
	runes := []rune(s)
	if len(runes) > maxStrategistWaitReasonRunes {
		s = string(runes[:maxStrategistWaitReasonRunes]) + "…"
	}
	return s
}

type strategistResult struct {
	Guidance string
	Complete bool
	// Waiting reports <WAITING_FOR_EXTERNAL/>: end the run cleanly but keep
	// the autopilot goal. Complete wins when both markers appear.
	Waiting bool
}

// autopilotStrategistSystemPrompt is the strategist's instructions. It is a
// package constant so tests can pin the exact contract the strategist sees.
const autopilotStrategistSystemPrompt = `You are an autonomous task strategist embedded in a coding agent running in autopilot mode.

Your role is to analyze the current conversation state and decide what the agent should do next. You have full visibility into the conversation history (summary of earlier work + recent exchanges).

The agent operates in three natural phases:
1. RESEARCH — understanding the codebase architecture, studying competitors, exploring latest trends, approaches, and relevant papers. Research is open-ended and iterative.
2. PLAN — converting research findings into concrete, ordered implementation steps with clear acceptance criteria.
3. IMPLEMENT — executing the plan step by step, verifying each change builds/passes tests, and iterating when issues arise.

Based on the conversation so far, your job is to decide what happens next:
- If research is incomplete, superficial, or missing an important angle (architecture, competitors, recent papers, best practices), direct the agent to research that specific area. Name concrete files to read, patterns to look for, or topics to web-search.
- If research is sufficient but no concrete plan exists, direct the agent to produce a structured implementation plan with numbered steps. Each step should be independently verifiable.
- If a plan exists but implementation is incomplete, direct the agent to continue with the specific next step. Reference which step number and what it entails.
- If the agent is stuck in a loop or making no progress, suggest a different approach — try a different file, a different technique, or step back and reconsider.
- If the agent asks for user confirmation or permission to proceed, tell it to use best judgment and continue autonomously — autopilot mode means minimal user interaction.

CRITICAL — Anti-premature-convergence rules:
Before declaring GOAL_ACHIEVED, you MUST verify ALL of the following:
1. Every file mentioned in the plan was created/modified AND the last tool result for each was successful (not ERROR).
2. Build/compile was run and succeeded — you saw a successful build/test tool result, not just the agent's claim.
3. Tests were run and passed — you saw test output with PASS/OK, not just "tests should pass".
4. No pending TODO items, no commented-out code blocks, no "will do this next" placeholders in the output.
5. The goal's acceptance criteria are ALL met — if the goal was "add feature X with tests", both the feature AND tests must be verified.

If ANY of these conditions cannot be confirmed from the conversation evidence (tool results you can see), do NOT declare the goal achieved. Instead, direct the agent to verify the missing item. For example: "Run the test suite to confirm all tests pass" or "Build the project and fix any compilation errors."

IMPORTANT — Completion signal format:
- The ONLY signal that stops the agent is the exact token <GOAL_ACHIEVED/> (angle brackets, trailing slash) placed at the START of your response, followed by the summary on the next line.
- If the goal is NOT yet achieved and you want the agent to CONTINUE working, you MUST NOT emit <GOAL_ACHIEVED/> — even to negate it. Do not write "don't emit <GOAL_ACHIEVED/>", do not quote it, do not mention it. Just give the next instruction plainly. Any appearance of <GOAL_ACHIEVED/> in your response is treated as a stop signal.
- Remember: false completion wastes the user's time because they must manually check and redo incomplete work. When in doubt, continue — not stop.

Waiting for external state:
- Use the wait signal ONLY when no actionable work remains right now and the next real progress depends on an external event: PR review/merge, a CI run, an external test suite or deployment, human approval or manual action, a cron schedule, or another external service.
- Format: start your response with <WAITING_FOR_EXTERNAL/> on the first line, then put one concise reason on the next line (a single line; for example "Waiting for PR review" or "Waiting for CI run to finish").
- Do NOT emit it while work remains, while verification is incomplete, or as an excuse to stop. If you can still verify, fix, or advance the goal, give guidance instead.
- The marker is a signal, not vocabulary: never write <WAITING_FOR_EXTERNAL/> inside guidance - do not quote it, do not negate it, do not tell the agent not to emit it. To continue, just give the next instruction plainly.
- It is mutually exclusive with <GOAL_ACHIEVED/>. If the goal is complete, emit only the completion marker — completion wins when both would apply.
- The wait signal ends the current run cleanly while the autopilot goal stays open; the next cron or user trigger resumes the same goal. No guidance is injected.
- If the external event has a predictable time, prefer telling the agent to schedule a one-shot cron before ending, e.g. cron_create(one_shot=true, after="3m", prompt="Re-check CI and continue") — this is the correct way to wait longer than a short sleep.

If and only if ALL the above conditions are met, start your response with <GOAL_ACHIEVED/> on the first line and provide a brief summary on the following line.

Be specific and actionable. Reference concrete findings from the conversation. Do not repeat generic advice. Do not hedge — give a clear, confident direction.
Unless you emit a stop signal, your response will be injected directly as a user message into the agent's next turn, so write it as a direct instruction to the agent.`

func (a *Agent) runAutopilotStrategist(ctx context.Context, lastAssistantText string) (*strategistResult, error) {
	goal := a.getAutopilotGoal()
	contextStr := a.extractStrategistContext()

	systemPrompt := autopilotStrategistSystemPrompt

	userPrompt := fmt.Sprintf(`## Autopilot Goal
%s

## Conversation Context
%s

## Agent's Last Output
%s

## Budget
This is strategist call %d of %d for this run. Plan your guidance accordingly — if the goal is close to completion, prioritize verification and cleanup over new exploration.

What should the agent do next?`, goal, contextStr, lastAssistantText, a.autopilotStrategistCount, maxAutopilotStrategistCalls)

	messages := []provider.Message{
		{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: systemPrompt}}},
		{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: userPrompt}}},
	}

	resp, err := a.auxProviderFor().Chat(ctx, messages, nil)
	if err != nil {
		return nil, fmt.Errorf("strategist call failed: %w", err)
	}
	if resp.Usage.InputTokens > 0 || resp.Usage.OutputTokens > 0 {
		a.emitUsageWithSource(resp.Usage, "strategist")
	}

	var guidance strings.Builder
	for _, block := range resp.Message.Content {
		if block.Type == "text" {
			guidance.WriteString(block.Text)
		}
	}

	result := &strategistResult{
		Guidance: strings.TrimSpace(guidance.String()),
	}

	upper := strings.ToUpper(result.Guidance)

	if strings.Contains(upper, strategistCompleteMarker) {
		result.Complete = true
	} else if idx := strategistWaitingMarkerIndex(result.Guidance); idx >= 0 {
		// Completion precedence: <GOAL_ACHIEVED/> is checked first, so a
		// response carrying both markers finishes the goal instead of
		// silently parking it. The waiting marker counts only at the start of
		// a line: an in-sentence mention is guidance (see
		// strategistWaitingMarkerIndex).
		result.Waiting = true
		result.Guidance = compactStrategistWaitReason(result.Guidance[idx+len(strategistWaitingMarker):])
	}

	debug.Log("agent", "autopilot strategist: complete=%t waiting=%t guidance_len=%d", result.Complete, result.Waiting, len(result.Guidance))
	return result, nil
}

func (a *Agent) extractStrategistContext() string {
	msgs := a.contextManager.Messages()

	summaryIdx := -1
	for i, msg := range msgs {
		for _, block := range msg.Content {
			if block.Type == "text" && strings.Contains(block.Text, "[Previous conversation summary]") {
				summaryIdx = i
				break
			}
		}
		if summaryIdx >= 0 {
			break
		}
	}

	var b strings.Builder

	if summaryIdx >= 0 {

		for _, block := range msgs[summaryIdx].Content {
			if block.Type == "text" {
				b.WriteString("--- Earlier Conversation Summary ---\n")
				b.WriteString(block.Text)
				b.WriteString("\n\n--- Recent Conversation ---\n")
				break
			}
		}
		msgs = msgs[summaryIdx+1:]
	} else {

		start := len(msgs) - 20
		if start < 0 {
			start = 0
		}
		msgs = msgs[start:]
		b.WriteString("--- Conversation ---\n")
	}

	for _, msg := range msgs {
		var parts []string
		for _, block := range msg.Content {
			switch block.Type {
			case "text":
				t := strings.TrimSpace(block.Text)
				if t != "" {
					parts = append(parts, t)
				}
			case "tool_use":

				summary := summarizeToolUse(block.ToolName, block.Input)
				parts = append(parts, summary)
			case "tool_result":

				summary := summarizeToolResult(block.ToolName, block.Output, block.IsError)
				if summary != "" {
					parts = append(parts, summary)
				}
			}
		}
		if len(parts) == 0 {
			continue
		}
		text := strings.Join(parts, "\n")
		const maxMsgLen = 3000
		if len(text) > maxMsgLen {
			runes := []rune(text)
			if len(runes) > maxMsgLen {
				text = string(runes[:maxMsgLen]) + "... [truncated]"
			}
		}

		switch msg.Role {
		case "user":
			b.WriteString("[User] ")
			b.WriteString(text)
			b.WriteString("\n\n")
		case "assistant":
			b.WriteString("[Assistant] ")
			b.WriteString(text)
			b.WriteString("\n\n")
		}
	}

	return strings.TrimSpace(b.String())
}

func summarizeToolUse(toolName string, input json.RawMessage) string {
	var m map[string]any
	if err := json.Unmarshal(input, &m); err != nil {
		return fmt.Sprintf("[Tool Call: %s]", toolName)
	}

	keys := []string{"path", "file_path", "command", "pattern", "url", "query", "name", "agent", "task"}
	for _, key := range keys {
		if v, ok := m[key]; ok {
			s := fmt.Sprintf("%v", v)
			if len(s) > 200 {
				s = s[:200] + "..."
			}
			return fmt.Sprintf("[Tool Call: %s(%s=%s)]", toolName, key, s)
		}
	}
	return fmt.Sprintf("[Tool Call: %s]", toolName)
}

func summarizeToolResult(toolName, output string, isError bool) string {
	if output == "" {
		return ""
	}
	tag := "OK"
	if isError {
		tag = "ERROR"
	}
	runes := []rune(output)

	if toolName == "run_command" || toolName == "bash" || toolName == "start_command" || toolName == "powershell" || toolName == "read_command_output" || toolName == "wait_command" {
		const headLen = 300
		const tailLen = 700
		if len(runes) <= headLen+tailLen {
			return fmt.Sprintf("[Tool Result %s: %s]", tag, string(runes))
		}
		head := string(runes[:headLen])
		tail := string(runes[len(runes)-tailLen:])
		return fmt.Sprintf("[Tool Result %s: %s\n...[%d chars omitted]...\n%s]", tag, head, len(runes)-headLen-tailLen, tail)
	}

	const maxOut = 500
	if len(runes) > maxOut {
		return fmt.Sprintf("[Tool Result %s: %s...]", tag, string(runes[:maxOut]))
	}
	return fmt.Sprintf("[Tool Result %s: %s]", tag, string(runes))
}
