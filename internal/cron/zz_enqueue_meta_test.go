package cron

import (
	"sync"
	"testing"
	"time"
)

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
