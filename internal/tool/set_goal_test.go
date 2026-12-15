package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestSetGoalToolHandsTheGoalToTheRuntime(t *testing.T) {
	var got []string
	setGoal := &SetGoalTool{Setter: func(goal string) (bool, string) {
		got = append(got, goal)
		return true, "Goal set: " + goal
	}}
	if setGoal.Name() != "set_goal" {
		t.Fatalf("Name() = %q, want set_goal", setGoal.Name())
	}

	res, err := setGoal.Execute(context.Background(), json.RawMessage(`{"goal":"  ship the goal tool  "}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.IsError {
		t.Fatalf("a good goal is an error: %q", res.Content)
	}
	if len(got) != 1 || got[0] != "ship the goal tool" {
		t.Fatalf("the runtime got %q, want the trimmed goal once", got)
	}
	if res.Content != "Goal set: ship the goal tool" {
		t.Fatalf("Content = %q, want the runtime's reply", res.Content)
	}
}

func TestSetGoalToolRefusesWhatItCannotRecord(t *testing.T) {
	calls := 0
	setGoal := &SetGoalTool{Setter: func(string) (bool, string) {
		calls++
		return true, ""
	}}
	for name, input := range map[string]string{
		"empty":     `{"goal":"   "}`,
		"missing":   `{}`,
		"not JSON":  `goal: ship it`,
		"too long":  `{"goal":"` + strings.Repeat("x", setGoalMaxLen+1) + `"}`,
		"not asked": `{"task":"ship it"}`,
	} {
		res, _ := setGoal.Execute(context.Background(), json.RawMessage(input))
		if !res.IsError {
			t.Errorf("%s: result is not an error: %q", name, res.Content)
		}
	}
	if calls != 0 {
		t.Fatalf("the runtime was asked %d time(s) about goals it could not record", calls)
	}
}

func TestSetGoalToolReportsTheRuntimeRefusal(t *testing.T) {
	setGoal := &SetGoalTool{Setter: func(string) (bool, string) {
		return false, "no autopilot session is running; nothing was recorded"
	}}
	res, _ := setGoal.Execute(context.Background(), json.RawMessage(`{"goal":"ship it"}`))
	if !res.IsError || !strings.Contains(res.Content, "nothing was recorded") {
		t.Fatalf("refusal = %q (error=%v), want the runtime's reason as an error", res.Content, res.IsError)
	}
}

func TestSetGoalToolWithoutARuntime(t *testing.T) {
	res, err := (&SetGoalTool{}).Execute(context.Background(), json.RawMessage(`{"goal":"ship it"}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !res.IsError || !strings.Contains(res.Content, "unavailable") {
		t.Fatalf("without a runtime = %q (error=%v), want it said", res.Content, res.IsError)
	}
}
