package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSleep_Basic(t *testing.T) {
	s := SleepTool{}
	input, _ := json.Marshal(map[string]interface{}{
		"seconds": 0,
	})
	result, err := s.Execute(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Content)
	}
}

func TestSleep_WithMilliseconds(t *testing.T) {
	s := SleepTool{}
	start := time.Now()
	input, _ := json.Marshal(map[string]interface{}{
		"seconds":      0,
		"milliseconds": 100,
	})
	result, err := s.Execute(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Content)
	}
	elapsed := time.Since(start)
	if elapsed < 90*time.Millisecond {
		t.Errorf("expected ~100ms sleep, got %v", elapsed)
	}
}

func TestSleep_ExceedsMax(t *testing.T) {
	s := SleepTool{}
	input, _ := json.Marshal(map[string]interface{}{
		"seconds": 190,
	})
	result, err := s.Execute(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Error("expected error for exceeding max sleep")
	}
}

func TestSleep_NegativeSeconds(t *testing.T) {
	s := SleepTool{}
	input, _ := json.Marshal(map[string]interface{}{
		"seconds": -1,
	})
	result, err := s.Execute(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Error("expected error for negative seconds")
	}
}

func TestSleepToolDescriptionClarifiesDelayUse(t *testing.T) {
	tool := SleepTool{}
	for _, want := range []string{"Hard cap 3 minutes", "wait_command", "never sleep the full expected duration", "15-60s", "start_command", "one_shot=true"} {
		if !containsAny(tool.Description(), want) {
			t.Fatalf("sleep description should mention %q, got %q", want, tool.Description())
		}
	}
	params := string(tool.Parameters())
	if !containsAny(params, "Hard cap 180s") {
		t.Fatalf("sleep schema should mention max duration, got %s", params)
	}
}

func TestSleep_ContextCancellation(t *testing.T) {
	s := SleepTool{}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	input, _ := json.Marshal(map[string]interface{}{
		"seconds": 120,
	})
	result, err := s.Execute(ctx, input)
	if err == nil {
		t.Error("expected context cancelled error")
	}
	if !containsAny(result.Content, "interrupted") {
		t.Logf("result: %s", result.Content)
	}
}

func TestSleepCronHintBoundaries(t *testing.T) {
	cases := []struct {
		name string
		d    time.Duration
		want bool
	}{
		{name: "zero", d: 0, want: false},
		{name: "100ms", d: 100 * time.Millisecond, want: false},
		{name: "59s", d: 59 * time.Second, want: false},
		{name: "60s", d: 60 * time.Second, want: true},
		{name: "180s", d: 180 * time.Second, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := sleepCronHint(tc.d)
			if tc.want {
				if got == "" {
					t.Fatalf("sleepCronHint(%v) must return the long-wait hint", tc.d)
				}
				for _, want := range []string{"cron_create", `after="3m"`, "one_shot=true"} {
					if !containsAny(got, want) {
						t.Fatalf("sleepCronHint(%v) = %q, want it to mention %q", tc.d, got, want)
					}
				}
				return
			}
			if got != "" {
				t.Fatalf("sleepCronHint(%v) = %q, want empty", tc.d, got)
			}
		})
	}
}

func TestSleepToolDescriptionMentions60sRule(t *testing.T) {
	tool := SleepTool{}
	desc := tool.Description()
	for _, want := range []string{
		"15-60s",
		"Hard cap 3 minutes",
		"never sleep the full expected duration",
		"start_command",
		"wait_command",
		"one_shot=true",
		"<=60s",
		`after="3m"`,
		"do not chain sleeps for the same event",
		"CI run",
		"PR review",
	} {
		if !strings.Contains(desc, want) {
			t.Fatalf("sleep description should mention %q, got %q", want, desc)
		}
	}
	params := string(tool.Parameters())
	for _, want := range []string{"Hard cap 180s", "cron_create", `after=\"3m\"`} {
		if !strings.Contains(params, want) {
			t.Fatalf("sleep schema should mention %q, got %s", want, params)
		}
	}
}

func TestSleep_ShortSleepHasNoCronHint(t *testing.T) {
	cases := []struct {
		name  string
		input map[string]interface{}
	}{
		{name: "zero", input: map[string]interface{}{"seconds": 0}},
		{name: "100ms", input: map[string]interface{}{"seconds": 0, "milliseconds": 100}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(tc.input)
			result, err := SleepTool{}.Execute(context.Background(), raw)
			if err != nil {
				t.Fatal(err)
			}
			if result.IsError {
				t.Fatalf("unexpected error: %s", result.Content)
			}
			if strings.Contains(result.Content, "cron_create") {
				t.Fatalf("short sleep result must not carry the long-wait cron hint: %q", result.Content)
			}
		})
	}
}

func TestSleep_OverLimitMentionsAfter(t *testing.T) {
	cases := []struct {
		name  string
		input map[string]interface{}
	}{
		{name: "seconds over cap", input: map[string]interface{}{"seconds": 181}},
		{name: "milliseconds over cap", input: map[string]interface{}{"milliseconds": 181000}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(tc.input)
			result, err := SleepTool{}.Execute(context.Background(), raw)
			if err != nil {
				t.Fatal(err)
			}
			if !result.IsError {
				t.Fatalf("expected an over-limit error, got: %s", result.Content)
			}
			for _, want := range []string{"cron_create", "after", `"3m"`} {
				if !strings.Contains(result.Content, want) {
					t.Fatalf("over-limit error must mention %q, got %q", want, result.Content)
				}
			}
		})
	}
}
