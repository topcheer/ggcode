package tool

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func gcRun(t *testing.T, dir, payload string) Result {
	t.Helper()
	res, err := WorktreeGCTool{WorkingDir: dir}.Execute(context.Background(), json.RawMessage(payload))
	if err != nil {
		t.Fatalf("worktree_gc execute: %v", err)
	}
	if res.IsError {
		t.Fatalf("worktree_gc returned an error: %s", res.Content)
	}
	return res
}

func gcGit(t *testing.T, dir string, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "GIT_PAGER=cat",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t"), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func gcAgedEnv(hours int) []string {
	date := time.Now().Add(-time.Duration(hours) * time.Hour).Format(time.RFC3339)
	return []string{"GIT_AUTHOR_DATE=" + date, "GIT_COMMITTER_DATE=" + date}
}

// initGCAgedRepo creates a repo whose base commit is older than the GC
// threshold, so a fresh clean worktree (whose branch tip is that commit) can
// be aged with os.Chtimes and become a GC candidate.
func initGCAgedRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	gcGit(t, repo, nil, "init", "-q", "-b", "main")
	gcGit(t, repo, nil, "config", "user.email", "t@t")
	gcGit(t, repo, nil, "config", "user.name", "t")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gcGit(t, repo, nil, "add", "-A")
	gcGit(t, repo, gcAgedEnv(200), "commit", "--no-verify", "-qm", "base")
	return repo
}

func gcCreateWorktree(t *testing.T, repo, agentID string) (string, string) {
	t.Helper()
	wt, branch, err := createAgentWorktree(context.Background(), repo, agentID)
	if err != nil {
		t.Fatalf("createAgentWorktree(%s): %v", agentID, err)
	}
	return wt, branch
}

func gcAgeWorktree(t *testing.T, wt string, hours int) {
	t.Helper()
	old := time.Now().Add(-time.Duration(hours) * time.Hour)
	if err := os.Chtimes(wt, old, old); err != nil {
		t.Fatal(err)
	}
}

func TestWorktreeGCDryRunReportsWithoutDeleting(t *testing.T) {
	repo := initGCAgedRepo(t)
	wt, branch := gcCreateWorktree(t, repo, "sa-old")
	gcAgeWorktree(t, wt, 200)

	res := gcRun(t, repo, `{"description":"d"}`)
	if !strings.Contains(res.Content, "dry run") || !strings.Contains(res.Content, "older_than_hours=72") {
		t.Fatalf("defaults must be dry-run/72h:\n%s", res.Content)
	}
	if !strings.Contains(res.Content, "would remove "+wt) {
		t.Fatalf("dry run must report the removable worktree:\n%s", res.Content)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatalf("dry run deleted the worktree: %v", err)
	}
	if out := gcGit(t, repo, nil, "branch", "--list", branch); out == "" {
		t.Fatalf("dry run deleted the branch %s", branch)
	}
}

func TestWorktreeGCLiveRunRemovesWorktreeAndBranch(t *testing.T) {
	repo := initGCAgedRepo(t)
	wt, branch := gcCreateWorktree(t, repo, "sa-delete")
	gcAgeWorktree(t, wt, 200)

	res := gcRun(t, repo, `{"dry_run":false,"description":"d"}`)
	if !strings.Contains(res.Content, "removed "+wt) || !strings.Contains(res.Content, "branch "+branch+" deleted") {
		t.Fatalf("live run must report worktree+branch deletion:\n%s", res.Content)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatalf("worktree still exists after live run: %v", err)
	}
	if out := gcGit(t, repo, nil, "branch", "--list", branch); out != "" {
		t.Fatalf("branch %s still exists after live run:\n%s", branch, out)
	}
}

func TestWorktreeGCLiveRunKeepsBranchWhenIncludeBranchesFalse(t *testing.T) {
	repo := initGCAgedRepo(t)
	wt, branch := gcCreateWorktree(t, repo, "sa-branch")
	gcAgeWorktree(t, wt, 200)

	res := gcRun(t, repo, `{"dry_run":false,"include_branches":false,"description":"d"}`)
	if !strings.Contains(res.Content, "removed "+wt) || !strings.Contains(res.Content, "include_branches=false") {
		t.Fatalf("run must report the kept branch:\n%s", res.Content)
	}
	if out := gcGit(t, repo, nil, "branch", "--list", branch); out == "" {
		t.Fatalf("include_branches=false must keep branch %s", branch)
	}
}

