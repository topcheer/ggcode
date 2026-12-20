package tool

import (
	"context"
	"encoding/json"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/cron"
)

type delayedCronPayload struct {
	ID        string
	CronExpr  string
	Prompt    string
	Recurring bool
	Persist   bool
	NextFire  time.Time
	Note      string `json:"note"`
}

func newDelayTestScheduler(t *testing.T) *cron.Scheduler {
	t.Helper()
	s := cron.NewScheduler(nil, filepath.Join(t.TempDir(), "cron.json"))
	t.Cleanup(s.Shutdown)
	return s
}

func executeDelayedCron(t *testing.T, s *cron.Scheduler, input string) delayedCronPayload {
	t.Helper()
	result, err := CronCreateTool{Scheduler: s}.Execute(context.Background(), json.RawMessage(input))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Content)
	}
	var payload delayedCronPayload
	if err := json.Unmarshal([]byte(result.Content), &payload); err != nil {
		t.Fatalf("result is not leading JSON: %v\n%s", err, result.Content)
	}
	return payload
}

func requireDelayedOneShot(t *testing.T, s *cron.Scheduler, payload delayedCronPayload, wantDelay time.Duration) {
	t.Helper()
	if payload.CronExpr != "" {
		t.Fatalf("delayed one-shot must have no cron expression, got %q", payload.CronExpr)
	}
	if payload.Recurring {
		t.Fatal("delayed one-shot must not be recurring")
	}
	if !payload.Persist {
		t.Fatal("delayed one-shot must be durable (Persist=true)")
	}
	if !strings.Contains(payload.Note, "durable one-shot") || !strings.Contains(payload.Note, "next fire:") {
		t.Fatalf("note must explain durability and next fire, got %q", payload.Note)
	}
	want := time.Now().Add(wantDelay)
	if diff := math.Abs(payload.NextFire.Sub(want).Seconds()); diff > 5 {
		t.Fatalf("NextFire = %s, want ~%s (diff %.1fs)", payload.NextFire, want, diff)
	}
	job, ok := s.Get(payload.ID)
	if !ok {
		t.Fatalf("job %s not in scheduler", payload.ID)
	}
	if job.Recurring || !job.Persist || job.CronExpr != "" {
		t.Fatalf("scheduler job = %+v, want a durable cron-less one-shot", job)
	}
}

func TestCronCreateTool_AfterCreatesDurableOneShot(t *testing.T) {
	s := newDelayTestScheduler(t)
	payload := executeDelayedCron(t, s, `{"one_shot":true,"after":"3m","prompt":"Re-check CI and continue","description":"Re-check CI"}`)
	requireDelayedOneShot(t, s, payload, 3*time.Minute)
}

func TestCronCreateTool_AfterSecondsCreatesDurableOneShot(t *testing.T) {
	s := newDelayTestScheduler(t)
	payload := executeDelayedCron(t, s, `{"one_shot":true,"after_seconds":90,"prompt":"Re-check the PR","description":"Re-check PR"}`)
	requireDelayedOneShot(t, s, payload, 90*time.Second)
}

func TestCronCreateTool_DelayConflicts(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "after with cron",
			input: `{"cron":"*/5 * * * *","after":"3m","prompt":"p","description":"d"}`,
			want:  "mutually exclusive",
		},
		{
			name:  "after with recurring true",
			input: `{"after":"3m","recurring":true,"prompt":"p","description":"d"}`,
			want:  "recurring=true conflicts",
		},
		{
			name:  "after with one_shot false",
			input: `{"after":"3m","one_shot":false,"prompt":"p","description":"d"}`,
			want:  "one_shot=false conflicts",
		},
		{
			name:  "after with after_seconds",
			input: `{"after":"3m","after_seconds":90,"prompt":"p","description":"d"}`,
			want:  "mutually exclusive",
		},
		{
			name:  "invalid duration",
			input: `{"after":"soon","prompt":"p","description":"d"}`,
			want:  "invalid after duration",
		},
		{
			name:  "zero duration",
			input: `{"after":"0s","prompt":"p","description":"d"}`,
			want:  "must be positive",
		},
		{
			name:  "negative duration",
			input: `{"after":"-1m","prompt":"p","description":"d"}`,
			want:  "must be positive",
		},
		{
			name:  "over 90 days",
			input: `{"after":"2161h","prompt":"p","description":"d"}`,
			want:  "90-day limit",
		},
		{
			name:  "zero after_seconds",
			input: `{"after_seconds":0,"prompt":"p","description":"d"}`,
			want:  "must be positive",
		},
		{
			name:  "no cron and no delay",
			input: `{"prompt":"p","description":"d"}`,
			want:  "exactly one of cron, after, or after_seconds",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newDelayTestScheduler(t)
			result, err := CronCreateTool{Scheduler: s}.Execute(context.Background(), json.RawMessage(tc.input))
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if !result.IsError {
				t.Fatalf("expected an error mentioning %q, got success: %s", tc.want, result.Content)
			}
			if !strings.Contains(result.Content, tc.want) {
				t.Fatalf("error = %q, want it to mention %q", result.Content, tc.want)
			}
			if jobs := s.List(); len(jobs) != 0 {
				t.Fatalf("rejected create left %d job(s) behind", len(jobs))
			}
		})
	}
}

func TestCronCreateTool_ParametersDocumentDelay(t *testing.T) {
	desc := CronCreateTool{}.Description()
	for _, want := range []string{
		`after="3m"`,
		"durable delayed one-shot",
		"one_shot=true",
		"persisted across restarts",
	} {
		if !strings.Contains(desc, want) {
			t.Fatalf("cron_create description must mention %q, got %q", want, desc)
		}
	}
	params := string(CronCreateTool{}.Parameters())
	for _, want := range []string{`"after"`, `"after_seconds"`, "Mutually exclusive with cron"} {
		if !strings.Contains(params, want) {
			t.Fatalf("cron_create schema must mention %q, got %s", want, params)
		}
	}
	// cron is no longer schema-required; Execute enforces exactly-one instead.
	var schema struct {
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(CronCreateTool{}.Parameters(), &schema); err != nil {
		t.Fatalf("parse schema: %v", err)
	}
	for _, req := range schema.Required {
		if req == "cron" {
			t.Fatal("cron must not be schema-required once after/after_seconds exist")
		}
	}
}
