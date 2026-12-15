package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/session"
)

// refusalRuleStateOf is what the agents a delegation tool starts inherit:
// the refusal rules of the session that delegated the work, handed down in
// the context of the delegating run.
func refusalRuleStateOf(ctx context.Context) func() ([]session.RefusalRule, []string) {
	return func() ([]session.RefusalRule, []string) { return session.RefusalRuleStateFromContext(ctx) }
}

// RefusalTarget is one thing a refusal rule forbids acting on, as the model
// names it. Kind is path, command, flag or tool.
type RefusalTarget struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

const rememberRefusalMaxTargets = 8

// lenientRefusalTarget reads a target given as the object the schema names
// or as one string: "kind: value", or a bare value whose kind is inferred.
type lenientRefusalTarget struct {
	target RefusalTarget
	text   string
}

func (t *lenientRefusalTarget) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		t.text = s
		return nil
	}
	return json.Unmarshal(b, &t.target)
}

// refusalTargetFromString reads "kind: value"; a bare value is a flag when
// it starts with a dash, a path when it names a file or directory, and a
// command otherwise.
func refusalTargetFromString(s string) RefusalTarget {
	kind, value, _ := strings.Cut(s, ":")
	value = strings.TrimSpace(value)
	if value != "" {
		switch strings.ToLower(strings.TrimSpace(kind)) {
		case "path", "command", "flag", "tool":
			return RefusalTarget{Kind: strings.ToLower(strings.TrimSpace(kind)), Value: value}
		}
	}
	v := strings.TrimSpace(s)
	switch {
	case strings.HasPrefix(v, "-"):
		return RefusalTarget{Kind: "flag", Value: v}
	case strings.ContainsAny(v, "/.") && !strings.ContainsAny(v, " \t"):
		return RefusalTarget{Kind: "path", Value: v}
	}
	return RefusalTarget{Kind: "command", Value: v}
}

// RememberRefusalTool lets the model record a standing prohibition the user
// gave, as a tool call. The rule then holds for the rest of the session: the
// runtime blocks write actions on its targets before they run and repeats
// the rule to the model after compaction.
//
// The arguments are read leniently, because a call that is not recorded
// leaves the user's prohibition with no enforcement at all: the rule text is
// also accepted under "description" (models that label their calls put it
// there), and a target is also accepted as one string, "path: a.go" or a
// bare value whose kind is inferred. "rule" is deliberately not a
// schema-required parameter: the required-parameter check runs before this
// tool and would reject those calls before they could be read.
//
// The model decides what is a standing prohibition; that is what makes this
// work in every language, where matching keywords in the user's words did
// not. Targets are structured, so the block does not depend on the wording
// either.
type RememberRefusalTool struct {
	// Store hands the rule to the runtime. ok is false when nothing was
	// recorded, and reply then says why; it becomes an error result.
	Store func(rule string, targets []RefusalTarget) (ok bool, reply string)
}

func (t *RememberRefusalTool) Name() string { return "remember_refusal" }

func (t *RememberRefusalTool) Description() string {
	return "Record a standing prohibition the user just gave, so that it holds for the rest of this session: " +
		"write actions on its targets are blocked before they run, and the rule is repeated to you after compaction. " +
		"Call it when the user forbids something for good, in whatever language they use - \"never push with --force\", " +
		"\"不要动 package.json\" - and only then: a remark that is scoped to the task at hand (\"for now\", \"this time\", " +
		"\"until X is done\") is part of the task, not a rule. Name the targets precisely: path (a file or directory), " +
		"command (its words), flag (a command-line switch), tool (a tool name). A rule without targets is a reminder only. " +
		"Example: {\"rule\": \"不要修改 package.json\", \"targets\": [{\"kind\": \"path\", \"value\": \"package.json\"}]}"
}

