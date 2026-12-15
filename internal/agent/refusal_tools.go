package agent

import (
	"errors"
	"fmt"

	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tool"
)

// RegisterRefusalRuleTools puts the two refusal-rule tools on the registry:
// the model records a standing prohibition the user gave with
// remember_refusal, and ends one the user lifted with forget_refusal.
func RegisterRefusalRuleTools(registry *tool.Registry, a *Agent) {
	if registry == nil {
		return
	}
	_ = registry.Register(&tool.RememberRefusalTool{
		Store: func(rule string, targets []tool.RefusalTarget) (bool, string) {
			reply, err := a.RememberRefusalFromTool(rule, targets)
			return err == nil, reply
		},
	})
	_ = registry.Register(&tool.ForgetRefusalTool{
		Forget: func(id int, reason string) (bool, string) {
			reply, err := a.ForgetRefusalFromTool(id, reason)
			return err == nil, reply
		},
	})
}

// RememberRefusalFromTool is what the remember_refusal tool calls. A rule
// may be recorded only in a turn that is the user's own words: a sub-agent's
// task, a cron firing or an expanded skill is not the user refusing
// anything.
func (a *Agent) RememberRefusalFromTool(rule string, targets []tool.RefusalTarget) (string, error) {
	if !a.RulesMayChange() {
		return "a rule may be recorded only in a turn that is the user's own words, and this one is not.", errRefusalNotRecorded
	}
	converted := make([]session.RefusalTarget, 0, len(targets))
	for _, t := range targets {
		converted = append(converted, session.RefusalTarget{Kind: session.RefusalTargetKind(t.Kind), Value: t.Value})
	}
	if len(converted) == 0 {
		converted = nil
	}
	r, err := a.RememberRefusal(rule, converted, "remember_refusal")
	if err != nil {
		return err.Error(), err
	}
	note := " It is a reminder only: nothing is blocked for it."
	if len(r.Targets) > 0 {
		note = " Write actions on its targets are blocked from now on."
	}
	return fmt.Sprintf("Recorded as rule %d: %q.%s It holds until the user lifts it or the session ends.", r.ID, r.Rule, note), nil
}

var errRefusalNotRecorded = errors.New("refusal rule not recorded")

// ForgetRefusalFromTool is what the forget_refusal tool calls after the user
// approved it (the permission gate asks in every mode).
func (a *Agent) ForgetRefusalFromTool(id int, reason string) (string, error) {
	if err := a.ForgetRefusalByID(id, "forget_refusal: "+reason); err != nil {
		return err.Error(), err
	}
	return fmt.Sprintf("Rule %d is ended. The action it refused is allowed again.", id), nil
}
