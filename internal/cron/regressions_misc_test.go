// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package cron

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/restart"
)

// ---- from zz_deferred_emit_test.go ----

// writeExpiredOneShotStore writes a durable one-shot whose fire time already
// passed into the store at path, in the shape Load reads (sessionStore): the
// state a restart finds when ggcode was down at the job's fire time.
func writeExpiredOneShotStore(t *testing.T, path, id, prompt string) {
	t.Helper()
	past := time.Now().Add(-time.Minute).Format(time.RFC3339)
	body, err := json.Marshal(sessionStore{Jobs: []jobJSON{{
		ID:          id,
		Prompt:      prompt,
		Recurring:   false,
		QueueIfBusy: true,
		CreatedAt:   past,
		Persist:     true,
		NextFire:    past,
	}}})
	if err != nil {
		t.Fatalf("encode store: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create store dir: %v", err)
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatalf("write store: %v", err)
	}
}

// emitRecord is one delivery as an enqueue received it.
type emitRecord struct {
	prompt      string
	queueIfBusy bool
	meta        EnqueueMeta
}

// parked is the number of emissions waiting for an enqueue (white-box).
func parked(s *Scheduler) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pending)
}

// TestLoadExpiredOneShotDeferredUntilEnqueueInstalled pins the gap behind
// #6229's second commit: runOpenTUI resumes through
// NewSessionCronScheduler(resumeID, dir, nil), so Load runs on the session
// store before the shell exists and an enqueue can be installed. The durable
// one-shot that fell due while ggcode was down (#5428) used to be handed to
// the no-op NewScheduler substituted for nil and was lost - a missed
// reminder. It now waits for SetEnqueueMeta (installOpenTUICronEnqueue) and
// arrives exactly once, through the meta path, carrying its job id.
func TestLoadExpiredOneShotDeferredUntilEnqueueInstalled(t *testing.T) {
	store := filepath.Join(t.TempDir(), "cron.json")
	writeExpiredOneShotStore(t, store, "cron-7-abc", "re-check CI")

	var mu sync.Mutex
	var plain, meta []emitRecord
	s := NewScheduler(nil, store)
	t.Cleanup(s.Shutdown)

	s.Load()
	mu.Lock()
	delivered := len(plain) + len(meta)
	mu.Unlock()
	if delivered != 0 {
		t.Fatalf("nothing may be delivered before an enqueue is installed, got %d", delivered)
	}
	if jobs := s.List(); len(jobs) != 0 {
		t.Fatalf("the expired one-shot must not be adopted, got %+v", jobs)
	}
	if n := parked(s); n != 1 {
		t.Fatalf("parked emissions after Load = %d, want the one-shot's prompt waiting for an enqueue", n)
	}

	s.SetEnqueueMeta(func(prompt string, queueIfBusy bool, m EnqueueMeta) {
		mu.Lock()
		meta = append(meta, emitRecord{prompt: prompt, queueIfBusy: queueIfBusy, meta: m})
		mu.Unlock()
	})

	mu.Lock()
	defer mu.Unlock()
	if len(meta) != 1 || meta[0].prompt != "re-check CI" || !meta[0].queueIfBusy {
		t.Fatalf("meta deliveries = %+v, want exactly the one-shot's prompt with queue_if_busy=true", meta)
	}
	if meta[0].meta != (EnqueueMeta{ID: "cron-7-abc", Recurring: false}) {
		t.Fatalf("meta = %+v, want the job's id and Recurring=false", meta[0].meta)
	}
	if len(plain) != 0 {
		t.Fatalf("a job's emission must not fall back to the plain enqueue once the meta one is set: %+v", plain)
	}
}

// TestEmitDeferredUntilEnqueueInstalled: an Emit before any enqueue is
// installed (tui2's `watch:` poller can start before the shell exists) is
// parked, then delivered once - with its queue_if_busy flag - when
// SetEnqueue installs the plain enqueue; later Emits go straight through.
func TestEmitDeferredUntilEnqueueInstalled(t *testing.T) {
	var mu sync.Mutex
	var plain []emitRecord
	s := NewScheduler(nil, "")
	t.Cleanup(s.Shutdown)

	s.Emit("x", true)
	s.SetEnqueue(func(prompt string, queueIfBusy bool) {
		mu.Lock()
		plain = append(plain, emitRecord{prompt: prompt, queueIfBusy: queueIfBusy})
		mu.Unlock()
	})
	s.Emit("y", false)

	mu.Lock()
	defer mu.Unlock()
	want := []emitRecord{{prompt: "x", queueIfBusy: true}, {prompt: "y"}}
	if len(plain) != len(want) || plain[0] != want[0] || plain[1] != want[1] {
		t.Fatalf("plain deliveries = %+v, want %+v", plain, want)
	}
}

