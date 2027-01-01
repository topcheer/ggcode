// rejected regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/cron"
	"github.com/topcheer/ggcode/internal/subagent"
)

// ---- from zz_issue1698_test.go ----

func TestIssue1698Case1_OversizedImageRangeRefused(t *testing.T) {
	dir := t.TempDir()

	p := filepath.Join(dir, "big.png")
	big := make([]byte, maxFileSize+1)
	for i := range big {
		big[i] = 'x'
	}
	if err := os.WriteFile(p, big, 0o644); err != nil {
		t.Fatal(err)
	}
	rt := ReadFile{}
	res, err := rt.Execute(context.Background(), mustJSON1698(t, map[string]any{"path": p, "offset": 1, "limit": 50}))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatal("oversized image range read must be refused, not streamed as text")
	}
	if !strings.Contains(res.Content, "image") {
		t.Fatalf("refusal must name the mime reason, got %q", res.Content)
	}
}

func TestIssue1698Case4_EmptyReasonRejected(t *testing.T) {
	rt := &RestartTool{Requester: &fakeRestartRequester{}}
	raw, _ := json.Marshal(map[string]any{"reason": "   ", "debug": false})
	res, err := rt.Execute(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatal("blank reason must be rejected (schema says REQUIRED)")
	}
	if fr, ok := rt.Requester.(*fakeRestartRequester); ok && fr.called {
		t.Fatal("requester must NOT fire on blank reason")
	}
}

func TestIssue1698Case5_RecipeLineNotTarget(t *testing.T) {
	mk := "install:\n\tbuild:\n\techo done\n"
	if hasPrecommitMakeTarget(mk, "build") {
		t.Fatal("recipe line \\tbuild: must not count as a build target")
	}
	if !hasPrecommitMakeTarget(mk, "install") {
		t.Fatal("real target must still be found")
	}
}

func mustJSON1698(t *testing.T, m map[string]any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// ---- from zz_issue2794_test.go ----

func completeInput(teamID, taskID string) []byte {
	b, _ := json.Marshal(map[string]string{
		"team_id": teamID,
		"task_id": taskID,
	})
	return b
}

func TestIssue2794PendingCompleteAllowedPer1705(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("t2794-pending", "leader")

	createTool := SwarmTaskCreateTool{Manager: mgr}
	createResult, _ := createTool.Execute(context.Background(), mustJSON2794(t, map[string]interface{}{
		"team_id": team.ID,
		"subject": "never claimed",
	}))
	var created struct {
		ID string `json:"id"`
	}
	json.Unmarshal([]byte(createResult.Content), &created)

	tool := SwarmTaskCompleteTool{Manager: mgr}
	result, err := tool.Execute(context.Background(), completeInput(team.ID, created.ID))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsError {
		t.Fatalf("first complete of a pending task must succeed per #1705 semantics, got: %s", result.Content)
	}

	second, _ := tool.Execute(context.Background(), completeInput(team.ID, created.ID))
	if !second.IsError {
		t.Fatalf("second complete must be rejected, got success: %s", second.Content)
	}
}

func TestIssue2794DoubleCompleteRejected(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("t2794-double", "leader")

	createTool := SwarmTaskCreateTool{Manager: mgr}
	createResult, _ := createTool.Execute(context.Background(), mustJSON2794(t, map[string]interface{}{
		"team_id": team.ID,
		"subject": "double fire",
	}))
	var created struct {
		ID string `json:"id"`
	}
	json.Unmarshal([]byte(createResult.Content), &created)

	claimTool := SwarmTaskClaimTool{Manager: mgr}
	claimTool.Execute(context.Background(), mustJSON2794(t, map[string]string{
		"team_id": team.ID,
		"task_id": created.ID,
		"owner":   "tm-2794",
	}))

	tool := SwarmTaskCompleteTool{Manager: mgr}
	first, err := tool.Execute(context.Background(), completeInput(team.ID, created.ID))
	if err != nil || first.IsError {
		t.Fatalf("first complete should succeed, err=%v content=%s", err, first.Content)
	}
	second, err := tool.Execute(context.Background(), completeInput(team.ID, created.ID))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !second.IsError {
		t.Fatalf("second complete must be rejected, got success: %s", second.Content)
	}
	if !strings.Contains(second.Content, "already approved") {
		t.Fatalf("second complete should hit the already-accepted guard, got: %s", second.Content)
	}
}

func mustJSON2794(t *testing.T, v interface{}) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

// ---- from zz_issue4708_test.go ----

func TestIssue4708RelinkInsideClosedIntervalRejected(t *testing.T) {
	tool := kgSetup(t)
	kgMustOK(t, tool, `{"action":"link","id":"a","to":"b","type":"depends-on"}`)

	store, err := tool.load()
	if err != nil {
		t.Fatal(err)
	}
	started := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	closed := time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)
	store.Edges[0].ValidFrom = &started
	store.Edges[0].ValidUntil = &closed
	if err := tool.save(store); err != nil {
		t.Fatal(err)
	}

	r := kgMustOK(t, tool, `{"action":"link","id":"a","to":"b","type":"depends-on","valid_from":"2024-12-15T00:00:00Z"}`)
	if !strings.Contains(r.Content, "overlaps") {
		t.Fatalf("re-assertion inside the closed interval must be rejected as overlap, got: %s", r.Content)
	}

	store2, _ := tool.load()
	n := 0
	for _, e := range store2.Edges {
		if e.From == "a" && e.To == "b" && e.Type == "depends-on" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("edge count after rejected overlap = %d, want 1 (no parallel append)", n)
	}

	r = kgMustOK(t, tool, `{"action":"link","id":"a","to":"b","type":"depends-on","valid_from":"2025-09-01T00:00:00Z"}`)
	if !strings.Contains(r.Content, "Re-validated") {
		t.Fatalf("re-assertion after the interval closed must succeed as re-validation, got: %s", r.Content)
	}
}

