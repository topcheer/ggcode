package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/cron"
)

func TestCronToolDescriptionsClarifyPersistenceAndLoadedState(t *testing.T) {
	createDesc := CronCreateTool{}.Description()
	for _, want := range []string{"recurring=false", "not persisted", "not persisted"} {
		if !strings.Contains(createDesc, want) {
			t.Fatalf("cron_create description should mention %q, got %q", want, createDesc)
		}
	}

	deleteDesc := CronDeleteTool{}.Description()
	for _, want := range []string{"future schedule only", "does not cancel prompts", "already started"} {
		if !strings.Contains(deleteDesc, want) {
			t.Fatalf("cron_delete description should mention %q, got %q", want, deleteDesc)
		}
	}

	listDesc := CronListTool{}.Description()
	for _, want := range []string{"currently loaded", "for this workspace", "recurring and one-shot"} {
		if !strings.Contains(listDesc, want) {
			t.Fatalf("cron_list description should mention %q, got %q", want, listDesc)
		}
	}
}

func TestCronCreateTool_Execute(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()
	tool := CronCreateTool{Scheduler: s}

	result, err := tool.Execute(context.Background(), json.RawMessage(`{
		"cron": "*/5 * * * *",
		"prompt": "check status",
		"recurring": false
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Content)
	}
	if !strings.Contains(result.Content, "cron-1") {
		t.Errorf("expected job ID in result, got: %s", result.Content)
	}
}

func TestCronCreateTool_NilScheduler(t *testing.T) {
	tool := CronCreateTool{}
	result, err := tool.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Error("expected error for nil scheduler")
	}
}

func TestCronCreateTool_InvalidInput(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()
	tool := CronCreateTool{Scheduler: s}

	result, err := tool.Execute(context.Background(), json.RawMessage(`invalid json`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Error("expected error for invalid JSON")
	}
}

func TestCronCreateTool_EmptyCron(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()
	tool := CronCreateTool{Scheduler: s}

	result, err := tool.Execute(context.Background(), json.RawMessage(`{"cron":"","prompt":"test"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Error("expected error for empty cron")
	}
}

func TestCronCreateTool_EmptyPrompt(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()
	tool := CronCreateTool{Scheduler: s}

	result, err := tool.Execute(context.Background(), json.RawMessage(`{"cron":"*/5 * * * *","prompt":""}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Error("expected error for empty prompt")
	}
}

func TestCronDeleteTool_NotFound(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()
	tool := CronDeleteTool{Scheduler: s}

	// #5673: delete of an already-gone job is idempotent and tolerant — most
	// commonly a one-shot job that fired and self-deleted. It must NOT be an
	// error, and must explain why nothing needed deleting.
	result, err := tool.Execute(context.Background(), json.RawMessage(`{"jobId":"nonexistent"}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Errorf("expected idempotent success for already-gone job, got error: %s", result.Content)
	}
	if !strings.Contains(result.Content, "already gone") {
		t.Errorf("expected explanatory content, got: %s", result.Content)
	}
}

func TestCronDeleteTool_NilScheduler(t *testing.T) {
	tool := CronDeleteTool{}
	result, err := tool.Execute(context.Background(), json.RawMessage(`{"jobId":"1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Error("expected error for nil scheduler")
	}
}

func TestCronListTool_Execute(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()
	tool := CronListTool{Scheduler: s}

	result, err := tool.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Content, "No scheduled jobs") {
		t.Errorf("expected empty list message, got: %s", result.Content)
	}

	createTool := CronCreateTool{Scheduler: s}
	createTool.Execute(context.Background(), json.RawMessage(`{"cron":"*/5 * * * *","prompt":"check every 5","recurring":true}`))
	// #5743: after 09:00 local this time-only one-shot's target has
	// passed and the next-day rollover needs the explicit ack to create.
	createTool.Execute(context.Background(), json.RawMessage(`{"cron":"0 9 * * *","prompt":"morning report","recurring":false,"tomorrow":true}`))

	result, err = tool.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Content, "cron-1") || !strings.Contains(result.Content, "cron-2") {
		t.Errorf("expected both jobs in list, got: %s", result.Content)
	}
	if !strings.Contains(result.Content, "recurring") || !strings.Contains(result.Content, "one-shot") {
		t.Errorf("expected recurring/one-shot labels, got: %s", result.Content)
	}
}

func TestCronListTool_NilScheduler(t *testing.T) {
	tool := CronListTool{}
	result, err := tool.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Error("expected error for nil scheduler")
	}
}

func TestCronCreateToolDescriptionClarifiesPersistence(t *testing.T) {
	desc := CronCreateTool{}.Description()
	for _, want := range []string{"not persisted", "not persisted"} {
		if !strings.Contains(desc, want) {
			t.Fatalf("cron_create description should mention %q, got %q", want, desc)
		}
	}
	params := string(CronCreateTool{}.Parameters())
	for _, want := range []string{"never persisted", "recurring=false jobs are never persisted"} {
		if !strings.Contains(params, want) {
			t.Fatalf("cron_create schema should mention %q, got %s", want, params)
		}
	}
}

func TestCronUpdateTool_ChangesPrompt(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()

	createTool := CronCreateTool{Scheduler: s}
	createResult, _ := createTool.Execute(context.Background(), json.RawMessage(`{"cron":"*/5 * * * *","prompt":"old prompt"}`))
	var job struct{ ID string }
	json.Unmarshal([]byte(strings.TrimSpace(createResult.Content)), &job)

	updateTool := CronUpdateTool{Scheduler: s}
	result, err := updateTool.Execute(context.Background(), json.RawMessage(`{"jobId":"`+job.ID+`","prompt":"new prompt"}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Content)
	}

	got, ok := s.Get(job.ID)
	if !ok {
		t.Fatal("job should exist after update")
	}
	if got.Prompt != "new prompt" {
		t.Errorf("expected prompt 'new prompt', got %q", got.Prompt)
	}

	if got.CronExpr != "*/5 * * * *" {
		t.Errorf("cron expression should be unchanged, got %q", got.CronExpr)
	}
}

func TestCronUpdateTool_ChangesCronExpr(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()

	createTool := CronCreateTool{Scheduler: s}
	createResult, _ := createTool.Execute(context.Background(), json.RawMessage(`{"cron":"*/5 * * * *","prompt":"test"}`))
	var job struct{ ID string }
	json.Unmarshal([]byte(strings.TrimSpace(createResult.Content)), &job)

	updateTool := CronUpdateTool{Scheduler: s}
	result, _ := updateTool.Execute(context.Background(), json.RawMessage(`{"jobId":"`+job.ID+`","cron":"0 9 * * *"}`))
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Content)
	}

	got, _ := s.Get(job.ID)
	if got.CronExpr != "0 9 * * *" {
		t.Errorf("expected cron '0 9 * * *', got %q", got.CronExpr)
	}
}

func TestCronUpdateTool_NotFound(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()

	updateTool := CronUpdateTool{Scheduler: s}
	result, _ := updateTool.Execute(context.Background(), json.RawMessage(`{"jobId":"nonexistent","prompt":"test"}`))
	if !result.IsError {
		t.Error("expected error for nonexistent job")
	}
}

func TestCronUpdateTool_NoFieldsProvided(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()

	createTool := CronCreateTool{Scheduler: s}
	createTool.Execute(context.Background(), json.RawMessage(`{"cron":"*/5 * * * *","prompt":"test"}`))

	updateTool := CronUpdateTool{Scheduler: s}
	result, _ := updateTool.Execute(context.Background(), json.RawMessage(`{"jobId":"cron-1"}`))
	if !result.IsError {
		t.Error("expected error when no update fields provided")
	}
}

func TestCronUpdateTool_NilScheduler(t *testing.T) {
	tool := CronUpdateTool{}
	result, _ := tool.Execute(context.Background(), json.RawMessage(`{"jobId":"cron-1","prompt":"test"}`))
	if !result.IsError {
		t.Error("expected error for nil scheduler")
	}
}

func TestCronPauseTool_NotFound(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()

	pauseTool := CronPauseTool{Scheduler: s}
	result, _ := pauseTool.Execute(context.Background(), json.RawMessage(`{"jobId":"nonexistent"}`))
	if !result.IsError {
		t.Error("expected error for pausing nonexistent job")
	}
}

func TestCronResumeTool_NotFound(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()

	resumeTool := CronResumeTool{Scheduler: s}
	result, _ := resumeTool.Execute(context.Background(), json.RawMessage(`{"jobId":"nonexistent"}`))
	if !result.IsError {
		t.Error("expected error for resuming nonexistent job")
	}
}

func TestCronPauseTool_NilScheduler(t *testing.T) {
	tool := CronPauseTool{}
	result, _ := tool.Execute(context.Background(), json.RawMessage(`{"jobId":"cron-1"}`))
	if !result.IsError {
		t.Error("expected error for nil scheduler")
	}
}

func TestCronResumeTool_NilScheduler(t *testing.T) {
	tool := CronResumeTool{}
	result, _ := tool.Execute(context.Background(), json.RawMessage(`{"jobId":"cron-1"}`))
	if !result.IsError {
		t.Error("expected error for nil scheduler")
	}
}

func TestCronGetTool_ShowsFullPrompt(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()

	createTool := CronCreateTool{Scheduler: s}
	createResult, _ := createTool.Execute(context.Background(), json.RawMessage(`{"cron":"*/5 * * * *","prompt":"short prompt here","recurring":true}`))
	var job struct{ ID string }
	json.Unmarshal([]byte(strings.TrimSpace(createResult.Content)), &job)

	getTool := CronGetTool{Scheduler: s}
	result, _ := getTool.Execute(context.Background(), json.RawMessage(`{"jobId":"`+job.ID+`"}`))
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Content)
	}

	if !strings.Contains(result.Content, "short prompt here") {
		t.Errorf("result should contain full prompt, got: %s", result.Content)
	}

	for _, want := range []string{"State:", "Type:", "Cron expr:", "*/5 * * * *", "Next fire:"} {
		if !strings.Contains(result.Content, want) {
			t.Errorf("result should contain %q, got: %s", want, result.Content)
		}
	}
}

