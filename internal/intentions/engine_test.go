package intentions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTestEngine(t *testing.T) (*Store, *Engine, *[]string) {
	t.Helper()
	var prompts []string
	s := newTestStore(t)
	e := NewEngine(s, t.TempDir(), func(prompt string, queueIfBusy bool) {
		prompts = append(prompts, prompt)
	})
	return s, e, &prompts
}

func TestFileFamilyFireOnce(t *testing.T) {
	s, e, prompts := newTestEngine(t)
	base := e.workingDir
	target := filepath.Join(base, "watched.txt")
	os.WriteFile(target, []byte("v1"), 0o644)

	in, err := s.Put(Intention{
		Statement:     "run make verify",
		CueFamily:     CueFile,
		CuePattern:    "watched.txt",
		OriginExcerpt: "when watched.txt changes, run make verify",
	})
	if err != nil {
		t.Fatalf("put: %v", err)
	}

	e.Poll() // prime baseline: must not fire
	if len(*prompts) != 0 {
		t.Fatalf("primed poll fired: %v", *prompts)
	}

	os.WriteFile(target, []byte("v2"), 0o644)
	newMtime := time.Now().Add(2 * time.Second)
	os.Chtimes(target, newMtime, newMtime)

	e.Poll()
	if len(*prompts) != 1 {
		t.Fatalf("expected exactly one fired prompt, got %d", len(*prompts))
	}
	p := (*prompts)[0]
	if !strings.Contains(p, in.ID) || !strings.Contains(p, "run make verify") || !strings.Contains(p, "watched.txt changes") {
		t.Fatalf("fired prompt missing provenance (id/statement/excerpt): %s", p)
	}
	if !strings.Contains(p, "realize") {
		t.Fatalf("fired prompt missing realize instruction: %s", p)
	}

	// fire-once: a second change must not re-fire.
	os.WriteFile(target, []byte("v3"), 0o644)
	newMtime2 := time.Now().Add(4 * time.Second)
	os.Chtimes(target, newMtime2, newMtime2)
	e.Poll()
	if len(*prompts) != 1 {
		t.Fatalf("fire-once violated: %d prompts", len(*prompts))
	}
	got, _ := s.FindByID(in.ID)
	if got.State != StateFired || got.FireCount != 1 {
		t.Fatalf("state=%s fireCount=%d, want fired/1", got.State, got.FireCount)
	}
}

func TestFileFamilyNoChangeNoFire(t *testing.T) {
	s, e, prompts := newTestEngine(t)
	os.WriteFile(filepath.Join(e.workingDir, "watched.txt"), []byte("v1"), 0o644)
	_, err := s.Put(Intention{
		Statement:     "noop task",
		CueFamily:     CueFile,
		CuePattern:    "watched.txt",
		OriginExcerpt: "when watched.txt changes, noop task",
	})
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	e.Poll()
	e.Poll()
	e.Poll()
	if len(*prompts) != 0 {
		t.Fatalf("fired without change: %v", *prompts)
	}
}

func TestRepeatCooldownSuppressesStorm(t *testing.T) {
	s, e, prompts := newTestEngine(t)
	in, err := s.Put(Intention{
		Statement:     "redeploy",
		CueFamily:     CueEvent,
		CuePattern:    "build finished",
		OriginExcerpt: "each time a build finishes, redeploy",
		Repeat:        true,
		CooldownSec:   3600,
	})
	if err != nil {
		t.Fatalf("put: %v", err)
	}

	e.Observe("ci", "build finished ok")
	if len(*prompts) != 1 {
		t.Fatalf("first observation should fire, got %d", len(*prompts))
	}
	e.Observe("ci", "another build finished event")
	if len(*prompts) != 1 {
		t.Fatalf("cooldown should suppress immediate refire, got %d", len(*prompts))
	}
	got, _ := s.FindByID(in.ID)
	if got.State != StatePending || got.FireCount != 1 {
		t.Fatalf("repeat intention state=%s fires=%d, want pending/1", got.State, got.FireCount)
	}
}

func TestEventFamilyMatching(t *testing.T) {
	s, e, prompts := newTestEngine(t)
	_, err := s.Put(Intention{
		Statement:     "ping the channel",
		CueFamily:     CueEvent,
		CuePattern:    "CI green on #5257",
		OriginExcerpt: "when CI is green on #5257, ping the channel",
	})
	if err != nil {
		t.Fatalf("put: %v", err)
	}

	e.Observe("tool_result", "unrelated output")
	if len(*prompts) != 0 {
		t.Fatal("non-matching observation fired")
	}
	e.Observe("tool_result", "checks: CI green on #5257 (all passing)")
	if len(*prompts) != 1 {
		t.Fatalf("matching observation should fire once, got %d", len(*prompts))
	}
	e.Observe("tool_result", "still CI green on #5257")
	if len(*prompts) != 1 {
		t.Fatal("fire-once violated for event family")
	}
}

