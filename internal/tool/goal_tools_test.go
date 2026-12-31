package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestCompleteGoalToolHandsTheSummaryToTheRuntime(t *testing.T) {
	var got string
	tool := &CompleteGoalTool{Completer: func(summary string) (bool, string) {
		got = summary
		return true, "Goal achieved."
	}}
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"summary":"  Tests pass;   PR merged. "}`))
	if err != nil || res.IsError {
		t.Fatalf("Execute = (%+v, %v), want success", res, err)
	}
	if got != "Tests pass; PR merged." {
		t.Fatalf("summary = %q, want the whitespace-collapsed one line", got)
	}
	if res.Content != "Goal achieved." {
		t.Fatalf("content = %q, want the runtime's reply", res.Content)
	}
}

func TestCompleteGoalToolRefusals(t *testing.T) {
	cases := []struct {
		name    string
		tool    *CompleteGoalTool
		input   string
		wantHas string
	}{
		{"no completer", &CompleteGoalTool{}, `{"summary":"x"}`, "unavailable"},
		{"refused by runtime", &CompleteGoalTool{Completer: func(string) (bool, string) { return false, "no autopilot goal is open" }}, `{"summary":"x"}`, "complete_goal: no autopilot goal is open"},
		{"refused without reply", &CompleteGoalTool{Completer: func(string) (bool, string) { return false, "" }}, `{"summary":"x"}`, "did not record it"},
		{"empty summary", &CompleteGoalTool{Completer: func(string) (bool, string) { return true, "" }}, `{"summary":"   "}`, "summary is required"},
		{"not json", &CompleteGoalTool{Completer: func(string) (bool, string) { return true, "" }}, "nope", "arguments are not JSON"},
		{"too long", &CompleteGoalTool{Completer: func(string) (bool, string) { return true, "" }}, `{"summary":"` + strings.Repeat("x", goalToolMaxLen+1) + `"}`, "keep it to one or two sentences"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := tc.tool.Execute(context.Background(), json.RawMessage(tc.input))
			if err != nil || !res.IsError {
				t.Fatalf("Execute = (%+v, %v), want an error result", res, err)
			}
			if !strings.Contains(res.Content, tc.wantHas) {
				t.Fatalf("content = %q, want it to mention %q", res.Content, tc.wantHas)
			}
		})
	}
}

func TestWaitForExternalToolHandsTheReasonToTheRuntime(t *testing.T) {
	var got string
	tool := &WaitForExternalTool{Waiter: func(reason string) (bool, string) {
		got = reason
		return true, "Recorded."
	}}
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"reason":"Waiting for PR review."}`))
	if err != nil || res.IsError {
		t.Fatalf("Execute = (%+v, %v), want success", res, err)
	}
	if got != "Waiting for PR review." {
		t.Fatalf("reason = %q", got)
	}
	if res.Content != "Recorded." {
		t.Fatalf("content = %q", res.Content)
	}
}

func TestWaitForExternalToolRefusals(t *testing.T) {
	cases := []struct {
		name    string
		tool    *WaitForExternalTool
		input   string
		wantHas string
	}{
		{"no waiter", &WaitForExternalTool{}, `{"reason":"x"}`, "unavailable"},
		{"refused by runtime", &WaitForExternalTool{Waiter: func(string) (bool, string) { return false, "no autopilot goal is open" }}, `{"reason":"x"}`, "wait_for_external: no autopilot goal is open"},
		{"empty reason", &WaitForExternalTool{Waiter: func(string) (bool, string) { return true, "" }}, `{}`, "reason is required"},
		{"not json", &WaitForExternalTool{Waiter: func(string) (bool, string) { return true, "" }}, "{", "arguments are not JSON"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := tc.tool.Execute(context.Background(), json.RawMessage(tc.input))
			if err != nil || !res.IsError {
				t.Fatalf("Execute = (%+v, %v), want an error result", res, err)
			}
			if !strings.Contains(res.Content, tc.wantHas) {
				t.Fatalf("content = %q, want it to mention %q", res.Content, tc.wantHas)
			}
		})
	}
}

// The descriptions are the model's only manual for these tools: they must say
// when to call, warn against premature completion, and point at scheduling the
// resume.
func TestGoalToolDescriptionsCarryTheRules(t *testing.T) {
	complete := (&CompleteGoalTool{}).Description()
	for _, want := range []string{"autopilot goal achieved", "cleared", "verified", "false completion"} {
		if !strings.Contains(complete, want) {
			t.Errorf("complete_goal description lacks %q", want)
		}
	}
	wait := (&WaitForExternalTool{}).Description()
	for _, want := range []string{"Park the autopilot session", "stays open", "ONLY when no actionable work remains", `cron_create(one_shot=true, after="3m"`} {
		if !strings.Contains(wait, want) {
			t.Errorf("wait_for_external description lacks %q", want)
		}
	}
	if (&CompleteGoalTool{}).Name() != "complete_goal" || (&WaitForExternalTool{}).Name() != "wait_for_external" {
		t.Fatal("tool names")
	}
}

// The 500-character limit is declared in the schemas (maxLength), not only
// enforced at runtime: a model that learns the limit from a refused call
// spends a round trip per attempt (owner report 2026-12-31: 790 -> 509 ->
// 503 -> 489 over four calls).
func TestGoalToolSchemasDeclareTheMaxLength(t *testing.T) {
	tools := map[string]interface{ Parameters() json.RawMessage }{
		"complete_goal":     &CompleteGoalTool{},
		"wait_for_external": &WaitForExternalTool{},
	}
	for name, tool := range tools {
		var schema struct {
			Properties map[string]struct {
				MaxLength *int `json:"maxLength"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(tool.Parameters(), &schema); err != nil {
			t.Fatalf("%s: schema is not JSON: %v", name, err)
		}
		if len(schema.Properties) != 1 {
			t.Fatalf("%s: one text argument expected: %+v", name, schema.Properties)
		}
		for field, prop := range schema.Properties {
			if prop.MaxLength == nil || *prop.MaxLength != goalToolMaxLen {
				t.Fatalf("%s.%s must declare maxLength %d in its schema: %+v", name, field, goalToolMaxLen, prop)
			}
		}
	}
}