func TestIssue4708TraceShowsBothRelationsBetweenSamePair(t *testing.T) {
	tool := kgSetup(t)
	kgMustOK(t, tool, `{"action":"link","id":"a","to":"b","type":"depends-on"}`)
	kgMustOK(t, tool, `{"action":"link","id":"a","to":"b","type":"relates-to"}`)

	r := kgMustOK(t, tool, `{"action":"trace","id":"a"}`)
	hasDepends := strings.Contains(r.Content, "--[depends-on]-->")
	hasRelates := strings.Contains(r.Content, "--[relates-to]-->")
	if !hasDepends || !hasRelates {
		t.Fatalf("trace must show BOTH relation types between the same pair, got: %s", r.Content)
	}
}

// ---- from zz_issue5594_test.go ----

// #5594: a one-shot cron_create whose explicitly specified date/time is in
// the past (stale prompt date - e.g. the system prompt embedded yesterday's
// date) must be rejected outright. cron.NextTime rolls the schedule ~1 year
// forward (364 days out in the OBS evidence), and far=true must NOT bypass
// the rejection (DoD 2: rejection takes precedence over the far exemption).
// Wildcard-day far-future one-shots (no single specified date) remain
// creatable with far=true (DoD 3), and the rejection copy guides toward
// recomputation or a recurring expression (DoD 4).

// DoD 4 guidance

func TestIssue5594EarlierTodayRejected(t *testing.T) {
	s := cron.NewScheduler(func(string, bool) {}, "")
	defer s.Shutdown()
	tool := CronCreateTool{Scheduler: s}

	// Today at 00:00 is always in the past (the current instant is at or
	// after midnight), pinning the "including today's already-passed
	// time-of-day" clause of DoD 1 regardless of wall-clock run time.
	now := time.Now()
	expr := fmt.Sprintf("0 0 %d %d *", now.Day(), int(now.Month()))
	// DoD 3 pin: a wildcard-day far-future one-shot (no single specified
	// date to go stale) keeps the #5353 far=true acknowledgement path.
	result, err := tool.Execute(context.Background(), json.RawMessage(fmt.Sprintf(
		`{"cron": %q, "prompt": "earlier today", "one_shot": true}`, expr)))
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatalf("today-at-midnight one-shot must be rejected as past, got success: %s", result.Content)
	}
	if !strings.Contains(result.Content, "in the past") {
		t.Errorf("rejection should mention the past date, got: %s", result.Content)
	}
}

// A specified moment still ahead (now+1h, same day when it does not
// cross midnight; tomorrow otherwise) is legitimate and must create.

// explicitDateExpr mints a 5-field cron with an explicit single day+month
// (the #5594 scope) at 09:05 local, offset by daysAgo days from now. Only a
// same-year date names a past date: in the first days of January the fixture
// falls into the previous year and the rejection correctly reads it as this
// year's upcoming date - see skipIfPastDateCrossesYear.
func explicitDateExpr(daysAgo int) string {
	target := time.Now().AddDate(0, 0, -daysAgo)
	return fmt.Sprintf("5 9 %d %d *", target.Day(), int(target.Month()))
}

