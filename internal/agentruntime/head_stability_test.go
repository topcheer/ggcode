package agentruntime

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/vcs"
)

// The system head is rebuilt and byte-compared at every run start: one
// changed byte invalidates the cache of the whole history. These tests pin
// the head to session-stable content while the repository moves underneath it
// (untracked files, commits, branch switches, marker files) and pin the live
// state to the per-turn tail instead.
//
// The head is assembled from an explicit snapshot: the process-global
// collector is replaced by other tests of this package and must not race
// these assertions.

func newTrackedRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	gitAt(t, dir, "init", "-q", "-b", "main")
	gitAt(t, dir, "config", "user.email", "test@example.com")
	gitAt(t, dir, "config", "user.name", "ggcode test")
	writeFileAt(t, filepath.Join(dir, "README.md"), "# repo\n")
	writeFileAt(t, filepath.Join(dir, "pkg", "util.go"), "package pkg\n")
	gitAt(t, dir, "add", "-A")
	gitAt(t, dir, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "init")
	return dir
}

func gitAt(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func writeFileAt(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// commitAll stages everything and commits.
func commitAll(t *testing.T, dir, msg string) {
	t.Helper()
	gitAt(t, dir, "add", "-A")
	gitAt(t, dir, "-c", "commit.gpgsign=false", "commit", "-q", "-m", msg)
}

// headShortHash returns the abbreviated hash exactly as the tail reads it:
// the first field of "git log --oneline", the command behind vcs.Log.
func headShortHash(t *testing.T, dir string) string {
	t.Helper()
	cmd := exec.Command("git", "log", "--oneline", "-1")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git log: %v", err)
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		t.Fatal("git log returned no hash")
	}
	return fields[0]
}

// firstDiff locates the first differing byte of two system heads and shows
// both sides around it, so a stability failure names the drifting input.
func firstDiff(a, b string) string {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	const window = 160
	lo := i - window
	if lo < 0 {
		lo = 0
	}
	show := func(s string) string {
		hi := i + window
		if hi > len(s) {
			hi = len(s)
		}
		return s[lo:hi]
	}
	return fmt.Sprintf("first difference at byte %d of %d/%d\n--- before:\n%s\n--- after:\n%s", i, len(a), len(b), show(a), show(b))
}

// buildHead mirrors what an entry without a collector assembles for the
// cached head: sections are read from the working directory.
func buildHead(t *testing.T, dir string) string {
	t.Helper()
	return buildHeadFrom(t, dir, nil)
}

// buildHeadFrom assembles the head from a collector's snapshot.
func buildHeadFrom(t *testing.T, dir string, sc *SectionCollector) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var snapPtr *sectionSnapshot
	if sc != nil {
		snap := sc.Snapshot()
		snapPtr = &snap
	}
	head := buildInteractiveSystemPrompt(&config.Config{}, dir, permission.SupervisedMode, nil, nil, nil, nil, vcs.Summary(ctx, dir), "", "", snapPtr)
	return head
}

// tailOf reads the live repo-state paragraph a collector serves to the tail.
func tailOf(sc *SectionCollector) string {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	return sc.repoState
}

func TestSystemHeadOmitsLiveRepoState(t *testing.T) {
	dir := newTrackedRepo(t)
	head := buildHead(t, dir)
	for _, forbidden := range []string{"## Modified files", "## Repo HEAD", "repo HEAD at session start"} {
		if strings.Contains(head, forbidden) {
			t.Errorf("system head must not carry live section %q", forbidden)
		}
	}
	if strings.Contains(head, "uncommitted file(s)") || strings.Contains(head, headShortHash(t, dir)) {
		t.Errorf("system head must not carry the branch summary or the HEAD hash:\n%s", head)
	}
	if !strings.Contains(head, "version-controlled repository") {
		t.Errorf("system head should state that the working directory is a repository")
	}
	// A dirty tree must not leak into the head either.
	writeFileAt(t, filepath.Join(dir, "README.md"), "# dirty\n")
	if got := buildHead(t, dir); got != head {
		t.Errorf("head changed on a dirty working tree:\n%s", firstDiff(head, got))
	}
}

// Without a collector the head is read from the working directory: it must
// still ignore untracked paths and branch switches.
func TestSystemHeadStableWithoutCollector(t *testing.T) {
	dir := newTrackedRepo(t)
	head := buildHead(t, dir)
	if !strings.Contains(head, "README.md") || !strings.Contains(head, "pkg/") {
		t.Fatalf("tracked paths missing from the layout:\n%s", head)
	}

	// Untracked file at the root and an untracked directory: layout and head
	// must not move.
	writeFileAt(t, filepath.Join(dir, "sneaky.md"), "# untracked\n")
	writeFileAt(t, filepath.Join(dir, "brandnew", "x.go"), "package brandnew\n")
	if got := buildHead(t, dir); got != head {
		t.Errorf("head changed after adding untracked paths:\n%s", firstDiff(head, got))
	}
	if strings.Contains(head, "sneaky.md") || strings.Contains(head, "brandnew/") {
		t.Errorf("untracked paths leaked into the frozen layout")
	}

	// Branch switch: the live HEAD moves, the head does not.
	gitAt(t, dir, "checkout", "-q", "-b", "feature/x")
	if got := buildHead(t, dir); got != head {
		t.Errorf("head changed after a branch switch:\n%s", firstDiff(head, got))
	}
}

