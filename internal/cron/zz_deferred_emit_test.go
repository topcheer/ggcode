package cron

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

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
