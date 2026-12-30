// dir regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// ---- from zz_issue3642_test.go ----

func TestIssue3642_SpillDirPIDParsing(t *testing.T) {
	if pid, ok := spillDirPID("ggcode-spill-12345-abc123"); !ok || pid != 12345 {
		t.Fatalf("PID-format dir must parse, got %d %v", pid, ok)
	}
	if _, ok := spillDirPID("ggcode-spill-abc123"); ok {
		t.Fatal("legacy random-suffix dir must not parse as PID")
	}
	if _, ok := spillDirPID("ggcode-spill-0-xyz"); ok {
		t.Fatal("pid 0 is invalid")
	}
}

func TestIssue3642_LiveOwnerNeverPruned(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	dir := filepath.Join(tmp, "ggcode-spill-"+strconv.Itoa(os.Getpid())+"-probe")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	spill := filepath.Join(dir, "000001.000-grep.txt")
	if err := os.WriteFile(spill, []byte("promised recoverable output"), 0o600); err != nil {
		t.Fatal(err)
	}
	ancient := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(dir, ancient, ancient); err != nil {
		t.Fatal(err)
	}

	pruneStaleSpillDirs()
	if _, err := os.Stat(spill); err != nil {
		t.Fatalf("live-owner spill dir was pruned despite owner being this very process: %v", err)
	}
}

func TestIssue3642_DeadOwnerPrunedAfter24h(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	dir := filepath.Join(tmp, "ggcode-spill-999999999-probe")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ancient := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(dir, ancient, ancient); err != nil {
		t.Fatal(err)
	}

	pruneStaleSpillDirs()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("dead-owner >24h dir must be reaped, got err=%v", err)
	}
}

func TestIssue3642_LegacyDirKeptUnder7Days(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	dir := filepath.Join(tmp, "ggcode-spill-oldrand")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-30 * time.Hour)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}

	pruneStaleSpillDirs()
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("legacy dir <7d must be kept (owner unknowable), err=%v", err)
	}
}

// ---- from zz_issue5086_test.go ----

// #5086: `git status --porcelain` emits repo-ROOT-relative paths even when the
// agent workingDir is a repo subdirectory. untrackedLineInPaths normalized
// those paths against workingDir, turning "sub/file.go" into a phantom
// <subdir>/sub/file.go that no scope matched - agent-created files under a
// subdir workingDir escaped adversarial review. The fix anchors normalization
// at `git rev-parse --show-toplevel` (fallback: workingDir outside a repo).
func TestIssue5086SubdirWorkingDirUntracked(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "-q")
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(sub, "file.go")
	if err := os.WriteFile(target, []byte("package sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Porcelain path is ROOT-relative ("sub/file.go") while the agent's scope
	// is absolute inside the subdir: must match (escaped before the fix).
	line := "?? sub/file.go"
	if !untrackedLineInPaths(sub, line, []string{target}) {
		t.Errorf("subdir abs scope missed: %q vs %s", line, target)
	}
	// Dir-entry reverse containment under the subdir.
	if !untrackedLineInPaths(sub, "?? sub/", []string{filepath.Join(sub, "inner.go")}) {
		t.Errorf("subdir dir-entry containment missed")
	}
	// Unrelated root-level untracked file must NOT match.
	other := filepath.Join(root, "other.go")
	if err := os.WriteFile(other, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if untrackedLineInPaths(sub, "?? other.go", []string{target}) {
		t.Errorf("root-level untracked wrongly matched subdir scope")
	}
}

// Regression: outside a git repo the fallback anchor (workingDir) preserves
// the pre-#5086 frame.
func TestIssue5086NonGitFallback(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	wd := t.TempDir() // no git init here
	f := filepath.Join(wd, "new.go")
	if !untrackedLineInPaths(wd, "?? new.go", []string{f}) {
		t.Errorf("non-git fallback frame broken")
	}
}
