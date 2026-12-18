package cron

import (
	"path/filepath"
	"testing"
)

// A producing round resets NoDiffStreak, but the reset used to live only in
// memory: the stale streak survived a restart, so the first empty round after
// it counted as "consecutive" and paused the job one round early.
func TestNoDiffStreakResetPersistsAcrossLoad(t *testing.T) {
	store := filepath.Join(t.TempDir(), "cron.json")
	s := NewScheduler(func(string, bool) {}, store)
	job, err := s.CreateAcknowledgedFar("0 3 * * *", "reset me", true, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ConfigureNoDiff(job.ID, 2); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFireOutcome(job.ID, false); err != nil {
		t.Fatal(err) // streak 1, persisted
	}
	if err := s.RecordFireOutcome(job.ID, true); err != nil {
		t.Fatal(err) // producing round: streak reset, must be persisted too
	}

	s2 := NewScheduler(func(string, bool) {}, store)
	s2.Load()
	re, ok := s2.Get(job.ID)
	if !ok {
		t.Fatal("job must survive Load roundtrip")
	}
	if re.NoDiffStreak != 0 {
		t.Fatalf("streak after restart = %d, want 0 (the reset was not persisted)", re.NoDiffStreak)
	}

	// The first empty round after the restart is the first consecutive one;
	// with the stale streak restored it would have been the second and paused.
	if err := s2.RecordFireOutcome(job.ID, false); err != nil {
		t.Fatal(err)
	}
	re2, _ := s2.Get(job.ID)
	if re2.Paused {
		t.Fatalf("job auto-paused after a single post-restart no-diff round: %q", re2.PausedReason)
	}
	if re2.NoDiffStreak != 1 {
		t.Fatalf("streak after one post-restart empty round = %d, want 1", re2.NoDiffStreak)
	}
}