// skipIfPastDateCrossesYear skips the end-to-end past-date tests on the first
// three days of the year: explicitDateExpr(3) then names a date of the
// previous year, which oneShotPastDateRejection (correctly) reads as this
// year's upcoming fire - with day+month alone there is no same-year past
// date to express yet. The pinned TestIssue5594StaleDateBeyondHorizonStillRejected
// covers the verdict itself on every day of the year.
func skipIfPastDateCrossesYear(t *testing.T) {
	t.Helper()
	now := time.Now()
	if now.AddDate(0, 0, -3).Year() != now.Year() {
		t.Skipf("past-date fixture %q lies in the previous year on %s; no same-year past date exists yet",
			explicitDateExpr(3), now.Format("2006-01-02"))
	}
}

func TestIssue5594PastDateOneShotRejected(t *testing.T) {
	skipIfPastDateCrossesYear(t)
	s := cron.NewScheduler(func(string, bool) {}, "")
	defer s.Shutdown()
	tool := CronCreateTool{Scheduler: s}

	result, err := tool.Execute(context.Background(), json.RawMessage(fmt.Sprintf(
		`{"cron": %q, "prompt": "stale follow-up", "one_shot": true}`, explicitDateExpr(3))))
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatalf("past-date one-shot must be rejected, got success: %s", result.Content)
	}
	for _, want := range []string{
		"in the past",
		"silently roll the fire ~1 year forward",
		"recurring expression",
	} {
		if !strings.Contains(result.Content, want) {
			t.Errorf("rejection should mention %q, got: %s", want, result.Content)
		}
	}
	if jobs := s.List(); len(jobs) != 0 {
		t.Errorf("rejected one-shot must not be created, found %d job(s)", len(jobs))
	}
}

func TestIssue5594FarFlagDoesNotBypassPastDate(t *testing.T) {
	skipIfPastDateCrossesYear(t)
	s := cron.NewScheduler(func(string, bool) {}, "")
	defer s.Shutdown()
	tool := CronCreateTool{Scheduler: s}

	result, err := tool.Execute(context.Background(), json.RawMessage(fmt.Sprintf(
		`{"cron": %q, "prompt": "stale follow-up", "one_shot": true, "far": true}`, explicitDateExpr(3))))
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatalf("far=true must NOT bypass a past-date rejection, got success: %s", result.Content)
	}
	if !strings.Contains(result.Content, "far=true does not bypass a past-date rejection") {
		t.Errorf("rejection should state the far bypass is closed, got: %s", result.Content)
	}
	if jobs := s.List(); len(jobs) != 0 {
		t.Errorf("rejected one-shot must not be created, found %d job(s)", len(jobs))
	}
}

func TestIssue5594TodayLaterTimeCreatable(t *testing.T) {
	s := cron.NewScheduler(func(string, bool) {}, "")
	defer s.Shutdown()
	tool := CronCreateTool{Scheduler: s}

	target := time.Now().Add(1 * time.Hour)
	expr := fmt.Sprintf("%d %d %d %d *", target.Minute(), target.Hour(), target.Day(), int(target.Month()))
	result, err := tool.Execute(context.Background(), json.RawMessage(fmt.Sprintf(
		`{"cron": %q, "prompt": "soon follow-up", "one_shot": true}`, expr)))
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("future-specified one-shot must be creatable, got rejection: %s", result.Content)
	}
	if jobs := s.List(); len(jobs) != 1 {
		t.Fatalf("expected 1 created job, got %d", len(jobs))
	}
}

func TestIssue5594FarFutureWildcardDayStillLegal(t *testing.T) {
	s := cron.NewScheduler(func(string, bool) {}, "")
	defer s.Shutdown()
	tool := CronCreateTool{Scheduler: s}

	result, err := tool.Execute(context.Background(), json.RawMessage(fmt.Sprintf(
		`{"cron": %q, "prompt": "far follow-up", "one_shot": true, "far": true}`, farMonthExpr())))
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("far=true wildcard-day one-shot must stay legal, got rejection: %s", result.Content)
	}
	if !strings.Contains(result.Content, "WARNING: far-future one-shot accepted via far=true") {
		t.Errorf("far=true success should carry the loud warning, got: %s", result.Content)
	}
	if jobs := s.List(); len(jobs) != 1 {
		t.Fatalf("expected 1 job with far=true, got %d", len(jobs))
	}
}