// TestPendingFlushKeepsOrderAndMeta: installing the meta enqueue first (the
// order of installOpenTUICronEnqueue) gives only the job's emission a path;
// the plain emissions stay parked in order and follow once SetEnqueue runs,
// and the job is not delivered twice.
func TestPendingFlushKeepsOrderAndMeta(t *testing.T) {
	store := filepath.Join(t.TempDir(), "cron.json")
	writeExpiredOneShotStore(t, store, "cron-9-def", "resume nudge")

	var mu sync.Mutex
	var plain, meta []emitRecord
	s := NewScheduler(nil, store)
	t.Cleanup(s.Shutdown)

	s.Emit("a", false)
	s.Load() // parks the expired one-shot next to "a", with its job meta
	s.Emit("b", true)

	s.SetEnqueueMeta(func(prompt string, queueIfBusy bool, m EnqueueMeta) {
		mu.Lock()
		meta = append(meta, emitRecord{prompt: prompt, queueIfBusy: queueIfBusy, meta: m})
		mu.Unlock()
	})
	mu.Lock()
	if len(meta) != 1 || meta[0].meta.ID != "cron-9-def" || meta[0].prompt != "resume nudge" {
		mu.Unlock()
		t.Fatalf("meta deliveries = %+v, want only the one-shot's", meta)
	}
	if len(plain) != 0 {
		mu.Unlock()
		t.Fatalf("nothing reached the plain enqueue yet (none is installed), got %+v", plain)
	}
	mu.Unlock()
	if n := parked(s); n != 2 {
		t.Fatalf("parked emissions after SetEnqueueMeta = %d, want a and b still waiting for the plain enqueue", n)
	}

	s.SetEnqueue(func(prompt string, queueIfBusy bool) {
		mu.Lock()
		plain = append(plain, emitRecord{prompt: prompt, queueIfBusy: queueIfBusy})
		mu.Unlock()
	})

	mu.Lock()
	defer mu.Unlock()
	want := []emitRecord{{prompt: "a"}, {prompt: "b", queueIfBusy: true}}
	if len(plain) != len(want) || plain[0] != want[0] || plain[1] != want[1] {
		t.Fatalf("plain deliveries = %+v, want a then b in emission order %+v", plain, want)
	}
	if len(meta) != 1 {
		t.Fatalf("the one-shot must be delivered exactly once, meta = %+v", meta)
	}
	if n := parked(s); n != 0 {
		t.Fatalf("parked emissions after both setters = %d, want none", n)
	}
}

// TestDaemonUnchangedWhenEnqueueAtConstruction is the behaviour pin for the
// daemon (daemon.go) and the desktop host (wailskit): with a real enqueue at
// construction nothing is ever parked - Emit and Load's expired one-shot
// deliver synchronously through the plain enqueue, exactly as before, and a
// later SetEnqueueMeta replays nothing.
func TestDaemonUnchangedWhenEnqueueAtConstruction(t *testing.T) {
	store := filepath.Join(t.TempDir(), "cron.json")
	writeExpiredOneShotStore(t, store, "cron-3-dae", "stale nudge")

	var mu sync.Mutex
	var plain, meta []emitRecord
	s := NewScheduler(func(prompt string, queueIfBusy bool) {
		mu.Lock()
		plain = append(plain, emitRecord{prompt: prompt, queueIfBusy: queueIfBusy})
		mu.Unlock()
	}, store)
	t.Cleanup(s.Shutdown)

	s.Emit("watch fired", true)
	s.Load()
	if n := parked(s); n != 0 {
		t.Fatalf("parked emissions = %d with an enqueue at construction, want none", n)
	}

	mu.Lock()
	want := []emitRecord{{prompt: "watch fired", queueIfBusy: true}, {prompt: "stale nudge", queueIfBusy: true}}
	if len(plain) != len(want) || plain[0] != want[0] || plain[1] != want[1] {
		mu.Unlock()
		t.Fatalf("deliveries = %+v, want the Emit and the expired one-shot at once through the plain enqueue %+v", plain, want)
	}
	mu.Unlock()

	s.SetEnqueueMeta(func(prompt string, queueIfBusy bool, m EnqueueMeta) {
		mu.Lock()
		meta = append(meta, emitRecord{prompt: prompt, queueIfBusy: queueIfBusy, meta: m})
		mu.Unlock()
	})
	s.SetEnqueue(func(prompt string, _ bool) {
		t.Errorf("nothing was parked, so SetEnqueue must replay nothing, got %q", prompt)
	})

	mu.Lock()
	defer mu.Unlock()
	if len(meta) != 0 {
		t.Fatalf("nothing was parked, so SetEnqueueMeta must deliver nothing, got %+v", meta)
	}
}

