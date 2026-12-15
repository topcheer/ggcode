package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// setGoalMaxLen bounds a goal: a sentence or two for the runtime to track
// progress against, not a plan.
const setGoalMaxLen = 1000

// SetGoalTool lets the model declare the goal of an autopilot session with a
// tool call. A line of text for the runtime to find and parse was the previous
// way, and models do not write it reliably: it ends up in prose or a code
// fence, at the end of the answer, or merged with a heading. A tool call
// carries the goal as an argument or does not happen at all.
type SetGoalTool struct {
	// Setter hands the goal to the runtime. ok is false when nothing was
	// recorded, and reply then says why; it becomes an error result.
	Setter func(goal string) (ok bool, reply string)
}

func (t *SetGoalTool) Name() string { return "set_goal" }

func (t *SetGoalTool) Description() string {
	return "Declare the goal of this autopilot session: one sentence saying what you will achieve and what shows it is done. " +
		"The runtime tracks progress against it and an independent strategist decides when it is reached. " +
		"Call it once before any other work, and again only when the goal itself has to change."
}

func (t *SetGoalTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"goal": {
				"type": "string",
				"description": "One sentence: what will be achieved, where, and what shows it is done."
			}
		},
		"required": ["goal"]
	}`)
}

func (t *SetGoalTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	if t.Setter == nil {
		return Result{Content: "set_goal unavailable in this runtime (no goal setter bound).", IsError: true}, nil
	}
	goal, problem := setGoalArgument(input)
	if problem != "" {
		return Result{Content: problem, IsError: true}, nil
	}
	ok, reply := t.Setter(goal)
	if !ok {
		if strings.TrimSpace(reply) == "" {
			reply = "the runtime did not record it."
		}
		return Result{Content: "set_goal: " + reply, IsError: true}, nil
	}
	return Result{Content: reply}, nil
}

// setGoalArgument is the goal the call carries; problem says what is wrong
// with the call instead.
func setGoalArgument(input json.RawMessage) (goal, problem string) {
	var args struct {
		Goal string `json:"goal"`
	}
	if len(input) > 0 {
		if err := json.Unmarshal(input, &args); err != nil {
			return "", `set_goal: arguments are not JSON; pass {"goal": "<one sentence>"}.`
		}
	}
	goal = strings.TrimSpace(args.Goal)
	switch {
	case goal == "":
		return "", "set_goal: goal is required - one sentence saying what you will achieve."
	case len(goal) > setGoalMaxLen:
		return "", fmt.Sprintf("set_goal: the goal is %d characters; keep it to one sentence, %d at most.", len(goal), setGoalMaxLen)
	}
	return goal, ""
}