func TestIssue5594DayOnlyExplicitNotPastChecked(t *testing.T) {
	s := cron.NewScheduler(func(string, bool) {}, "")
	defer s.Shutdown()
	tool := CronCreateTool{Scheduler: s}

	result, err := tool.Execute(context.Background(), json.RawMessage(
		`{"cron": "5 9 13 * *", "prompt": "monthly 13th", "one_shot": true}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("day-only explicit one-shot must not trip the past-date gate, got: %s", result.Content)
	}
	if jobs := s.List(); len(jobs) != 1 {
		t.Fatalf("expected 1 created job, got %d", len(jobs))
	}
}

// ---- from zz_issue5594_year_rollover_test.go ----

// 2026-12-01: the #5594 past-date check evaluated explicit day+month only in
// the current year, so "0 0 1 1 *" (Jan 1) written on Dec 1 - a fire 31 days
// out - was rejected as "334 days ago". That broke main CI and the #5673
// regression test on the first of December. A next-year fire within the
// far-future horizon is a legitimate upcoming fire, not a stale date.
func TestIssue5594NextYearDateWithinHorizonIsNotPast(t *testing.T) {
	// Pin "now" to Dec 1 so the test does not itself depend on the wall clock.
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.Local)
	if msg, past := oneShotPastDateRejection("0 0 1 1 *", now); past {
		t.Fatalf("Jan 1 from Dec 1 fires in 31 days - must not be rejected, got: %s", msg)
	}
	// Realistic shape of the #5673 test (next month's day 1): same verdict.
	if msg, past := oneShotPastDateRejection(fmt.Sprintf("0 0 1 %d *", int(now.AddDate(0, 1, 0).Month())), now); past {
		t.Fatalf("next-month expression must not be rejected: %s", msg)
	}
}

func TestIssue5594StaleDateBeyondHorizonStillRejected(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.Local)
	// Feb 1 written on Dec 1: this year's Feb 1 is long past and next year's
	// is ~62 days out - within the horizon, so still legal ...
	if msg, past := oneShotPastDateRejection("0 0 1 2 *", now); past {
		t.Fatalf("Feb 1 from Dec 1 fires in ~62 days - must not be rejected, got: %s", msg)
	}
	// ... but a date whose next occurrence is beyond the horizon is the
	// ~1-year silent roll the check exists for.
	late := time.Date(2026, 12, 1, 10, 0, 0, 0, time.Local)
	if msg, past := oneShotPastDateRejection("0 0 1 11 *", late); !past {
		t.Fatal("Nov 1 written on Dec 1 rolls ~11 months forward - must be rejected as a stale date")
	} else if msg == "" {
		t.Fatal("rejection must carry a message")
	}
	// Earlier today is still rejected unconditionally (next-year fire ~365 days).
	if msg, past := oneShotPastDateRejection("0 9 1 12 *", late); !past || msg == "" {
		t.Fatalf("09:00 on Dec 1 written at 10:00 must be rejected as earlier today, got past=%v msg=%q", past, msg)
	}
}

// End-to-end through the tool: the #5673 shape creates fine on Dec 1.
func TestIssue5594CronCreateNextMonthOneShotSucceeds(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()
	next := time.Now().AddDate(0, 1, 0)
	expr := fmt.Sprintf("0 0 1 %d *", int(next.Month()))
	res, err := CronCreateTool{Scheduler: s}.Execute(context.Background(),
		json.RawMessage(fmt.Sprintf(`{"cron":%q,"prompt":"x","recurring":false}`, expr)))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("create failed: %s", res.Content)
	}
}

// ---- from zz_issue5737_test.go ----

func issue5737Spawn(t *testing.T) SpawnAgentTool {
	t.Helper()
	mgr := subagent.NewManager(config.SubAgentConfig{MaxConcurrent: 2, Timeout: 5 * time.Second})
	t.Cleanup(mgr.Shutdown)
	return SpawnAgentTool{Manager: mgr, Provider: nil}
}

func issue5737Execute(t *testing.T, s SpawnAgentTool, payload map[string]interface{}) string {
	t.Helper()
	input, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.Execute(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	return result.Content
}

func TestIssue5737SpawnModeResearchAccepted(t *testing.T) {
	s := issue5737Spawn(t)
	content := issue5737Execute(t, s, map[string]interface{}{
		"task": "study the emitter call graph",
		"mode": "research",
	})
	if !strings.Contains(content, "Sub-agent spawned") {
		t.Fatalf("expected spawn message: %s", content)
	}
	if !strings.Contains(content, "research calibration") {
		t.Fatalf("research mode must disclose the calibration in the spawn result: %s", content)
	}
	warnAt, tripAt := subagent.ResearchRereadLimits()
	if !strings.Contains(content, strconv.Itoa(warnAt)+" same-file reads") || !strings.Contains(content, strconv.Itoa(tripAt)) {
		t.Fatalf("disclosure must carry warn/trip thresholds: %s", content)
	}
}

func TestIssue5737SpawnModeInvalidRejected(t *testing.T) {
	s := issue5737Spawn(t)
	content := issue5737Execute(t, s, map[string]interface{}{
		"task": "task",
		"mode": "banana",
	})
	if !strings.Contains(content, "invalid mode") || !strings.Contains(content, "research") {
		t.Fatalf("invalid mode must be rejected with the valid values: %s", content)
	}
}

func TestIssue5737SpawnExploreTypeImpliesResearch(t *testing.T) {
	s := issue5737Spawn(t)
	content := issue5737Execute(t, s, map[string]interface{}{
		"task":          "explore task",
		"subagent_type": "Explore",
	})
	if !strings.Contains(content, "research calibration") {
		t.Fatalf("Explore type must imply the research calibration: %s", content)
	}
}

func TestIssue5737SpawnModeDefaultKeepsStrict(t *testing.T) {
	s := issue5737Spawn(t)
	content := issue5737Execute(t, s, map[string]interface{}{
		"task": "edit task",
		"mode": "default",
	})
	if !strings.Contains(content, "Sub-agent spawned") {
		t.Fatalf("expected spawn message: %s", content)
	}
	if strings.Contains(content, "research calibration") {
		t.Fatalf("explicit default must keep the strict breaker silently: %s", content)
	}
}

func TestIssue5737SpawnParametersDocumentMode(t *testing.T) {
	params := string(SpawnAgentTool{}.Parameters())
	if !strings.Contains(params, "\"mode\"") {
		t.Fatalf("spawn_agent parameters must document the mode option: %s", params)
	}
	if !strings.Contains(params, "research") || !strings.Contains(params, "reread") {
		t.Fatalf("mode description must explain the reread calibration: %s", params)
	}
}

// ---- from zz_issue5743_test.go ----

// #5743: cron_create one_shot scheduled for "later today" whose target
// time had already passed silently fired +24h (next calendar day): the
// far=true guard only covered >90d horizons, and the create result never
// echoed the computed next fire, so the day-long deferral was invisible at
// build time (techwriter R4-5: two evening builds at 22:40/22:52 intended
// for the same evening, each silently deferred to the next day, withdrawn
// and rebuilt twice).
//
// Fix contract:
//  1. every one-shot create result echoes "next fire: <local time>
//     (<delta> from now)" so schedule mismatches surface at build time;
//  2. a same-day overshoot (time-only expression, today's candidates all
//     passed, next match = tomorrow) is rejected unless "tomorrow": true,
//     mirroring the far= acknowledgement pattern; the accepted create
//     carries a loud WARNING, and far=true does not acknowledge it.
//
// "0 0 * * *" is the deterministic wall-clock-safe overshoot fixture:
// today 00:00 has already passed at any run time, so its next fire is
// always tomorrow 00:00 (the current minute is excluded, matching
// cron.NextTime's search start).

// ack guidance

func TestIssue5743RejectionSurfacesNextFireDelta(t *testing.T) {
	s := cron.NewScheduler(func(string, bool) {}, "")
	defer s.Shutdown()
	tool := CronCreateTool{Scheduler: s}

	// Ask 1 applies at reject time too: the rejection states tomorrow's
	// concrete fire time and the delta from now, so the caller sees the
	// exact deferral being declined.
	result, err := tool.Execute(context.Background(), json.RawMessage(
		`{"cron": "0 0 * * *", "prompt": "tonight follow-up", "one_shot": true}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatalf("expected rejection, got success: %s", result.Content)
	}
	// Ask 1: the next-fire echo must state tomorrow's date at the target
	// time so the accepted deferral stays visible.
	tomorrow := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	if !strings.Contains(result.Content, tomorrow) {
		t.Errorf("rejection should state tomorrow's fire date %s, got: %s", tomorrow, result.Content)
	}
	if !strings.Contains(result.Content, "from now") {
		t.Errorf("rejection should state the delta from now, got: %s", result.Content)
	}
}

// A +24h rollover is never a far-horizon question; far=true must not
// double as its acknowledgement (same precedence rule as #5594).

func TestIssue5743DayRolloverDetector(t *testing.T) {

	now := time.Date(2026, 11, 17, 22, 52, 10, 0, time.Local)
	evening := time.Date(2026, 11, 17, 21, 5, 0, 0, time.Local)
	cases := []struct {
		name   string
		expr   string
		now    time.Time
		rolled bool
		target string // today's latest passed slot (15:04), when rolled
		next   string // computed next fire (2006-01-02 15:04), when rolled
	}{
		{"same-evening target just passed", "40 22 * * *", now, true, "22:40", "2026-11-18 22:40"},
		{"midnight target always passed", "0 0 * * *", now, true, "00:00", "2026-11-18 00:00"},
		{"current-minute target counts as passed", "52 22 * * *", now, true, "22:52", "2026-11-18 22:52"},
		{"later-today slot still reachable", "53 22 * * *", now, false, "", ""},
		{"tonight slot still reachable", "30 23 * * *", now, false, "", ""},
		{"stepped minute always has a near match", "*/5 * * * *", now, false, "", ""},
		{"wildcard hour always has a near match", "5 * * * *", now, false, "", ""},
		{"weekday-restricted out of scope", "40 22 * * 1", now, false, "", ""},
		{"dated form is #5594 scope", "40 22 17 11 *", now, false, "", ""},
		{"stepped day-of-month out of scope", "40 22 */2 * *", now, false, "", ""},
		{"range exhaustion rolls to first slot", "0,30 8-20 * * *", evening, true, "20:30", "2026-11-18 08:00"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target, next, rolled := oneShotDayRollover(tc.expr, tc.now)
			if rolled != tc.rolled {
				t.Fatalf("rolled=%v, want %v", rolled, tc.rolled)
			}
			if !rolled {
				return
			}
			if got := target.Format("15:04"); got != tc.target {
				t.Errorf("target = %s, want %s", got, tc.target)
			}
			if got := next.Format("2006-01-02 15:04"); got != tc.next {
				t.Errorf("next = %s, want %s", got, tc.next)
			}
		})
	}
}

