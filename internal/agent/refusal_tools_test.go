package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

func newTooledRulesAgent(t *testing.T) (*Agent, *tool.Registry) {
	t.Helper()
	a := newRulesAgent(t, 0)
	reg := a.ToolRegistry()
	RegisterRefusalRuleTools(reg, a)
	return a, reg
}

// runGate calls a registered tool the way a model's tool call is run.
func runGate(t *testing.T, a *Agent, reg *tool.Registry, name, args string) tool.Result {
	t.Helper()
	if _, ok := reg.Get(name); !ok {
		t.Fatalf("tool %q is not registered", name)
	}
	tc := provider.ToolCallDelta{ID: "call-1", Name: name, Arguments: json.RawMessage(args)}
	return a.executeToolWithPermissionGate(context.Background(), tc, func(provider.StreamEvent) {})
}

func runUserTurn(t *testing.T, a *Agent, text string, origin ...string) {
	t.Helper()
	if err := a.RunStream(context.Background(), text, func(provider.StreamEvent) {}, origin...); err != nil {
		t.Fatalf("RunStream: %v", err)
	}
}

// The tool records a rule only in a turn that is the user's own words, and
// says so when it does not.
func TestRememberRefusalToolRecordsOnlyOnTheUsersWords(t *testing.T) {
	a, reg := newTooledRulesAgent(t)
	const call = `{"rule":"不要修改 package.json","targets":[{"kind":"path","value":"package.json"}]}`

	res := runGate(t, a, reg, "remember_refusal", call)
	if !res.IsError || len(a.RefusalRules()) != 0 {
		t.Fatalf("outside any run the tool must refuse, got %+v with %d rule(s)", res, len(a.RefusalRules()))
	}

	runUserTurn(t, a, "hello", "human")
	res = runGate(t, a, reg, "remember_refusal", call)
	if res.IsError || !strings.Contains(res.Content, "Recorded as rule 1") {
		t.Fatalf("in the user's turn the rule must be recorded: %+v", res)
	}
	if msg := a.refusalBlock("edit_file", `{"file_path":"package.json","old_text":"a","new_text":"b"}`); msg == "" {
		t.Fatal("the recorded rule must be enforced")
	}

	// a run that is not the user's words - a sub-agent's task, a cron firing
	runUserTurn(t, a, "a task written by the parent model")
	res = runGate(t, a, reg, "remember_refusal", `{"rule":"never run the tests"}`)
	if !res.IsError || len(a.RefusalRules()) != 1 {
		t.Fatalf("a run that is not the user's words must not record, got %+v with %d rule(s)", res, len(a.RefusalRules()))
	}

	// the keyboard's run carrying other text: an expanded skill, a report
	a.InhibitNextRefusalRuleWrite()
	runUserTurn(t, a, "text of an expanded skill", "human")
	res = runGate(t, a, reg, "remember_refusal", `{"rule":"never run the tests"}`)
	if !res.IsError || len(a.RefusalRules()) != 1 {
		t.Fatalf("an inhibited run must not record, got %+v with %d rule(s)", res, len(a.RefusalRules()))
	}

	// a call that names something the gate cannot match is refused as such
	runUserTurn(t, a, "hello again", "human")
	res = runGate(t, a, reg, "remember_refusal", `{"rule":"x","targets":[{"kind":"glob","value":"*"}]}`)
	if !res.IsError || !strings.Contains(res.Content, "target kind") {
		t.Fatalf("an unknown target kind must be refused: %+v", res)
	}
}

// Ending a rule is the user's move: forget_refusal asks in every mode, even
// one where everything else is allowed and even when the user approved the
// same call before, and without someone to ask it is refused.
func TestForgetRefusalToolAsksTheUserInEveryMode(t *testing.T) {
	newReady := func(t *testing.T) (*Agent, *tool.Registry) {
		a, reg := newTooledRulesAgent(t)
		a.SetPermissionPolicy(permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.AutopilotMode))
		runUserTurn(t, a, "hello", "human")
		mustRemember(t, a, "don't touch a.go", pathTarget("a.go"))
		return a, reg
	}
	const call = `{"id":1,"reason":"the user said it is fine to touch a.go now"}`

	t.Run("denied", func(t *testing.T) {
		a, reg := newReady(t)
		a.SetApprovalHandler(func(context.Context, string, string) permission.Decision { return permission.Deny })
		res := runGate(t, a, reg, "forget_refusal", call)
		if !res.IsError || len(a.RefusalRules()) != 1 {
			t.Fatalf("a denied call must leave the rule: %+v, %d rule(s)", res, len(a.RefusalRules()))
		}
	})
	t.Run("approved", func(t *testing.T) {
		a, reg := newReady(t)
		a.SetApprovalHandler(func(context.Context, string, string) permission.Decision { return permission.Allow })
		res := runGate(t, a, reg, "forget_refusal", call)
		if res.IsError || len(a.RefusalRules()) != 0 {
			t.Fatalf("an approved call must end the rule: %+v, %d rule(s)", res, len(a.RefusalRules()))
		}
	})
	t.Run("nobody to ask", func(t *testing.T) {
		a, reg := newReady(t)
		res := runGate(t, a, reg, "forget_refusal", call)
		if !res.IsError || !strings.Contains(res.Content, "non-interactive") || len(a.RefusalRules()) != 1 {
			t.Fatalf("without an approval handler the call must be refused: %+v, %d rule(s)", res, len(a.RefusalRules()))
		}
	})
	t.Run("a learned approval is not the user", func(t *testing.T) {
		a, reg := newReady(t)
		asked := 0
		a.SetApprovalHandler(func(context.Context, string, string) permission.Decision {
			asked++
			return permission.Allow
		})
		runGate(t, a, reg, "forget_refusal", call)
		mustRemember(t, a, "don't touch a.go", pathTarget("a.go"))
		runGate(t, a, reg, "forget_refusal", call)
		if asked != 2 {
			t.Fatalf("the user must be asked every time, the handler ran %d time(s)", asked)
		}
	})
}

// Recording needs no confirmation; ending a rule always does.
func TestRefusalRuleToolsPinnedForModes(t *testing.T) {
	if !permission.IsAlwaysAllowedTool("remember_refusal") {
		t.Fatal("recording a rule must not need confirmation")
	}
	if permission.IsAlwaysAllowedTool("forget_refusal") {
		t.Fatal("ending a rule must always need confirmation")
	}
	if !mandatoryApprovalTools["forget_refusal"] {
		t.Fatal("forget_refusal must be on the list of tools that ask in every mode")
	}
}