func TestTimeFamilyFiresWhenDue(t *testing.T) {
	s, e, prompts := newTestEngine(t)
	in, err := s.Put(Intention{
		Statement:     "weekly report",
		CueFamily:     CueTime,
		CuePattern:    "0 9 * * 1",
		OriginExcerpt: "every Monday at 9, weekly report",
	})
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	e.Poll() // schedules nextFire, does not fire
	if len(*prompts) != 0 {
		t.Fatal("time family fired before due")
	}
	// Force the schedule due.
	e.mu.Lock()
	e.nextFire[in.ID] = time.Now().Add(-time.Minute)
	e.mu.Unlock()
	e.Poll()
	if len(*prompts) != 1 {
		t.Fatalf("due time cue should fire, got %d", len(*prompts))
	}
	got, _ := s.FindByID(in.ID)
	if got.State != StateFired {
		t.Fatalf("state = %s, want fired", got.State)
	}
}

func TestQueueIfBusyPassedThrough(t *testing.T) {
	s, e, prompts := newTestEngine(t)
	var queueFlags []bool
	e.emit = func(prompt string, queueIfBusy bool) {
		*prompts = append(*prompts, prompt)
		queueFlags = append(queueFlags, queueIfBusy)
	}
	_, err := s.Put(Intention{
		Statement:     "task",
		CueFamily:     CueEvent,
		CuePattern:    "trigger",
		OriginExcerpt: "when trigger, task",
	})
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	e.Observe("test", "trigger happened")
	if len(queueFlags) != 1 || !queueFlags[0] {
		t.Fatalf("queueIfBusy = %v, want [true]", queueFlags)
	}
}

// TestEngineNilAndEmptyStoreSafe folds the former sequential pin: every
// Engine method is nil-receiver safe (Started stays false, nothing else is
// observable), and an engine over an empty store starts, polls silently and
// stops - with no prompt ever emitted and a second Stop harmless.
func TestEngineNilAndEmptyStoreSafe(t *testing.T) {
	tests := []struct {
		name string
		fn   func(t *testing.T, name string)
	}{
		{name: "NilEngineNoPanic", fn: func(t *testing.T, name string) {
			var e *Engine
			e.Poll()
			e.Observe("k", "v")
			e.Start()
			e.Stop()
			e.Stop() // double stop
			if e.Started() {
				t.Errorf("%s: Started() on a nil engine must be false", name)
			}
		}},
		{name: "EmptyStoreRunsSilently", fn: func(t *testing.T, name string) {
			_, e, prompts := newTestEngine(t)
			t.Cleanup(e.Stop) // idempotent; keeps the poll loop from outliving a failed case
			e.Poll()
			if e.Started() {
				t.Errorf("%s: Started() before Start must be false", name)
			}
			e.Start()
			if !e.Started() {
				t.Fatalf("%s: Started() after Start must be true", name)
			}
			time.Sleep(50 * time.Millisecond)
			e.Stop()
			e.Stop()
			if e.Started() {
				t.Errorf("%s: Started() after Stop must be false", name)
			}
			if len(*prompts) != 0 {
				t.Errorf("%s: empty store emitted %d prompt(s): %v", name, len(*prompts), *prompts)
			}
		}},
	}
	for _, tt := range tests {
		tt.fn(t, tt.name)
	}
}

// D5 follow-up: a host defers Stop and also calls it explicitly when its
// surface goes away, so Stop must be idempotent - and once it has run no cue
// may fire: a due time cue polled afterwards and an event cue observed
// afterwards are neither emitted nor marked fired (both stay active for the
// next session) and the store file is left untouched.
func TestEngineStopIsIdempotentAndFireRespectsStopped(t *testing.T) {
	s, e, prompts := newTestEngine(t)
	timed, err := s.Put(Intention{
		Statement:     "weekly report",
		CueFamily:     CueTime,
		CuePattern:    "0 9 * * 1",
		OriginExcerpt: "every Monday at 9, weekly report",
	})
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	event, err := s.Put(Intention{
		Statement:     "continue the release",
		CueFamily:     CueEvent,
		CuePattern:    "CI green",
		OriginExcerpt: "when CI is green, continue the release",
	})
	if err != nil {
		t.Fatalf("put event: %v", err)
	}
	e.Poll() // schedules nextFire, fires nothing
	if len(*prompts) != 0 {
		t.Fatalf("primed poll fired: %v", *prompts)
	}
	// The time cue is due.
	e.mu.Lock()
	e.nextFire[timed.ID] = time.Now().Add(-time.Minute)
	e.mu.Unlock()
	before := readFile(t, s.path)

	e.Stop()
	e.Stop() // idempotent: the second call neither panics nor changes anything
	if !e.isStopped() {
		t.Fatal("Stop must leave the engine stopped")
	}

	e.Poll()
	e.Observe("tool_result", "CI green on #5257")
	if len(*prompts) != 0 {
		t.Fatalf("a stopped engine emitted %v", *prompts)
	}
	for _, id := range []string{timed.ID, event.ID} {
		got, ok := s.FindByID(id)
		if !ok || got.State != StatePending || got.FireCount != 0 || !got.Active() {
			t.Fatalf("intention %s after a stopped poll = %+v, want still pending, unfired and active", id, got)
		}
	}
	if after := readFile(t, s.path); after != before {
		t.Fatalf("a stopped poll rewrote the store:\nbefore %s\nafter  %s", before, after)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}
