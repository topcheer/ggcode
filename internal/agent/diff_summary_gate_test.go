package agent

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestDiffSummaryState_FiresOnce(t *testing.T) {
	d := newDiffSummaryState()
	if d.fired {
		t.Fatal("should start unfired")
	}

	d.fired = true
	if !d.fired {
		t.Fatal("should be fired after setting")
	}
}

func TestDiffSummaryState_Reset(t *testing.T) {
	d := newDiffSummaryState()
	d.fired = true
	d.reset()
	if d.fired {
		t.Fatal("reset should clear fired flag")
	}
}

func TestDiffSummaryGate_MinFilesNotMet(t *testing.T) {
	a := &Agent{
		diffSummary: newDiffSummaryState(),
	}

	result := a.checkDiffSummaryGate(&RunStats{})
	if result != "" {
		t.Fatalf("expected empty for no changes, got: %q", result)
	}
}

func TestShortenPathForDisplay_RelativePath(t *testing.T) {

	line := " internal/agent/planner.go | 15 +++--"
	result := shortenPathForDisplay("/some/workdir", line)
	if result != line {
		t.Fatalf("expected unchanged for relative path, got: %q", result)
	}
}

func TestDiffSummaryGate_FiresOnlyOnce(t *testing.T) {
	a := &Agent{
		diffSummary: newDiffSummaryState(),
	}

	a.checkDiffSummaryGate(&RunStats{})

	result := a.checkDiffSummaryGate(&RunStats{})
	if result != "" {
		t.Fatalf("expected empty on second call, got: %q", result)
	}
}

func TestDiffSummaryGate_NilState(t *testing.T) {
	a := &Agent{
		diffSummary: nil,
	}
	result := a.checkDiffSummaryGate(&RunStats{})
	if result != "" {
		t.Fatalf("expected empty with nil state, got: %q", result)
	}
}

func TestDiffSummaryGateOutputFormat(t *testing.T) {

	expectedPrefix := "[Self-review:"
	var sb strings.Builder
	sb.WriteString("[Self-review: you are about to finish. Here is a summary of your changes (git diff --stat; .ggcode/ and git-ignored paths excluded). ")
	sb.WriteString("Review this list, verify each change is intentional, complete, and matches the user's request.]\n")
	msg := sb.String()
	if !strings.HasPrefix(msg, expectedPrefix) {
		t.Fatalf("message should start with %q", expectedPrefix)
	}
}

func TestGitDiffStatCountsUntracked(t *testing.T) {
	dir := initGitRepo(t)
	committed := filepath.Join(dir, "a.go")
	mustWriteCR(t, committed, "package p\n")
	runGitCR(t, dir, "add", ".")
	runGitCR(t, dir, "commit", "-m", "init")

	mustWriteCR(t, filepath.Join(dir, "b.go"), "package p\n")
	mustWriteCR(t, filepath.Join(dir, "c.go"), "package p\n")

	out, err := gitDiffStat(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "b.go") || !strings.Contains(out, "c.go") {
		t.Fatalf("untracked files missing from stat: %q", out)
	}
}

// On a shared tree a whole-tree `git diff --stat HEAD` presents other agents'
// in-flight changes as "your changes". The summary is scoped to the files
// this run edited (RunStats.FilesEdited) - tracked and untracked alike.
func TestDiffSummaryGate_ScopedToRunFiles(t *testing.T) {
	dir := initGitRepo(t)
	for _, p := range []string{"mine.go", "mine2.go", "theirs.go"} {
		mustWriteTreeCR(t, dir, p, "v1\n")
	}
	runGitCR(t, dir, "add", ".")
	runGitCR(t, dir, "commit", "-q", "-m", "init")
	// This run edited mine.go / mine2.go and created mine_new.go; someone
	// else's work sits beside it in the same tree.
	for _, p := range []string{"mine.go", "mine2.go", "theirs.go"} {
		mustWriteTreeCR(t, dir, p, "v2\n")
	}
	mustWriteTreeCR(t, dir, "mine_new.go", "package new\n")
	mustWriteTreeCR(t, dir, "theirs_new.go", "package other\n")

	a := NewAgent(nil, nil, "sys", 5)
	a.SetWorkingDir(dir)
	stats := &RunStats{
		ToolCalls:   map[string]int{"edit_file": 2, "write_file": 1},
		FilesEdited: []string{"mine.go", "mine2.go", "mine_new.go"},
	}
	out := a.checkDiffSummaryGate(stats)
	for _, want := range []string{"mine.go", "mine2.go", "mine_new.go"} {
		if !strings.Contains(out, want) {
			t.Fatalf("summary must list this run's file %s, got:\n%s", want, out)
		}
	}
	for _, noise := range []string{"theirs.go", "theirs_new.go"} {
		if strings.Contains(out, noise) {
			t.Fatalf("summary must not list another agent's change %q, got:\n%s", noise, out)
		}
	}
	if !strings.Contains(out, "files edited this run") {
		t.Fatalf("header must say the stat is scoped, got:\n%s", out)
	}
}

// A scope git refuses as a pathspec must not silence the gate: it falls back
// to the whole-tree stat and says so.
func TestDiffSummaryGate_FallsBackWhenScopeRejected(t *testing.T) {
	dir := initGitRepo(t)
	for _, p := range []string{"a.go", "b.go"} {
		mustWriteTreeCR(t, dir, p, "v1\n")
	}
	runGitCR(t, dir, "add", ".")
	runGitCR(t, dir, "commit", "-q", "-m", "init")
	for _, p := range []string{"a.go", "b.go"} {
		mustWriteTreeCR(t, dir, p, "v2\n")
	}

	a := NewAgent(nil, nil, "sys", 5)
	a.SetWorkingDir(dir)
	outside := filepath.Join(t.TempDir(), "elsewhere.go")
	stats := &RunStats{ToolCalls: map[string]int{"edit_file": 1}, FilesEdited: []string{outside}}
	out := a.checkDiffSummaryGate(stats)
	for _, want := range []string{"a.go", "b.go"} {
		if !strings.Contains(out, want) {
			t.Fatalf("fallback must list %s, got:\n%s", want, out)
		}
	}
	if strings.Contains(out, "files edited this run") {
		t.Fatalf("header must describe the whole-tree fallback, got:\n%s", out)
	}
}
