// fire regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package cron

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- from zz_enqueue_meta_test.go ----

// The metadata-aware enqueue names the fired job (id, one-shot or recurring)
// next to the prompt, and is preferred over the plain enqueue; a scheduler
// without it keeps calling the plain one (the daemon's wiring).
func TestFireJobPassesJobMetaToEnqueue(t *testing.T) {
	var mu sync.Mutex
	var plain, meta []string
	var recurring []bool
	s := NewScheduler(func(prompt string, _ bool) {
		mu.Lock()
		plain = append(plain, prompt)
		mu.Unlock()
	}, "")
	t.Cleanup(s.Shutdown)

	oneShot := &Job{ID: "meta-oneshot", CronExpr: "", Prompt: "once", Recurring: false, NextFire: time.Now()}
	daily := &Job{ID: "meta-daily", CronExpr: "0 * * * *", Prompt: "tick", Recurring: true, NextFire: time.Now().Add(-time.Second)}
	s.mu.Lock()
	s.jobs[oneShot.ID] = oneShot
	s.jobs[daily.ID] = daily
	s.generations[oneShot.ID] = 1
	s.generations[daily.ID] = 1
	s.mu.Unlock()

	// Without the meta hook the plain enqueue fires.
	s.fireJob(oneShot, 1)
	mu.Lock()
	if len(plain) != 1 || plain[0] != "once" {
		t.Fatalf("plain enqueue = %v, want the one-shot prompt", plain)
	}
	mu.Unlock()

	s.SetEnqueueMeta(func(prompt string, _ bool, m EnqueueMeta) {
		mu.Lock()
		meta = append(meta, prompt+"|"+m.ID)
		recurring = append(recurring, m.Recurring)
		mu.Unlock()
	})
	s.fireJob(daily, 1)
	s.mu.Lock()
	// The one-shot was removed by its fire above; re-arm it so the meta path
	// sees a one-shot too.
	s.jobs[oneShot.ID] = oneShot
	s.generations[oneShot.ID] = 2
	s.lastEnqueue[oneShot.ID] = time.Time{}
	s.mu.Unlock()
	s.fireJob(oneShot, 2)

	mu.Lock()
	defer mu.Unlock()
	if len(plain) != 1 {
		t.Fatalf("the plain enqueue must not fire once the meta hook is set: %v", plain)
	}
	if len(meta) != 2 || meta[0] != "tick|meta-daily" || meta[1] != "once|meta-oneshot" {
		t.Fatalf("meta enqueue = %v", meta)
	}
	if !recurring[0] || recurring[1] {
		t.Fatalf("recurring flags = %v, want [true false]", recurring)
	}
}

// ---- from zz_issue5530_test.go ----