func TestWorktreeGCSkipsRecentDirtyUnmergedAndNonAgent(t *testing.T) {
	repo := initGCAgedRepo(t)

	recent, recentBranch := gcCreateWorktree(t, repo, "sa-recent")

	dirty, dirtyBranch := gcCreateWorktree(t, repo, "sa-dirty")
	if err := os.WriteFile(filepath.Join(dirty, "pending.txt"), []byte("x\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gcAgeWorktree(t, dirty, 200)

	unmerged, unmergedBranch := gcCreateWorktree(t, repo, "sa-unmerged")
	if err := os.WriteFile(filepath.Join(unmerged, "feature.txt"), []byte("x\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gcGit(t, unmerged, nil, "add", "-A")
	gcGit(t, unmerged, gcAgedEnv(190), "commit", "--no-verify", "-qm", "unmerged work")
	gcAgeWorktree(t, unmerged, 200)

	// A non-agent worktree under the same directory must never be touched.
	scratch := filepath.Join(repo, ".ggcode", "worktrees", "scratch")
	gcGit(t, repo, nil, "worktree", "add", "-q", "-b", "scratch", scratch, "HEAD")
	gcAgeWorktree(t, scratch, 200)

	res := gcRun(t, repo, `{"dry_run":false,"description":"d"}`)

	if _, err := os.Stat(recent); err != nil {
		t.Fatalf("recent worktree was deleted: %v", err)
	}
	if !strings.Contains(res.Content, "recent") {
		t.Fatalf("report must name the recent skip:\n%s", res.Content)
	}
	if _, err := os.Stat(dirty); err != nil {
		t.Fatalf("dirty worktree was deleted: %v", err)
	}
	if !strings.Contains(res.Content, "dirty (uncommitted changes)") {
		t.Fatalf("report must name the dirty skip:\n%s", res.Content)
	}
	if _, err := os.Stat(unmerged); err != nil {
		t.Fatalf("unmerged worktree was deleted: %v", err)
	}
	if !strings.Contains(res.Content, "not merged into HEAD") {
		t.Fatalf("report must name the unmerged skip:\n%s", res.Content)
	}
	if _, err := os.Stat(scratch); err != nil {
		t.Fatalf("non-agent worktree was deleted: %v", err)
	}
	if strings.Contains(res.Content, scratch) {
		t.Fatalf("non-agent worktree must not appear in the report:\n%s", res.Content)
	}
	for _, branch := range []string{recentBranch, dirtyBranch, unmergedBranch, "scratch"} {
		if out := gcGit(t, repo, nil, "branch", "--list", branch); out == "" {
			t.Fatalf("skipped branch %s was deleted", branch)
		}
	}
}

func TestWorktreeGCSkipsCallerWorktree(t *testing.T) {
	repo := initGCAgedRepo(t)
	wt, branch := gcCreateWorktree(t, repo, "sa-current")
	gcAgeWorktree(t, wt, 200)

	res := gcRun(t, wt, `{"dry_run":false,"description":"d"}`)
	if !strings.Contains(res.Content, "current worktree") {
		t.Fatalf("report must name the current-worktree skip:\n%s", res.Content)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatalf("current worktree was deleted: %v", err)
	}
	if out := gcGit(t, repo, nil, "branch", "--list", branch); out == "" {
		t.Fatalf("current branch %s was deleted", branch)
	}
}

func TestWorktreeGCPerItemErrorDoesNotAbortBatch(t *testing.T) {
	repo := initGCAgedRepo(t)

	broken, brokenBranch := gcCreateWorktree(t, repo, "sa-broken")
	gcAgeWorktree(t, broken, 200)
	healthy, healthyBranch := gcCreateWorktree(t, repo, "sa-healthy")
	gcAgeWorktree(t, healthy, 200)

	// Make the worktree's admin dir unwritable: `git worktree remove`
	// cannot delete it, while the other candidate must still be removed.
	adminDir := gcGit(t, broken, nil, "rev-parse", "--absolute-git-dir")
	if err := os.Chmod(adminDir, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(adminDir, 0755) })

	res := gcRun(t, repo, `{"dry_run":false,"description":"d"}`)
	// git may remove the checkout but fail on the admin dir; what matters is
	// the error is reported for that item and its branch is not deleted.
	if !strings.Contains(res.Content, "error "+broken) || !strings.Contains(res.Content, "worktree remove failed") {
		t.Fatalf("report must surface the per-item error:\n%s", res.Content)
	}
	if _, err := os.Stat(healthy); !os.IsNotExist(err) {
		t.Fatalf("a per-item error aborted the batch: healthy worktree still exists (%v)", err)
	}
	if out := gcGit(t, repo, nil, "branch", "--list", healthyBranch); out != "" {
		t.Fatalf("healthy branch %s was not deleted after its worktree was removed", healthyBranch)
	}
	if out := gcGit(t, repo, nil, "branch", "--list", brokenBranch); out == "" {
		t.Fatalf("branch of the failed worktree must be kept")
	}
}

func TestWorktreeGCNonGitDir(t *testing.T) {
	res, err := WorktreeGCTool{WorkingDir: t.TempDir()}.Execute(context.Background(), json.RawMessage(`{"description":"d"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content, "not a git repository") {
		t.Fatalf("expected a not-a-git-repository error, got: %+v", res)
	}
}

func TestWorktreeGCRejectsNegativeHours(t *testing.T) {
	res, err := WorktreeGCTool{WorkingDir: t.TempDir()}.Execute(context.Background(), json.RawMessage(`{"older_than_hours":-1,"description":"d"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatalf("negative older_than_hours must be rejected, got: %s", res.Content)
	}
}