// TestShutdownDropsPendingEmissions: a parked emission is dropped with the
// scheduler - no callback fires after Shutdown, even if an enqueue is
// installed later.
func TestShutdownDropsPendingEmissions(t *testing.T) {
	s := NewScheduler(nil, "")
	s.Emit("x", true)
	s.Shutdown()
	s.SetEnqueue(func(prompt string, _ bool) {
		t.Errorf("a parked emission must not be delivered after Shutdown, got %q", prompt)
	})
}

// ---- from zz_issue5455_test.go ----

// TestNextTimeExplicitDate pins #5455: explicit day/month one-shots must
// compute the same-day match when the window is still ahead, and the
// next-year match (not a bogus near date) once the day has passed.
func TestNextTimeExplicitDate(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)

	// Window still ahead (same day, before 18:00) -> today 18:00.
	from := time.Date(2026, 11, 11, 10, 0, 0, 0, cst)
	got, err := NextTime("0 18 11 11 *", from)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	want := time.Date(2026, 11, 11, 18, 0, 0, 0, cst)
	if !got.Equal(want) {
		t.Fatalf("ahead-window: want %s, got %s", want, got)
	}

	// Window passed (next day 01:09, the seat's drifted clock) -> exactly
	// one year out; the far-guard rejecting this is CORRECT behavior.
	from2 := time.Date(2026, 11, 12, 1, 9, 0, 0, cst)
	got2, err := NextTime("0 18 11 11 *", from2)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	want2 := time.Date(2027, 11, 11, 18, 0, 0, 0, cst)
	if !got2.Equal(want2) {
		t.Fatalf("passed-window: want %s, got %s", want2, got2)
	}

	// Minute-precision boundary: at exactly 18:00 the next fire is next
	// year (from is exclusive of the current minute).
	from3 := time.Date(2026, 11, 11, 18, 0, 0, 0, cst)
	got3, err := NextTime("0 18 11 11 *", from3)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if !got3.Equal(want2) {
		t.Fatalf("boundary: want %s, got %s", want2, got3)
	}
}

// ---- from zz_issue554_test.go ----

func TestIssue554G_SwitchSessionResetsDebounce(t *testing.T) {
	dir := t.TempDir()
	oldStore := filepath.Join(dir, "old_session.json")
	newStore := filepath.Join(dir, "new_session.json")

	var fired int32
	s := NewScheduler(func(prompt string, _ bool) { atomic.AddInt32(&fired, 1) }, oldStore)
	t.Cleanup(s.Shutdown)

	if _, err := s.Create("*/5 * * * *", "old job", true, false); err != nil {
		t.Fatal(err)
	}

	s.mu.Lock()
	s.lastEnqueue["cron-1"] = time.Now()
	s.mu.Unlock()

	store := sessionStore{Jobs: []jobJSON{{
		ID:          "cron-1",
		CronExpr:    "*/5 * * * *",
		Prompt:      "new session job",
		Recurring:   true,
		QueueIfBusy: false,
		CreatedAt:   time.Now().Format(time.RFC3339),
	}}}
	data, err := json.Marshal(store)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newStore, data, 0644); err != nil {
		t.Fatal(err)
	}

	s.SwitchSession(newStore, oldStore, dir)

	s.mu.Lock()
	stale, hasStale := s.lastEnqueue["cron-1"]
	n := len(s.lastEnqueue)
	s.mu.Unlock()
	if hasStale || n != 0 {
		t.Fatalf("SwitchSession must reset lastEnqueue (new session's cron-1 first fire would be debounced by old timestamp %v; entries=%d)", stale, n)
	}

	job, ok := s.Get("cron-1")
	if !ok {
		t.Fatal("new session job cron-1 not loaded")
	}
	if job.Prompt != "new session job" {
		t.Fatalf("cron-1 should be the NEW session's job; got prompt %q", job.Prompt)
	}

	s.mu.Lock()
	jobPtr := s.jobs["cron-1"]
	gen := s.generations["cron-1"]
	s.mu.Unlock()
	if jobPtr == nil {
		t.Fatal("cron-1 not present in scheduler map after Load")
	}
	s.fireJob(jobPtr, gen)
	if got := atomic.LoadInt32(&fired); got != 1 {
		t.Fatalf("new session's first fire was swallowed (fired=%d, want 1)", got)
	}
}

// ---- from zz_issue5753_test.go ----