func (t *RememberRefusalTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"rule": {
				"type": "string",
				"description": "The prohibition in the user's own words, one sentence."
			},
			"targets": {
				"type": "array",
				"maxItems": 8,
				"items": {
					"type": "object",
					"properties": {
						"kind": {"type": "string", "enum": ["path", "command", "flag", "tool"]},
						"value": {"type": "string"}
					},
					"required": ["kind", "value"]
				},
				"description": "What the rule forbids acting on: a file or directory path, the words of a command, a flag, or a tool name."
			}
		}
	}`)
}

func (t *RememberRefusalTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	if t.Store == nil {
		return Result{Content: "remember_refusal unavailable in this runtime (no rule store bound).", IsError: true}, nil
	}
	rule, targets, problem := rememberRefusalArguments(input)
	if problem != "" {
		return Result{Content: problem, IsError: true}, nil
	}
	ok, reply := t.Store(rule, targets)
	if !ok {
		if strings.TrimSpace(reply) == "" {
			reply = "the runtime did not record it."
		}
		return Result{Content: "remember_refusal: " + reply, IsError: true}, nil
	}
	return Result{Content: reply}, nil
}

// rememberRefusalArguments is what the call carries; problem says what is
// wrong with the call instead.
func rememberRefusalArguments(input json.RawMessage) (rule string, targets []RefusalTarget, problem string) {
	var args struct {
		Rule        string                 `json:"rule"`
		Description string                 `json:"description"`
		Targets     []lenientRefusalTarget `json:"targets"`
	}
	if len(input) > 0 {
		if err := json.Unmarshal(input, &args); err != nil {
			return "", nil, `remember_refusal: arguments are not JSON; pass {"rule": "<one sentence>", "targets": [{"kind": "path", "value": "..."}]}.`
		}
	}
	rule = strings.TrimSpace(args.Rule)
	if rule == "" {
		rule = strings.TrimSpace(args.Description)
	}
	if rule == "" {
		return "", nil, `remember_refusal: rule is required - the prohibition in the user's own words, as in {"rule": "不要修改 package.json", "targets": [{"kind": "path", "value": "package.json"}]}.`
	}
	for _, lt := range args.Targets {
		t := lt.target
		if t.Kind == "" && t.Value == "" && lt.text != "" {
			t = refusalTargetFromString(lt.text)
		}
		t.Value = strings.TrimSpace(t.Value)
		switch t.Kind {
		case "path", "command", "flag", "tool":
		default:
			return "", nil, fmt.Sprintf("remember_refusal: target kind %q is not one of path, command, flag, tool.", t.Kind)
		}
		if t.Value == "" {
			return "", nil, "remember_refusal: every target needs a value."
		}
		targets = append(targets, t)
	}
	if len(targets) > rememberRefusalMaxTargets {
		return "", nil, fmt.Sprintf("remember_refusal: a rule names at most %d targets.", rememberRefusalMaxTargets)
	}
	return rule, targets, ""
}

// ForgetRefusalTool lets the model end a refusal rule the user has lifted.
// It is the one tool that asks the user in every mode: a rule is the user's,
// and a model that has just been blocked must not be able to lift it itself.
type ForgetRefusalTool struct {
	// Forget ends the rule in the runtime. ok is false when nothing was
	// ended, and reply then says why; it becomes an error result.
	Forget func(id int, reason string) (ok bool, reply string)
}

func (t *ForgetRefusalTool) Name() string { return "forget_refusal" }

func (t *ForgetRefusalTool) Description() string {
	return "End a refusal rule the user has lifted. The user is asked to confirm this call; without their approval it is refused. " +
		"Pass the rule's number as the rules block or /refusals lists it, and state in reason what the user said that lifts it."
}

func (t *ForgetRefusalTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"id": {
				"type": "integer",
				"description": "The number of the rule, as listed."
			},
			"reason": {
				"type": "string",
				"description": "What the user said that lifts the rule."
			}
		},
		"required": ["id", "reason"]
	}`)
}

func (t *ForgetRefusalTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	if t.Forget == nil {
		return Result{Content: "forget_refusal unavailable in this runtime (no rule store bound).", IsError: true}, nil
	}
	var args struct {
		ID     int    `json:"id"`
		Reason string `json:"reason"`
	}
	if len(input) > 0 {
		if err := json.Unmarshal(input, &args); err != nil {
			return Result{Content: `forget_refusal: arguments are not JSON; pass {"id": <rule number>, "reason": "<what the user said>"}.`, IsError: true}, nil
		}
	}
	reason := strings.TrimSpace(args.Reason)
	switch {
	case args.ID < 1:
		return Result{Content: "forget_refusal: id is required - the number of the rule as listed.", IsError: true}, nil
	case reason == "":
		return Result{Content: "forget_refusal: reason is required - what the user said that lifts the rule.", IsError: true}, nil
	}
	ok, reply := t.Forget(args.ID, reason)
	if !ok {
		if strings.TrimSpace(reply) == "" {
			reply = "the runtime did not end it."
		}
		return Result{Content: "forget_refusal: " + reply, IsError: true}, nil
	}
	return Result{Content: reply}, nil
}
