package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestRememberRefusalArguments(t *testing.T) {
	for _, c := range []struct {
		name, args, wantProblem string
	}{
		{"a rule with targets", `{"rule":"不要动 package.json","targets":[{"kind":"path","value":"package.json"}]}`, ""},
		{"a rule without targets is a reminder", `{"rule":"回答简短一些"}`, ""},
		{"no rule", `{"targets":[{"kind":"path","value":"a.go"}]}`, "rule is required"},
		{"blank rule", `{"rule":"   "}`, "rule is required"},
		{"unknown target kind", `{"rule":"x","targets":[{"kind":"glob","value":"*"}]}`, "target kind"},
		{"target without a value", `{"rule":"x","targets":[{"kind":"path"}]}`, "needs a value"},
		{"not JSON", `rule=never`, "not JSON"},
		// read leniently: a call that is not recorded leaves the user's
		// prohibition with no enforcement at all
		{"the rule under description", `{"description":"不要修改 package.json","targets":[{"kind":"path","value":"package.json"}]}`, ""},
		{"rule wins over description", `{"rule":"never push","description":"a label"}`, ""},
		{"targets as strings", `{"rule":"x","targets":["path: a.go","--force","make deploy","internal/auth/core.go"]}`, ""},
		{"neither rule nor description", `{"targets":[{"kind":"path","value":"a.go"}]}`, "rule is required"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rule, targets, problem := rememberRefusalArguments(json.RawMessage(c.args))
			if c.wantProblem == "" {
				if problem != "" || rule == "" {
					t.Fatalf("want the call accepted, got problem %q", problem)
				}
				if c.name == "the rule under description" && rule != "不要修改 package.json" {
					t.Fatalf("the rule text must come from description, got %q", rule)
				}
				if c.name == "rule wins over description" && rule != "never push" {
					t.Fatalf("rule must win over description, got %q", rule)
				}
				if c.name == "targets as strings" {
					want := []RefusalTarget{{"path", "a.go"}, {"flag", "--force"}, {"command", "make deploy"}, {"path", "internal/auth/core.go"}}
					if len(targets) != len(want) {
						t.Fatalf("targets: got %+v, want %+v", targets, want)
					}
					for i := range want {
						if targets[i] != want[i] {
							t.Fatalf("target %d: got %+v, want %+v", i, targets[i], want[i])
						}
					}
				}
				return
			}
			if !strings.Contains(problem, c.wantProblem) {
				t.Fatalf("problem %q does not say %q", problem, c.wantProblem)
			}
		})
	}
}

func TestForgetRefusalArguments(t *testing.T) {
	calls := 0
	tool := &ForgetRefusalTool{Forget: func(id int, reason string) (bool, string) {
		calls++
		return true, "ended"
	}}
	for _, c := range []struct{ name, args, want string }{
		{"no id", `{"reason":"ok"}`, "id is required"},
		{"no reason", `{"id":1}`, "reason is required"},
		{"not JSON", `id=1`, "not JSON"},
	} {
		res, _ := tool.Execute(context.Background(), json.RawMessage(c.args))
		if !res.IsError || !strings.Contains(res.Content, c.want) {
			t.Fatalf("%s: got %+v, want an error saying %q", c.name, res, c.want)
		}
	}
	if calls != 0 {
		t.Fatalf("an invalid call must not reach the runtime, which ran %d time(s)", calls)
	}
	res, _ := tool.Execute(context.Background(), json.RawMessage(`{"id":1,"reason":"the user lifted it"}`))
	if res.IsError || res.Content != "ended" {
		t.Fatalf("a valid call must reach the runtime: %+v", res)
	}
}

// A sub-agent holds a read-only copy of the rules of the session that
// started it, so the two tools are never put in its registry.
func TestRefusalRuleToolsAreNotHandedToSubAgents(t *testing.T) {
	for _, name := range []string{"remember_refusal", "forget_refusal"} {
		found := false
		for _, blocked := range subAgentBlockedTools {
			if blocked == name {
				found = true
			}
		}
		if !found {
			t.Errorf("%q is not on the sub-agent blocked list", name)
		}
	}
}