// zz_issue5753_test.go pins the nudge-time half of the restart handshake:
// when the durable resume nudge fires, its prompt is prefixed with the arm
// outcome notice — a loud ARMED-BUT-NOT-EXECUTED alarm when the firing
// process still runs the old image, a verification line when the swap
// landed, an explicit unverified note for unstamped builds. Never again a
// bare success-shaped nudge after a silently failed exec.

func TestIssue5753NudgeCarriesArmOutcome(t *testing.T) {
	t.Setenv("GGCODE_RESTART_ARM_DIR", t.TempDir())
	store := filepath.Join(t.TempDir(), "cron-jobs.json")

	var mu sync.Mutex
	var prompts []string
	s := NewScheduler(func(prompt string, queueIfBusy bool) {
		mu.Lock()
		prompts = append(prompts, prompt)
		mu.Unlock()
	}, store)

	// Arm record targeting a revision this process is NOT running (or, on
	// unstamped builds, no revision to compare): the notice must be
	// non-empty either way — alarm or explicit-unverified, never silence.
	rec, err := restart.WriteArmRecord(filepath.Join(t.TempDir(), "ggcode"), "nudge handshake test")
	if err != nil {
		t.Fatal(err)
	}
	rec.Revision = "deadbeefcafe" // != any real running revision
	// Rewrite the record with the mismatching revision in place.
	recBytes, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(restart.ArmRecordPath(rec.PID), recBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := s.CreateOneShotWithID(RestartResumeNudgeID, time.Now().Add(5*time.Millisecond), "continue the previous task", true); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(3 * time.Second)
	var got string
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(prompts)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	if len(prompts) == 0 {
		mu.Unlock()
		t.Fatal("resume nudge never fired")
	}
	got = prompts[0]
	mu.Unlock()

	if got == "continue the previous task" {
		t.Fatal("nudge fired WITHOUT the outcome prefix — the #5753 silent-success shape")
	}
	if !strings.Contains(got, "continue the previous task") {
		t.Errorf("nudge must keep the original prompt as its body: %q", got)
	}
	if !strings.HasPrefix(got, "restart-") {
		t.Errorf("nudge must be prefixed by the arm outcome notice: %q", got)
	}
	if !strings.Contains(got, "deadbeefcafe") {
		t.Errorf("alarm/unverified notice must name the armed target revision: %q", got)
	}
}

// ---- from zz_issue673_test.go ----

func TestIssue673UpdateRollbackSkipsExpiredTimerRebuild(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "jobs.json")

	var fired atomic.Int32
	s := NewScheduler(func(string, bool) { fired.Add(1) }, storePath)
	defer s.Shutdown()

	job, err := s.Create("0 0 1 1 *", "prompt", true, false)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	s.mu.Lock()
	stored := s.jobs[job.ID]
	stored.CronExpr = "definitely not a cron expression"
	stored.NextFire = time.Now().Add(-time.Hour)
	s.mu.Unlock()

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
	if got.NextFire.IsZero() || !got.NextFire.Before(time.Now()) {
		t.Fatalf("defensive branch should keep prior (elapsed) NextFire, got %v", got.NextFire)
	}
	s.mu.Lock()
	_, hasTimer := s.timers[job.ID]
	s.mu.Unlock()
	if hasTimer {
		t.Fatalf("rollback rebuilt a timer for an elapsed NextFire — AfterFunc(0) spurious fire (#673)")
	}
	time.Sleep(150 * time.Millisecond)
	if n := fired.Load(); n != 0 {
		t.Fatalf("spurious fire after rollback: %d", n)
	}
}

// ---- from zz_sa245_flock_test.go ----

func TestSaveEmptyStoreRemovesFlockSidecar(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "jobs.json")
	s := NewScheduler(func(string, bool) {}, storePath)

	job, err := s.Create("*/5 * * * *", "probe #3341", true, false)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := os.Stat(storePath); err != nil {
		t.Fatalf("store file should exist after Create: %v", err)
	}
	if _, err := os.Stat(storePath + ".flock"); err != nil {
		t.Fatalf("flock sidecar should exist after a save: %v", err)
	}

	if ok, err := s.DeleteWithError(job.ID); !ok || err != nil {
		t.Fatalf("DeleteWithError: ok=%v err=%v", ok, err)
	}

	if _, err := os.Stat(storePath); !os.IsNotExist(err) {
		t.Errorf("empty store .json must be removed, stat err=%v", err)
	}
	if _, err := os.Stat(storePath + ".flock"); !os.IsNotExist(err) {
		t.Errorf("empty store .flock sidecar must be removed too (#3341), stat err=%v", err)
	}
}