func TestCronGetTool_NotFound(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()

	getTool := CronGetTool{Scheduler: s}
	result, _ := getTool.Execute(context.Background(), json.RawMessage(`{"jobId":"nonexistent"}`))
	if !result.IsError {
		t.Error("expected error for nonexistent job")
	}
}

func TestCronGetTool_NilScheduler(t *testing.T) {
	tool := CronGetTool{}
	result, _ := tool.Execute(context.Background(), json.RawMessage(`{"jobId":"cron-1"}`))
	if !result.IsError {
		t.Error("expected error for nil scheduler")
	}
}

// #5356: the tool-layer far guard and the scheduler-layer horizon guard
// cooperate - far=false is rejected with the educational message, far=true
// routes through CreateAcknowledgedFar (no double rejection) and surfaces
// the WARNING suffix in the result.
func TestCronCreateTool_FarHorizonAckDualLayer(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	tool := CronCreateTool{Scheduler: s}

	// Day-of-month wildcard: the #5594 past-date gate scopes single
	// specified dates; these fixtures exercise the far horizon layers, so
	// the month-explicit/wildcard-day form keeps the ~5-month distance
	// deterministic without a specified date to go stale.
	target := time.Now().AddDate(0, 5, 0)
	expr := fmt.Sprintf("0 9 * %d *", int(target.Month()))

	rejectIn := fmt.Sprintf(`{"cron":%q,"prompt":"far reminder","one_shot":true,"description":"t"}`, expr)
	res, err := tool.Execute(context.Background(), json.RawMessage(rejectIn))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content, "one-shot cron rejected") {
		t.Fatalf("unacknowledged far one-shot must be rejected with the educational message, got: %+v", res.Content)
	}

	ackIn := fmt.Sprintf(`{"cron":%q,"prompt":"far reminder","one_shot":true,"far":true,"description":"t"}`, expr)
	res2, err := tool.Execute(context.Background(), json.RawMessage(ackIn))
	if err != nil {
		t.Fatal(err)
	}
	if res2.IsError {
		t.Fatalf("far-acknowledged one-shot must pass both layers, got: %v", res2.Content)
	}
	if !strings.Contains(res2.Content, "WARNING: far-future one-shot accepted") {
		t.Fatal("acknowledged creation must surface the WARNING suffix")
	}
}