// With a collector the layout and the project profile are frozen: a commit
// that adds files keeps the head byte-identical while the tail follows the
// new HEAD.
func TestSystemHeadStableAcrossCommit(t *testing.T) {
	dir := newTrackedRepo(t)
	sc := newSectionCollector(dir)
	sc.refresh()
	head := buildHeadFrom(t, dir, sc)
	tailBefore := tailOf(sc)
	if !strings.Contains(tailBefore, headShortHash(t, dir)) {
		t.Fatalf("tail should carry the live HEAD hash:\n%s", tailBefore)
	}

	// A root .go file also flips the live project-profile detection.
	writeFileAt(t, filepath.Join(dir, "added.go"), "package main\n")
	commitAll(t, dir, "add file")
	sc.refresh()

	if got := buildHeadFrom(t, dir, sc); got != head {
		t.Errorf("head changed after a commit that added a tracked file:\n%s", firstDiff(head, got))
	}
	tailAfter := tailOf(sc)
	if tailAfter == tailBefore {
		t.Errorf("tail should follow the commit:\n%s", tailAfter)
	}
	if !strings.Contains(tailAfter, headShortHash(t, dir)) {
		t.Errorf("tail should carry the new HEAD hash:\n%s", tailAfter)
	}
}

// A marker file appearing or disappearing must not rewrite the head either.
func TestSystemHeadStableAcrossMarkerFileChange(t *testing.T) {
	dir := newTrackedRepo(t)
	writeFileAt(t, filepath.Join(dir, "go.mod"), "module example.com/x\n\ngo 1.22\n")
	commitAll(t, dir, "go.mod")
	sc := newSectionCollector(dir)
	sc.refresh()

	head := buildHeadFrom(t, dir, sc)
	if !strings.Contains(head, "lang=Go") {
		t.Fatalf("head should carry the Go profile:\n%s", head)
	}

	// Remove the marker and commit: the live profile no longer says Go, the
	// frozen head still does.
	if err := os.Remove(filepath.Join(dir, "go.mod")); err != nil {
		t.Fatal(err)
	}
	commitAll(t, dir, "drop go.mod")
	sc.refresh()

	if got := buildHeadFrom(t, dir, sc); got != head {
		t.Errorf("head changed after a marker file was removed:\n%s", firstDiff(head, got))
	}
	// Outside a collector the detection is live, as one-shot prompts expect.
	if live := buildHead(t, dir); strings.Contains(live, "lang=Go") {
		t.Errorf("live detection should no longer report Go:\n%s", live)
	}
}

func TestProjectLayoutOutsideGitListsTheDisk(t *testing.T) {
	dir := t.TempDir()
	writeFileAt(t, filepath.Join(dir, "notes.md"), "# notes\n")
	overview := BuildProjectOverview(dir)
	if !strings.Contains(overview, "notes.md") {
		t.Errorf("non-git directory must fall back to the disk listing: %q", overview)
	}

	// A fresh repository with nothing tracked yet falls back as well.
	gitAt(t, dir, "init", "-q")
	writeFileAt(t, filepath.Join(dir, "first.go"), "package main\n")
	overview = BuildProjectOverview(dir)
	if !strings.Contains(overview, "first.go") || !strings.Contains(overview, "notes.md") {
		t.Errorf("repository without tracked files must fall back to the disk listing: %q", overview)
	}
}

func TestVolatileRepoStateDirect(t *testing.T) {
	dir := newTrackedRepo(t)

	clean := renderRepoState(collectRepoState(dir))
	if !strings.Contains(clean, "HEAD: main@"+headShortHash(t, dir)) {
		t.Errorf("tail should carry branch@sha: %q", clean)
	}
	if !strings.Contains(clean, "Uncommitted changes: none") {
		t.Errorf("clean tree should report no changes: %q", clean)
	}

	writeFileAt(t, filepath.Join(dir, "README.md"), "# dirty\n")
	writeFileAt(t, filepath.Join(dir, "untracked.go"), "package main\n")
	dirty := renderRepoState(collectRepoState(dir))
	if !strings.Contains(dirty, " M README.md") || !strings.Contains(dirty, "?? untracked.go") {
		t.Errorf("tail should list the dirty and the untracked file: %q", dirty)
	}
	// Deterministic for unchanged state: the tail mechanism compares text to
	// decide whether to re-attach.
	if again := renderRepoState(collectRepoState(dir)); again != dirty {
		t.Errorf("tail is not deterministic for unchanged state:\n%s\n---\n%s", dirty, again)
	}

	gitAt(t, dir, "checkout", "-q", "-b", "feature/y")
	if switched := renderRepoState(collectRepoState(dir)); !strings.Contains(switched, "HEAD: feature/y@") {
		t.Errorf("tail should follow the branch switch: %q", switched)
	}

	if got := renderRepoState(collectRepoState(t.TempDir())); got != "" {
		t.Errorf("non-repository should render no repo state, got %q", got)
	}
}

func TestStableGitStatus(t *testing.T) {
	dir := newTrackedRepo(t)
	if stableGitStatus(dir, "") != stableGitRepoMarker {
		t.Errorf("a repository should resolve to the stable marker even without a summary")
	}
	if stableGitStatus(dir, "on branch main, 2 uncommitted file(s)") != stableGitRepoMarker {
		t.Errorf("the live summary must be replaced by the stable marker")
	}
	if got := stableGitStatus(t.TempDir(), ""); got != "" {
		t.Errorf("non-repository should render no git line, got %q", got)
	}
}