// waitFor polls cond until it holds or the deadline expires.
func waitFor5530(t *testing.T, deadline time.Duration, cond func() bool) bool {
	t.Helper()
	end := time.Now().Add(deadline)
	for time.Now().Before(end) {
		if cond() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return cond()
}

// rearmForTest pulls a job's next fire to now+delay and rearms its timer,
// simulating the passage of time without waiting out the 5-minute minimum
// cron interval. Returns the pinned fire time so the caller can observe the
// fire path's post-enqueue re-arm (NextFire moves strictly past it).
func rearmForTest(s *Scheduler, id string, delay time.Duration) time.Time {
	s.mu.Lock()
	job := s.jobs[id]
	fireAt := time.Now().Add(delay)
	job.NextFire = fireAt
	s.scheduleJobLocked(job)
	s.mu.Unlock()
	return fireAt
}

// waitFired5530 waits for the scheduler to deliver a prompt through the real
// timer fire path (fireJob -> enqueue) and for fireJob to finish its
// post-enqueue re-arm. In production the consuming surface executes the run
// asynchronously and reports the outcome only after the run completes, i.e.
// always after this point - the test mirrors that ordering.
func waitFired5530(t *testing.T, s *Scheduler, id string, fired <-chan string, pinned time.Time) string {
	t.Helper()
	var prompt string
	select {
	case prompt = <-fired:
	case <-time.After(5 * time.Second):
		t.Fatal("scheduler never fired the round")
	}
	if !waitFor5530(t, 5*time.Second, func() bool {
		j, _ := s.Get(id)
		return j.NextFire.After(pinned)
	}) {
		t.Fatal("fire path did not re-arm after enqueue")
	}
	return prompt
}

// TestIssue5530RealFireRecordsNoDiffOutcomeAndAutoPauses is the integration
// test the tracking issue demands: it drives real fires through the
// scheduler timer path with a production-shaped consumer that reports each
// completed run's produced-diff outcome back via RecordRunOutcome, and
// observes the streak increment and the auto-pause engage.
func TestIssue5530RealFireRecordsNoDiffOutcomeAndAutoPauses(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "cron-jobs.json")
	fired := make(chan string, 4)

	s := NewScheduler(func(prompt string, queueIfBusy bool) {
		// Production-shape consumer (#5530): the surface receives the
		// prompt, executes the run, and reports the produced-diff
		// outcome once the run completes (done by the test goroutine
		// below, after the fire path finishes re-arming).
		fired <- prompt
	}, storePath)
	defer s.Shutdown()

	job, err := s.Create("*/5 * * * *", "sentinel: dependency sweep", true, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ConfigureNoDiff(job.ID, 2); err != nil {
		t.Fatal(err)
	}

	// Round 1: real timer fire; the run produced no diff.
	pinned := rearmForTest(s, job.ID, 20*time.Millisecond)
	prompt := waitFired5530(t, s, job.ID, fired, pinned)
	if prompt != "sentinel: dependency sweep" {
		t.Fatalf("unexpected fired prompt %q", prompt)
	}
	if id := s.RecordRunOutcome(prompt, false); id != job.ID {
		t.Fatalf("run outcome must correlate to job %s, got %q", job.ID, id)
	}
	if !waitFor5530(t, 5*time.Second, func() bool {
		j, _ := s.Get(job.ID)
		return j.NoDiffStreak == 1
	}) {
		j, _ := s.Get(job.ID)
		t.Fatalf("round 1 must increment the streak to 1, got %+v", j)
	}
	if j, _ := s.Get(job.ID); j.Paused {
		t.Fatal("a single no-diff round below threshold must not pause")
	}

	// Round 2: real timer fire; again no diff -> the streak reaches the
	// threshold and the job auto-pauses. Clear the 5s duplicate-fire
	// debounce stamp so this is a fresh fire, exactly like a later
	// production round (production rounds are >= 5 minutes apart).
	s.mu.Lock()
	delete(s.lastEnqueue, job.ID)
	s.mu.Unlock()
	pinned = rearmForTest(s, job.ID, 20*time.Millisecond)
	prompt = waitFired5530(t, s, job.ID, fired, pinned)
	s.RecordRunOutcome(prompt, false)

	if !waitFor5530(t, 5*time.Second, func() bool {
		j, _ := s.Get(job.ID)
		return j.Paused
	}) {
		j, _ := s.Get(job.ID)
		t.Fatalf("reaching the threshold (2) must auto-pause: %+v", j)
	}
	j, _ := s.Get(job.ID)
	if j.NoDiffStreak != 2 || !strings.Contains(j.PausedReason, "no-diff") {
		t.Fatalf("paused job must carry streak + reason: %+v", j)
	}
	if !j.NextFire.IsZero() {
		t.Fatalf("auto-paused job must have NextFire zeroed: %+v", j)
	}
	s.mu.Lock()
	_, hasTimer := s.timers[job.ID]
	s.mu.Unlock()
	if hasTimer {
		t.Fatal("auto-paused job must have its timer stopped")
	}

	// The auto-pause is persisted: a fresh scheduler over the same store
	// adopts the job still paused, with streak and reason intact.
	s2 := NewScheduler(func(string, bool) {}, storePath)
	defer s2.Shutdown()
	s2.Load()
	j2, ok := s2.Get(job.ID)
	if !ok || !j2.Paused || j2.NoDiffStreak != 2 || !strings.Contains(j2.PausedReason, "no-diff") {
		t.Fatalf("auto-pause must persist across Load: ok=%v %+v", ok, j2)
	}
}

// TestIssue5530RealFireDiffRoundResetsStreak drives a no-diff fire followed
// by a producing fire through the real timer path: the producing round must
// reset the streak, not pause the job.
func TestIssue5530RealFireDiffRoundResetsStreak(t *testing.T) {
	fired := make(chan string, 4)
	s := NewScheduler(func(prompt string, queueIfBusy bool) {
		fired <- prompt
	}, "")
	defer s.Shutdown()

	job, err := s.Create("*/5 * * * *", "sentinel: weekly report", true, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ConfigureNoDiff(job.ID, 2); err != nil {
		t.Fatal(err)
	}

	pinned := rearmForTest(s, job.ID, 20*time.Millisecond)
	prompt := waitFired5530(t, s, job.ID, fired, pinned)
	s.RecordRunOutcome(prompt, false)
	if !waitFor5530(t, 5*time.Second, func() bool {
		j, _ := s.Get(job.ID)
		return j.NoDiffStreak == 1
	}) {
		j, _ := s.Get(job.ID)
		t.Fatalf("no-diff round must be recorded, got %+v", j)
	}

	s.mu.Lock()
	delete(s.lastEnqueue, job.ID)
	s.mu.Unlock()
	pinned = rearmForTest(s, job.ID, 20*time.Millisecond)
	prompt = waitFired5530(t, s, job.ID, fired, pinned)
	s.RecordRunOutcome(prompt, true)
	if !waitFor5530(t, 5*time.Second, func() bool {
		j, _ := s.Get(job.ID)
		return j.NoDiffStreak == 0
	}) {
		j, _ := s.Get(job.ID)
		t.Fatalf("producing round must reset the streak, got %+v", j)
	}
	if j, _ := s.Get(job.ID); j.Paused {
		t.Fatalf("a producing round must never pause the job: %+v", j)
	}
}

// TestIssue5530RecordRunOutcomeIgnoresUnknownPrompt pins the safety contract
// that lets surfaces call the correlation entry unconditionally: ordinary
// user prompts resolve to no job and change no state.
func TestIssue5530RecordRunOutcomeIgnoresUnknownPrompt(t *testing.T) {
	s := NewScheduler(func(string, bool) {}, "")
	defer s.Shutdown()
	job, err := s.Create("*/5 * * * *", "sentinel prompt", true, false)
	if err != nil {
		t.Fatal(err)
	}

	if id := s.RecordRunOutcome("an ordinary user prompt", false); id != "" {
		t.Fatalf("unknown prompt must resolve to no job, got %q", id)
	}
	j, _ := s.Get(job.ID)
	if j.NoDiffStreak != 0 {
		t.Fatalf("unknown prompt must not touch job state: %+v", j)
	}

	// A matched prompt returns the job ID (trimmed/case-insensitive, per
	// JobIDForPrompt's documented exact-match semantics).
	if id := s.RecordRunOutcome("  Sentinel Prompt  ", true); id != job.ID {
		t.Fatalf("matched prompt must resolve the job, got %q", id)
	}
	j, _ = s.Get(job.ID)
	if j.NoDiffStreak != 0 {
		t.Fatalf("producing outcome must keep the streak reset: %+v", j)
	}
}

// ---- from zz_issue667_test.go ----

func TestIssue667UpdatePausedKeepsZeroNextFire(t *testing.T) {
	s := NewScheduler(func(string, bool) {}, filepath.Join(t.TempDir(), "jobs.json"))
	defer s.Shutdown()

	job, err := s.Create("0 0 1 1 *", "prompt", true, false)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := s.Pause(job.ID); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	paused, ok := s.Get(job.ID)
	if !ok {
		t.Fatalf("job %s disappeared after Pause", job.ID)
	}
	if !paused.NextFire.IsZero() {
		t.Fatalf("precondition: Pause should zero NextFire (got %v)", paused.NextFire)
	}

	newExpr := "0 6 1 1 *"
	updated, err := s.Update(job.ID, &newExpr, nil, nil)
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if !updated.Paused {
		t.Fatalf("job should remain paused")
	}
	if !updated.NextFire.IsZero() {
		t.Fatalf("Update on paused job wrote non-zero NextFire %v; paused jobs must keep zero (#667)", updated.NextFire)
	}
	if updated.CronExpr != newExpr {
		t.Fatalf("cron expr not updated: %q", updated.CronExpr)
	}

	got, ok := s.Get(job.ID)
	if !ok || !got.NextFire.IsZero() || got.CronExpr != newExpr {
		t.Fatalf("Get after Update: %+v", got)
	}

	if err := s.Resume(job.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	got, _ = s.Get(job.ID)
	if got.NextFire.IsZero() {
		t.Fatalf("Resume should recompute non-zero NextFire")
	}
}

func TestIssue667UpdateRollbackPausedInvariant(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "jobs.json")

	s := NewScheduler(func(string, bool) {}, storePath)
	defer s.Shutdown()

	job, err := s.Create("0 0 1 1 *", "prompt", true, false)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := s.Pause(job.ID); err != nil {
		t.Fatalf("Pause: %v", err)
	}

	if err := os.Remove(storePath); err != nil {
		t.Fatalf("remove store for dir-swap: %v", err)
	}
	if err := os.Mkdir(storePath, 0o755); err != nil {
		t.Fatalf("mkdir in place of store: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(storePath) })

	newExpr := "0 6 1 1 *"
	if _, err := s.Update(job.ID, &newExpr, nil, nil); err == nil {
		t.Fatalf("Update should fail when persistence fails")
	}

	got, ok := s.Get(job.ID)
	if !ok {
		t.Fatalf("job disappeared after failed Update")
	}
	if got.CronExpr != "0 0 1 1 *" {
		t.Fatalf("rollback did not restore cron expr: %q", got.CronExpr)
	}
	if !got.Paused {
		t.Fatalf("rollback lost paused state")
	}
	if !got.NextFire.IsZero() {
		t.Fatalf("rollback wrote non-zero NextFire %v on paused job (#667)", got.NextFire)
	}
}

func TestIssue667UpdateActiveRecomputesNextFire(t *testing.T) {
	s := NewScheduler(func(string, bool) {}, filepath.Join(t.TempDir(), "jobs.json"))
	defer s.Shutdown()

	job, err := s.Create("0 0 1 1 *", "prompt", true, false)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	newExpr := "0 6 1 1 *"
	updated, err := s.Update(job.ID, &newExpr, nil, nil)
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if updated.NextFire.IsZero() {
		t.Fatalf("active job Update should set NextFire")
	}
	if time.Until(updated.NextFire) < 0 {
		t.Fatalf("NextFire should be in the future: %v", updated.NextFire)
	}
}

// ---- from zz_terminal_state_test.go ----

func TestConfigureAndRecordNoDiffStreak(t *testing.T) {
	s := NewScheduler(func(string, bool) {}, "")
	job, err := s.Create("*/5 * * * *", "sentinel prompt", true, false)
	if err != nil {
		t.Fatal(err)
	}

	// Disabled by default: streaks accumulate but never pause.
	for i := 0; i < 10; i++ {
		if err := s.RecordFireOutcome(job.ID, false); err != nil {
			t.Fatal(err)
		}
	}
	j, _ := s.Get(job.ID)
	if j.Paused || j.NoDiffStreak != 10 {
		t.Fatalf("disabled job must count streak but not pause: %+v", j)
	}

	// Enable at 3, then fire 2 no-diff + 1 diff (reset) + 3 no-diff -> pause.
	if err := s.ConfigureNoDiff(job.ID, 3); err != nil {
		t.Fatal(err)
	}
	_ = s.RecordFireOutcome(job.ID, false)
	_ = s.RecordFireOutcome(job.ID, false)
	if err := s.RecordFireOutcome(job.ID, true); err != nil {
		t.Fatal(err)
	}
	j, _ = s.Get(job.ID)
	if j.NoDiffStreak != 0 {
		t.Fatalf("diff round must reset streak, got %d", j.NoDiffStreak)
	}
	for i := 0; i < 3; i++ {
		_ = s.RecordFireOutcome(job.ID, false)
	}
	j, _ = s.Get(job.ID)
	if !j.Paused || !strings.Contains(j.PausedReason, "no-diff") {
		t.Fatalf("threshold must auto-pause with reason: %+v", j)
	}

	// Explicit resume (wake channel) clears streak + reason.
	if err := s.Resume(job.ID); err != nil {
		t.Fatal(err)
	}
	j, _ = s.Get(job.ID)
	if j.Paused || j.NoDiffStreak != 0 || j.PausedReason != "" {
		t.Fatalf("resume must wake cleanly: %+v", j)
	}
}

func TestJobIDForPromptExactMatch(t *testing.T) {
	s := NewScheduler(func(string, bool) {}, "")
	prompt := "unique sentinel prompt"
	job, err := s.Create("0 * * * *", prompt, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.JobIDForPrompt(prompt); got != job.ID {
		t.Fatalf("exact prompt must resolve to job, got %q want %q", got, job.ID)
	}
	if got := s.JobIDForPrompt("not a known prompt"); got != "" {
		t.Fatalf("unknown prompt must resolve empty, got %q", got)
	}
}

func TestNoDiffPersistsAcrossLoad(t *testing.T) {
	path := ""
	dir := t.TempDir()
	path = dir + "/jobs.json"
	s := NewScheduler(func(string, bool) {}, path)
	job, err := s.Create("*/10 * * * *", "persist me", true, false)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.ConfigureNoDiff(job.ID, 5)
	_ = s.RecordFireOutcome(job.ID, false)
	_ = s.RecordFireOutcome(job.ID, false)

	// Fresh scheduler over the same store must inherit streak + threshold.
	s2 := NewScheduler(func(string, bool) {}, path)
	s2.Load()
	j, ok := s2.Get(job.ID)
	if !ok {
		t.Fatal("job must survive Load roundtrip")
	}
	if j.NoDiffStreak != 2 || j.MaxNoDiffRounds != 5 {
		t.Fatalf("persistence roundtrip failed: streak=%d max=%d", j.NoDiffStreak, j.MaxNoDiffRounds)
	}
}

func TestRecordFireOutcomeUnknownJob(t *testing.T) {
	s := NewScheduler(func(string, bool) {}, "")
	if err := s.RecordFireOutcome("cron-999", false); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("unknown job must error, got %v", err)
	}
}
