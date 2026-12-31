package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// goalToolMaxLen bounds the one-line text the completion / waiting tools carry
// into the transcript: a sentence, not a report. It is enforced at runtime
// AND declared in the tool schemas (maxLength): a limit the model only learns
// from a refused call costs a round trip per attempt (an agent trimmed its
// summary 790 -> 509 -> 503 -> 489 over four calls, owner report 2026-12-31).
const goalToolMaxLen = 500

// CompleteGoalTool lets the model end its own autopilot session with a tool
// call, the deterministic counterpart of set_goal: the strategist's
// <GOAL_ACHIEVED/> marker is an LLM reading of the transcript, while this call
// is the worker stating "done" explicitly. The runtime clears the goal and the
// run ends when the model finishes its turn; the independent strategist is not
// consulted again for this run (its verification path still runs).
type CompleteGoalTool struct {
	// Completer hands the summary to the runtime. ok is false when nothing
	// was completed, and reply then says why; it becomes an error result.
	Completer func(summary string) (ok bool, reply string)
}

func (t *CompleteGoalTool) Name() string { return "complete_goal" }

func (t *CompleteGoalTool) Description() string {
	return "Declare the autopilot goal achieved and end the session: the goal is cleared and the run stops when you finish this turn. " +
		"Call it once, only after the acceptance criteria are met and verified (build, tests, the real path) - false completion wastes the user's time because they must check and redo incomplete work. " +
		"When in doubt, keep working instead."
}

func (t *CompleteGoalTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"summary": {
				"type": "string",
				"maxLength": 500,
				"description": "One or two sentences, at most 500 characters (a longer call is refused): what was achieved and what shows it is done (tests run, PR merged, checks green)."
			}
		},
		"required": ["summary"]
	}`)
}

func (t *CompleteGoalTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	if t.Completer == nil {
		return Result{Content: "complete_goal unavailable in this runtime (no goal completer bound).", IsError: true}, nil
	}
	summary, problem := goalToolArgument("complete_goal", input, "summary")
	if problem != "" {
		return Result{Content: problem, IsError: true}, nil
	}
	ok, reply := t.Completer(summary)
	if !ok {
		if strings.TrimSpace(reply) == "" {
			reply = "the runtime did not record it."
		}
		return Result{Content: "complete_goal: " + reply, IsError: true}, nil
	}
	return Result{Content: reply}, nil
}

// WaitForExternalTool lets the model park its own autopilot session when the
// remaining work depends on an external event (PR review, CI, human approval,
// another service): the run ends cleanly when the model finishes its turn and
// the goal stays open, so the next user message or scheduled cron resumes it.
// It is the deterministic counterpart of the strategist's
// <WAITING_FOR_EXTERNAL/> marker.
type WaitForExternalTool struct {
	// Waiter records the reason. ok is false when there is nothing to park,
	// and reply then says why; it becomes an error result.
	Waiter func(reason string) (ok bool, reply string)
}

func (t *WaitForExternalTool) Name() string { return "wait_for_external" }

func (t *WaitForExternalTool) Description() string {
	return "Park the autopilot session until an external event happens (PR review or merge, CI run, human approval, another service) and end this run cleanly; the goal stays open and resumes on the next user message or a scheduled cron. " +
		"Call it ONLY when no actionable work remains right now - not while work or verification remains, and not as a way to stop early. " +
		"If the event has a predictable time, first schedule the resume with cron_create(one_shot=true, after=\"3m\", prompt=\"Re-check and continue\"), then call this."
}

func (t *WaitForExternalTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"reason": {
				"type": "string",
				"maxLength": 500,
				"description": "One line, at most 500 characters: what external state the goal is waiting for (e.g. \"Waiting for PR review\", \"Waiting for CI run to finish\")."
			}
		},
		"required": ["reason"]
	}`)
}

func (t *WaitForExternalTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	if t.Waiter == nil {
		return Result{Content: "wait_for_external unavailable in this runtime (no waiter bound).", IsError: true}, nil
	}
	reason, problem := goalToolArgument("wait_for_external", input, "reason")
	if problem != "" {
		return Result{Content: problem, IsError: true}, nil
	}
	ok, reply := t.Waiter(reason)
	if !ok {
		if strings.TrimSpace(reply) == "" {
			reply = "the runtime did not record it."
		}
		return Result{Content: "wait_for_external: " + reply, IsError: true}, nil
	}
	return Result{Content: reply}, nil
}

// goalToolArgument is the one-line text the call carries under field; problem
// says what is wrong with the call instead.
func goalToolArgument(toolName string, input json.RawMessage, field string) (text, problem string) {
	var args map[string]string
	if len(input) > 0 {
		if err := json.Unmarshal(input, &args); err != nil {
			return "", fmt.Sprintf("%s: arguments are not JSON; pass {\"%s\": \"<one line>\"}.", toolName, field)
		}
	}
	text = strings.Join(strings.Fields(args[field]), " ")
	switch {
	case text == "":
		return "", fmt.Sprintf("%s: %s is required - one line saying what this is about.", toolName, field)
	case len([]rune(text)) > goalToolMaxLen:
		return "", fmt.Sprintf("%s: %s is %d characters; keep it to one or two sentences, %d at most - shorten it to the essentials and call again.", toolName, field, len([]rune(text)), goalToolMaxLen)
	}
	return text, ""
}
