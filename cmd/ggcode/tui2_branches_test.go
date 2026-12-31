package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/checkpoint"
)

// A rewind's notice names the files RevertRecentRuns put back (audit
// follow-up 8): a run that touched two files lists both, a long list is
// capped with "… and N more", and a rewind with no checkpoints keeps the
// turn count.
func TestRewindNoticeNamesRevertedFiles(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.go"), filepath.Join(dir, "b.go")
	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, []byte("new"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cm := checkpoint.NewManager(50)
	cm.StartRun("run-1")
	cm.SaveWithExistence(a, "old", "new", "write_file", true)
	cm.SaveWithExistence(b, "old", "new", "write_file", true)
	reverted, err := cm.RevertRecentRuns(1)
	if err != nil {
		t.Fatal(err)
	}
	if len(reverted) != 2 {
		t.Fatalf("RevertRecentRuns returned %d checkpoints, want 2", len(reverted))
	}
	if data, err := os.ReadFile(a); err != nil || string(data) != "old" {
		t.Fatalf("a.go after rewind = %q, %v; want the old content", data, err)
	}

	got := rewindNotice(1, reverted)
	for _, want := range []string{"Rewind: removed 1 turn(s); recent file checkpoints were reverted:", a, b, "Continue from the remaining conversation."} {
		if !strings.Contains(got, want) {
			t.Errorf("rewind notice lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "and") {
		t.Errorf("two files must not be capped:\n%s", got)
	}

	if got := rewindNotice(2, nil); got != "Rewind: removed 2 turn(s); recent file checkpoints were reverted. Continue from the remaining conversation." {
		t.Errorf("notice without checkpoints = %q", got)
	}

	var many []checkpoint.Checkpoint
	for i := 0; i < rewindNoticeMaxFiles+5; i++ {
		many = append(many, checkpoint.Checkpoint{FilePath: filepath.Join(dir, strings.Repeat("x", i+1)+".go")})
	}
	got = rewindNotice(1, many)
	if strings.Count(got, "\n") != rewindNoticeMaxFiles+2 || !strings.Contains(got, "… and 5 more") {
		t.Errorf("capped notice = %q", got)
	}
	// Duplicate paths (two checkpoints on one file) collapse.
	got = rewindNotice(1, []checkpoint.Checkpoint{{FilePath: a}, {FilePath: a}})
	if strings.Count(got, a) != 1 {
		t.Errorf("duplicate file not collapsed: %q", got)
	}
}