// #5359: schema/execute param consistency - the canonical param is "far";
// the legacy far_horizon_ack payload must still acknowledge (not be a
// documented no-op), and the schema must not advertise a second name.
func TestCronCreateTool_FarParamContract(t *testing.T) {
	desc := CronCreateTool{}.Description()
	if strings.Contains(desc, "far_horizon_ack") {
		t.Fatal("schema must advertise only the canonical \"far\" param")
	}
	s := cron.NewScheduler(nil, "")
	tool := CronCreateTool{Scheduler: s}

	// Wildcard day per #5594 scoping (see FarHorizonAckDualLayer note).
	target := time.Now().AddDate(0, 5, 0)
	expr := fmt.Sprintf("0 9 * %d *", int(target.Month()))

	// legacy alias payload alone must pass both layers
	in := fmt.Sprintf(`{"cron":%q,"prompt":"r","one_shot":true,"far_horizon_ack":true,"description":"t"}`, expr)
	res, err := tool.Execute(context.Background(), json.RawMessage(in))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("legacy far_horizon_ack payload must acknowledge, got: %v", res.Content)
	}
}

func TestCronPauseResumeTool(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()

	createTool := CronCreateTool{Scheduler: s}
	createTool.Execute(context.Background(), json.RawMessage(`{"cron":"*/5 * * * *","prompt":"test","recurring":true}`))
	jobID := firstJobID(t, s)

	pauseTool := CronPauseTool{Scheduler: s}
	result, _ := pauseTool.Execute(context.Background(), json.RawMessage(`{"jobId":"`+jobID+`"}`))
	if result.IsError {
		t.Fatalf("pause failed: %s", result.Content)
	}

	got, _ := s.Get(jobID)
	if !got.Paused {
		t.Error("expected Paused=true after pause")
	}

	resumeTool := CronResumeTool{Scheduler: s}
	result, _ = resumeTool.Execute(context.Background(), json.RawMessage(`{"jobId":"`+jobID+`"}`))
	if result.IsError {
		t.Fatalf("resume failed: %s", result.Content)
	}

	got, _ = s.Get(jobID)
	if got.Paused {
		t.Error("expected Paused=false after resume")
	}
}