func TestIssue5743DetectorAgreesWithNextTime(t *testing.T) {

	// Boundary equivalence: for explicit-minute+hour time-only forms the
	// detector's computed next fire must equal cron.NextTime's answer, and
	// a not-rolled verdict must mean NextTime still resolves to today.
	// The R4-5 incident shape: built 22:52 for 22:40 "same evening".
	now := time.Date(2026, 11, 17, 22, 52, 10, 0, time.Local)
	for _, expr := range []string{"40 22 * * *", "0 0 * * *", "53 22 * * *", "30 23 * * *", "0,30 8-20 * * *"} {
		_, next, rolled := oneShotDayRollover(expr, now)
		nt, err := cron.NextTime(expr, now)
		if err != nil {
			t.Fatalf("%s: NextTime: %v", expr, err)
		}
		if rolled && !nt.Equal(next) {
			t.Errorf("%s: detector next %s != NextTime %s", expr, next, nt)
		}
		if !rolled && nt.Day() != now.Day() {
			t.Errorf("%s: detector not rolled but NextTime day=%d (now day=%d)", expr, nt.Day(), now.Day())
		}
		if rolled != (nt.Day() != now.Day()) {
			t.Errorf("%s: rolled=%v but NextTime day=%d (now day=%d)", expr, rolled, nt.Day(), now.Day())
		}
	}
}

