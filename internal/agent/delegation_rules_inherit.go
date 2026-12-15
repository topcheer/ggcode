package agent

import (
	"encoding/json"
	"strings"

	"github.com/topcheer/ggcode/internal/provider"
)

// delegationTaskField names the parameter that carries a delegated task.
var delegationTaskField = map[string]string{
	"spawn_agent":    "task",
	"use_namedagent": "task",
	"delegate":       "prompt",
}

const inheritedRulesMarker = "[inherited-rules]"

// inheritDelegationRules states the session's refusal rules in a delegated
// task. A sub-agent in this process also receives them for its gate
// (InheritRefusalRules); this text is what reaches a runtime that has no
// access to the session, such as another CLI agent started through delegate.
// The rules are the ones the model recorded, so this holds in any language
// the user speaks.
func (a *Agent) inheritDelegationRules(tc provider.ToolCallDelta) provider.ToolCallDelta {
	field, ok := delegationTaskField[tc.Name]
	if !ok {
		return tc
	}
	lines := a.refusalRules.renderRuleLines()
	if lines == "" {
		return tc
	}
	var args map[string]json.RawMessage
	if json.Unmarshal(tc.Arguments, &args) != nil || args == nil {
		return tc
	}
	raw, ok := args[field]
	if !ok {
		return tc
	}
	var task string
	if json.Unmarshal(raw, &task) != nil {
		return tc
	}
	if strings.Contains(task, inheritedRulesMarker) {
		return tc
	}
	task += "\n\n" + inheritedRulesMarker +
		" (BINDING - refusal rules the user set in the session that delegated this; they apply to you too):\n" +
		lines
	args[field], _ = json.Marshal(task)
	out, err := json.Marshal(args)
	if err != nil {
		return tc
	}
	tc.Arguments = out
	return tc
}