func TestCronPauseResume_Idempotent(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()

	createTool := CronCreateTool{Scheduler: s}
	createTool.Execute(context.Background(), json.RawMessage(`{"cron":"*/5 * * * *","prompt":"test","recurring":true}`))
	jobID := firstJobID(t, s)

	pauseTool := CronPauseTool{Scheduler: s}
	pauseTool.Execute(context.Background(), json.RawMessage(`{"jobId":"`+jobID+`"}`))
	result, _ := pauseTool.Execute(context.Background(), json.RawMessage(`{"jobId":"`+jobID+`"}`))
	if result.IsError {
		t.Error("double pause should not error")
	}

	resumeTool := CronResumeTool{Scheduler: s}
	resumeTool.Execute(context.Background(), json.RawMessage(`{"jobId":"`+jobID+`"}`))
	result, _ = resumeTool.Execute(context.Background(), json.RawMessage(`{"jobId":"`+jobID+`"}`))
	if result.IsError {
		t.Error("double resume should not error")
	}
}

func TestCronGetTool_ShowsPausedState(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()

	createTool := CronCreateTool{Scheduler: s}
	createTool.Execute(context.Background(), json.RawMessage(`{"cron":"*/5 * * * *","prompt":"test","recurring":true}`))
	jobID := firstJobID(t, s)

	pauseTool := CronPauseTool{Scheduler: s}
	pauseTool.Execute(context.Background(), json.RawMessage(`{"jobId":"`+jobID+`"}`))

	getTool := CronGetTool{Scheduler: s}
	result, _ := getTool.Execute(context.Background(), json.RawMessage(`{"jobId":"`+jobID+`"}`))
	if !strings.Contains(result.Content, "paused") {
		t.Errorf("result should show 'paused' state, got: %s", result.Content)
	}
}

func firstJobID(t *testing.T, s *cron.Scheduler) string {
	t.Helper()
	jobs := s.List()
	if len(jobs) == 0 {
		t.Fatal("no jobs created")
	}
	return jobs[0].ID
}

func TestCronUpdateTool_InvalidCronExpr(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()

	createTool := CronCreateTool{Scheduler: s}
	createTool.Execute(context.Background(), json.RawMessage(`{"cron":"*/5 * * * *","prompt":"test"}`))
	jobID := firstJobID(t, s)

	updateTool := CronUpdateTool{Scheduler: s}
	result, _ := updateTool.Execute(context.Background(), json.RawMessage(`{"jobId":"`+jobID+`","cron":"invalid expr"}`))
	if !result.IsError {
		t.Error("expected error for invalid cron expression")
	}

	got, _ := s.Get(jobID)
	if got.CronExpr != "*/5 * * * *" {
		t.Errorf("cron expression should be unchanged after failed update, got %q", got.CronExpr)
	}
}