func TestIssue5743OneShotResultEchoesNextFire(t *testing.T) {
	s := cron.NewScheduler(func(string, bool) {}, "")
	defer s.Shutdown()
	tool := CronCreateTool{Scheduler: s}

	// Quiet path: a near-term one-shot (stepped minute, always a match
	// within minutes) must echo the computed next fire without any
	// rollover warning.
	result, err := tool.Execute(context.Background(), json.RawMessage(
		`{"cron": "*/5 * * * *", "prompt": "near follow-up", "one_shot": true}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("near-term one-shot must not be rejected, got: %s", result.Content)
	}
	if !strings.Contains(result.Content, "next fire: ") || !strings.Contains(result.Content, " from now)") {
		t.Errorf("one-shot create must echo the computed next fire with delta, got: %s", result.Content)
	}
	if strings.Contains(result.Content, "WARNING") {
		t.Errorf("near-term one-shot must not warn, got: %s", result.Content)
	}
}

func TestIssue5743LaterTodayTimeOnlyStillQuiet(t *testing.T) {
	s := cron.NewScheduler(func(string, bool) {}, "")
	defer s.Shutdown()
	tool := CronCreateTool{Scheduler: s}

	// A time-only HH:MM that is still ahead today must create without the
	// ack (the guard must not over-block legitimate same-evening builds -
	// the exact workflow the R4-5 seats were attempting).
	target := time.Now().Add(2 * time.Minute).Truncate(time.Minute)
	if target.Day() != time.Now().Day() || target.Sub(time.Now().Truncate(time.Minute)) < time.Minute {
		t.Skip("wall clock within 2 minutes of midnight; time-only later-today fixture unavailable")
	}
	expr := fmt.Sprintf("%d %d * * *", target.Minute(), target.Hour())
	result, err := tool.Execute(context.Background(), json.RawMessage(fmt.Sprintf(
		`{"cron": %q, "prompt": "later today", "one_shot": true}`, expr)))
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("later-today time-only one-shot must create without ack, got: %s", result.Content)
	}
	if strings.Contains(result.Content, "WARNING") {
		t.Errorf("later-today one-shot must not warn, got: %s", result.Content)
	}
	if !strings.Contains(result.Content, "next fire: ") {
		t.Errorf("later-today one-shot must echo next fire, got: %s", result.Content)
	}
}

func TestIssue5743UpdateRescheduleRolloverGuarded(t *testing.T) {
	s := cron.NewScheduler(func(string, bool) {}, "")
	defer s.Shutdown()
	create := CronCreateTool{Scheduler: s}
	update := CronUpdateTool{Scheduler: s}

	created, err := create.Execute(context.Background(), json.RawMessage(
		`{"cron": "*/5 * * * *", "prompt": "reschedule me", "one_shot": true}`))
	if err != nil {
		t.Fatal(err)
	}
	if created.IsError {
		t.Fatalf("seed create failed: %s", created.Content)
	}
	jobID := firstJobID(t, s)

	rej, err := update.Execute(context.Background(), json.RawMessage(fmt.Sprintf(
		`{"jobId": %q, "cron": "0 0 * * *"}`, jobID)))
	if err != nil {
		t.Fatal(err)
	}
	if !rej.IsError {
		t.Fatalf("rollover reschedule must be rejected without tomorrow=true, got success: %s", rej.Content)
	}
	if !strings.Contains(rej.Content, "already passed today") || !strings.Contains(rej.Content, `"tomorrow": true`) {
		t.Errorf("rejection should explain the rollover and the ack, got: %s", rej.Content)
	}

	ack, err := update.Execute(context.Background(), json.RawMessage(fmt.Sprintf(
		`{"jobId": %q, "cron": "0 0 * * *", "tomorrow": true}`, jobID)))
	if err != nil {
		t.Fatal(err)
	}
	if ack.IsError {
		t.Fatalf("acknowledged rollover reschedule must succeed, got: %s", ack.Content)
	}
	if !strings.Contains(ack.Content, "WARNING: same-day overshoot accepted via tomorrow=true") {
		t.Errorf("acknowledged reschedule must carry the rollover warning, got: %s", ack.Content)
	}
	tomorrow := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	if !strings.Contains(ack.Content, "Next fire: "+tomorrow+" 00:00") {
		t.Errorf("reschedule result should echo tomorrow's fire, got: %s", ack.Content)
	}
}

func TestIssue5743SameDayOvershootRejectedWithoutAck(t *testing.T) {
	s := cron.NewScheduler(func(string, bool) {}, "")
	defer s.Shutdown()
	tool := CronCreateTool{Scheduler: s}

	result, err := tool.Execute(context.Background(), json.RawMessage(
		`{"cron": "0 0 * * *", "prompt": "tonight follow-up", "one_shot": true}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatalf("same-day overshoot one-shot must be rejected without tomorrow=true, got success: %s", result.Content)
	}
	for _, want := range []string{
		"already passed today",
		"roll to tomorrow",
		`"tomorrow": true`,
		"far=true does not acknowledge",
	} {
		if !strings.Contains(result.Content, want) {
			t.Errorf("rejection should mention %q, got: %s", want, result.Content)
		}
	}
	if jobs := s.List(); len(jobs) != 0 {
		t.Errorf("rejected rollover one-shot must not be created, found %d job(s)", len(jobs))
	}
}

func TestIssue5743TomorrowAckCreatesWithLoudWarning(t *testing.T) {
	s := cron.NewScheduler(func(string, bool) {}, "")
	defer s.Shutdown()
	tool := CronCreateTool{Scheduler: s}

	result, err := tool.Execute(context.Background(), json.RawMessage(
		`{"cron": "0 0 * * *", "prompt": "next-midnight follow-up", "one_shot": true, "tomorrow": true}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("tomorrow-acknowledged rollover must create, got rejection: %s", result.Content)
	}
	for _, want := range []string{
		"WARNING: same-day overshoot accepted via tomorrow=true",
		"already passed today",
	} {
		if !strings.Contains(result.Content, want) {
			t.Errorf("acknowledged create should carry %q, got: %s", want, result.Content)
		}
	}

	tomorrow := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	if !strings.Contains(result.Content, "next fire: "+tomorrow+" 00:00") {
		t.Errorf("result should echo 'next fire: %s 00:00', got: %s", tomorrow, result.Content)
	}
	if !strings.Contains(result.Content, "from now") {
		t.Errorf("next-fire echo should include the delta from now, got: %s", result.Content)
	}
	// The suffix lines must stay behind the JSON job object so
	// first-line unmarshalling keeps working (#5673 contract).
	var job struct {
		Recurring bool `json:"recurring"`
	}
	if err := json.Unmarshal([]byte(strings.SplitN(result.Content, "\n", 2)[0]), &job); err != nil {
		t.Fatalf("job JSON parse (suffix must not break the JSON prefix): %v", err)
	}
	if job.Recurring {
		t.Error("one_shot=true must create a non-recurring job")
	}
	if jobs := s.List(); len(jobs) != 1 {
		t.Fatalf("expected 1 created job, got %d", len(jobs))
	}
}

func TestIssue5743FarDoesNotAcknowledgeRollover(t *testing.T) {
	s := cron.NewScheduler(func(string, bool) {}, "")
	defer s.Shutdown()
	tool := CronCreateTool{Scheduler: s}

	result, err := tool.Execute(context.Background(), json.RawMessage(
		`{"cron": "0 0 * * *", "prompt": "tonight follow-up", "one_shot": true, "far": true}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatalf("far=true must not acknowledge a same-day overshoot, got success: %s", result.Content)
	}
	if !strings.Contains(result.Content, "far=true does not acknowledge a same-day overshoot") {
		t.Errorf("rejection should close the far bypass explicitly, got: %s", result.Content)
	}
	if jobs := s.List(); len(jobs) != 0 {
		t.Errorf("rejected rollover must not be created, found %d job(s)", len(jobs))
	}
}

// ---- from zz_issue658_test.go ----

func TestSleepOverflowsRejected(t *testing.T) {
	tool := SleepTool{}
	for _, sec := range []int{1801, 3600, 9223372037, 18446744074} {
		input, _ := json.Marshal(map[string]any{"seconds": sec, "description": "t"})
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		res, err := tool.Execute(ctx, input)
		cancel()
		if err != nil {
			t.Fatalf("seconds=%d: err %v", sec, err)
		}
		if !res.IsError {
			t.Fatalf("seconds=%d: expected error result, got success %q", sec, res.Content)
		}
	}
}

func TestSleepZeroStillSucceeds(t *testing.T) {
	tool := SleepTool{}
	input, _ := json.Marshal(map[string]any{"seconds": 0, "description": "t"})
	res, err := tool.Execute(context.Background(), input)
	if err != nil || res.IsError {
		t.Fatalf("zero sleep failed: res=%+v err=%v", res, err)
	}
}

func TestSleepBoundaryAccepted(t *testing.T) {
	tool := SleepTool{}
	input, _ := json.Marshal(map[string]any{"seconds": 180, "description": "t"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := tool.Execute(ctx, input)
	if err == nil {
		t.Fatalf("expected ctx cancellation error")
	}
}

var _ = fmt.Sprintf