func TestCronCreateTool_DefaultRecurring(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()
	tool := CronCreateTool{Scheduler: s}

	result, err := tool.Execute(context.Background(), json.RawMessage(`{"cron":"*/5 * * * *","prompt":"test"}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Content)
	}

	jobs := s.List()
	if len(jobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(jobs))
	}
	if !jobs[0].Recurring {
		t.Error("expected default recurring=true")
	}
}

func TestCronDeleteTool_Execute(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()
	tool := CronDeleteTool{Scheduler: s}

	createTool := CronCreateTool{Scheduler: s}
	result, _ := createTool.Execute(context.Background(), json.RawMessage(`{"cron":"*/5 * * * *","prompt":"test"}`))

	var job struct{ ID string }
	json.Unmarshal([]byte(strings.TrimSpace(result.Content)), &job)

	delResult, err := tool.Execute(context.Background(), json.RawMessage(`{"jobId":"`+job.ID+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	if delResult.IsError {
		t.Fatalf("unexpected error: %s", delResult.Content)
	}
	if !strings.Contains(delResult.Content, "deleted") {
		t.Errorf("expected 'deleted' in result, got: %s", delResult.Content)
	}

	if len(s.List()) != 0 {
		t.Error("job should be deleted")
	}
}

func TestCronCreateTool_ExecuteFiresOneShot(t *testing.T) {
	var fired []string
	s := cron.NewScheduler(func(prompt string, _ bool) { fired = append(fired, prompt) }, "")
	defer s.Shutdown()
	tool := CronCreateTool{Scheduler: s}

	result, err := tool.Execute(context.Background(), json.RawMessage(`{
		"cron": "*/5 * * * *",
		"prompt": "hello from cron",
		"recurring": true
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Content)
	}

	jobs := s.List()
	if len(jobs) != 1 {
		t.Errorf("expected 1 job, got %d", len(jobs))
	}
	if !jobs[0].Recurring {
		t.Error("expected recurring=true")
	}

	if jobs[0].NextFire.IsZero() {
		t.Error("expected NextFire to be set")
	}
}

func TestParseCronDelay(t *testing.T) {
	cases := []struct {
		name         string
		after        string
		afterSeconds *int
		want         time.Duration
		wantErr      bool
	}{
		{name: "no delay", want: 0},
		{name: "after minutes", after: "3m", want: 3 * time.Minute},
		{name: "after seconds", after: "90s", want: 90 * time.Second},
		{name: "after hours", after: "1h", want: time.Hour},
		{name: "after with surrounding spaces", after: " 1h ", want: time.Hour},
		{name: "after_seconds", afterSeconds: intPtr(90), want: 90 * time.Second},
		{name: "exactly 90 days", after: "2160h", want: maxCronDelay},
		{name: "after and after_seconds conflict", after: "3m", afterSeconds: intPtr(90), wantErr: true},
		{name: "invalid duration", after: "soon", wantErr: true},
		{name: "bare number has no unit", after: "3", wantErr: true},
		{name: "zero duration", after: "0s", wantErr: true},
		{name: "negative duration", after: "-1m", wantErr: true},
		{name: "zero seconds", afterSeconds: intPtr(0), wantErr: true},
		{name: "negative seconds", afterSeconds: intPtr(-5), wantErr: true},
		{name: "over 90 days", after: "2161h", wantErr: true},
		{name: "over 90 days in seconds", afterSeconds: intPtr(int(maxCronDelay/time.Second) + 1), wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseCronDelay(tc.after, tc.afterSeconds)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseCronDelay(%q, %v) = %v, want an error", tc.after, tc.afterSeconds, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseCronDelay(%q, %v) error = %v", tc.after, tc.afterSeconds, err)
			}
			if got != tc.want {
				t.Fatalf("parseCronDelay(%q, %v) = %v, want %v", tc.after, tc.afterSeconds, got, tc.want)
			}
		})
	}
}

// TestParseCronDelayAfterSecondsOverflowGuard pins the pre-multiplication
// bound: a huge after_seconds must be rejected as >90 days, not allowed to
// overflow time.Duration into a small positive delay.
func TestParseCronDelayAfterSecondsOverflowGuard(t *testing.T) {
	if strconv.IntSize < 64 {
		t.Skip("after_seconds cannot overflow time.Duration on 32-bit int")
	}
	// (2^63 / 1s) * 2 + 2 = 18446744074s; multiplying by time.Second wraps
	// to a positive ~290ms duration without the guard.
	secs := int((uint64(1)<<63)/uint64(time.Second)*2 + 2)
	d, err := parseCronDelay("", &secs)
	if err == nil {
		t.Fatalf("parseCronDelay(after_seconds=%d) = %v, want a 90-day-limit error", secs, d)
	}
	if !strings.Contains(err.Error(), "90-day limit") {
		t.Fatalf("error = %q, want it to mention the 90-day limit", err)
	}
}
