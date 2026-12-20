package tool

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/subagent"
)

func deliveryGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_PAGER=cat", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func deliveryGitOK(dir string, args ...string) (bool, string) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_PAGER=cat")
	out, err := cmd.CombinedOutput()
	return err == nil, strings.TrimSpace(string(out))
}

func TestAutoCommitAgentWorktreeCommitsDirtyTree(t *testing.T) {
	repo := initTestGitRepo(t)
	ctx := context.Background()
	wt, branch, err := createAgentWorktree(ctx, repo, "sa-delivery")
	if err != nil {
		t.Fatalf("createAgentWorktree: %v", err)
	}

	if err := os.WriteFile(filepath.Join(wt, "work.txt"), []byte("subagent output\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := autoCommitAgentWorktree(ctx, "sa-delivery", wt, "Fix the flaky test\nwith extra detail"); err != nil {
		t.Fatalf("autoCommitAgentWorktree: %v", err)
	}

	if out := deliveryGit(t, wt, "status", "--porcelain"); out != "" {
		t.Fatalf("worktree still dirty after auto-commit:\n%s", out)
	}
	subject := deliveryGit(t, wt, "log", "-1", "--format=%s")
	if want := "subagent sa-delivery: Fix the flaky test"; subject != want {
		t.Fatalf("commit subject = %q, want %q", subject, want)
	}
	files := deliveryGit(t, wt, "ls-tree", "--name-only", "HEAD")
	if !strings.Contains(files, "work.txt") {
		t.Fatalf("delivered commit does not contain work.txt:\n%s", files)
	}
	// The worktree branch must have advanced past the parent base so
	// merge_worktree has something to merge.
	if parentHead, branchHead := deliveryGit(t, repo, "rev-parse", "HEAD"), deliveryGit(t, repo, "rev-parse", branch); parentHead == branchHead {
		t.Fatalf("branch %s did not advance past the parent HEAD %s", branch, parentHead)
	}
}

func TestAutoCommitAgentWorktreeCleanIsNoOp(t *testing.T) {
	repo := initTestGitRepo(t)
	ctx := context.Background()
	wt, _, err := createAgentWorktree(ctx, repo, "sa-clean")
	if err != nil {
		t.Fatalf("createAgentWorktree: %v", err)
	}

	before := deliveryGit(t, wt, "rev-parse", "HEAD")
	if err := autoCommitAgentWorktree(ctx, "sa-clean", wt, "nothing to deliver"); err != nil {
		t.Fatalf("autoCommitAgentWorktree on clean tree: %v", err)
	}
	after := deliveryGit(t, wt, "rev-parse", "HEAD")
	if before != after {
		t.Fatalf("clean worktree produced a commit: %s -> %s", before, after)
	}
}

func TestAutoCommitAgentWorktreeFailureLeavesDirty(t *testing.T) {
	repo := initTestGitRepo(t)
	ctx := context.Background()
	wt, _, err := createAgentWorktree(ctx, repo, "sa-fail")
	if err != nil {
		t.Fatalf("createAgentWorktree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt, "dirty.txt"), []byte("x\n"), 0644); err != nil {
		t.Fatal(err)
	}
	before := deliveryGit(t, wt, "rev-parse", "HEAD")

	gitDir := deliveryGit(t, wt, "rev-parse", "--absolute-git-dir")
	if err := os.Chmod(gitDir, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(gitDir, 0755) })

	err = autoCommitAgentWorktree(ctx, "sa-fail", wt, "cannot commit")
	if err == nil {
		t.Fatal("expected auto-commit to fail on a read-only git dir")
	}
	if err := os.Chmod(gitDir, 0755); err != nil {
		t.Fatal(err)
	}

	if after := deliveryGit(t, wt, "rev-parse", "HEAD"); after != before {
		t.Fatalf("failed auto-commit must not create a commit: %s -> %s", before, after)
	}
	if ok, status := deliveryGitOK(wt, "status", "--porcelain"); !ok || status == "" {
		t.Fatalf("failed auto-commit must leave the worktree dirty, status=%q", status)
	}
}

func TestAutoCommitAgentWorktreeDeliversToMergeWorktree(t *testing.T) {
	repo := initTestGitRepo(t)
	ctx := context.Background()
	wt, _, err := createAgentWorktree(ctx, repo, "sa-merge")
	if err != nil {
		t.Fatalf("createAgentWorktree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt, "delivered.txt"), []byte("delivered\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := autoCommitAgentWorktree(ctx, "sa-merge", wt, "deliver changes"); err != nil {
		t.Fatalf("autoCommitAgentWorktree: %v", err)
	}

	// The parent tree must be clean for merge_worktree; the worktree lives
	// under .ggcode/worktrees/ inside it. (initTestGitRepo disables the git
	// template dir, so .git/info does not exist yet.)
	infoDir := filepath.Join(repo, ".git", "info")
	if err := os.MkdirAll(infoDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(infoDir, "exclude"), []byte(".ggcode/\n"), 0644); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(map[string]string{"worktree": wt, "action": "merge", "description": "d"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := MergeWorktree{WorkingDir: repo}.Execute(ctx, payload)
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("merge_worktree failed after auto-commit: %s", res.Content)
	}
	if _, err := os.Stat(filepath.Join(repo, "delivered.txt")); err != nil {
		t.Fatalf("auto-committed change was not delivered to the parent tree: %v", err)
	}
}

func TestResolveWorktreeBasePrefersParentHEAD(t *testing.T) {
	repo := initTestGitRepo(t)
	deliveryGit(t, repo, "checkout", "-qb", "feature/local")
	if err := os.WriteFile(filepath.Join(repo, "local.txt"), []byte("local\n"), 0644); err != nil {
		t.Fatal(err)
	}
	deliveryGit(t, repo, "add", "-A")
	deliveryGit(t, repo, "commit", "-qm", "local commit only")
	localHead := deliveryGit(t, repo, "rev-parse", "HEAD")
	base, note := resolveWorktreeBase(context.Background(), repo)
	if base != localHead {
		t.Fatalf("base = %s, want parent HEAD %s", base, localHead)
	}
	if !strings.Contains(note, "Base: HEAD") {
		t.Fatalf("note must name HEAD as the base, got %q", note)
	}
	if strings.Contains(note, "Warning:") {
		t.Fatalf("a resolvable HEAD must not warn, got %q", note)
	}
}

func TestResolveWorktreeBaseFallsBackToOriginMainWithoutHEAD(t *testing.T) {
	repo := initTestGitRepo(t)
	seedHead := deliveryGit(t, repo, "rev-parse", "HEAD")
	// Keep the objects, give the repo an origin/main ref and point HEAD at
	// an unborn branch: rev-parse HEAD fails exactly like a fresh clone
	// that was never checked out.
	deliveryGit(t, repo, "update-ref", "refs/remotes/origin/main", seedHead)
	deliveryGit(t, repo, "symbolic-ref", "HEAD", "refs/heads/unborn")

	if _, err := exec.Command("git", "-C", repo, "rev-parse", "--verify", "HEAD").Output(); err == nil {
		t.Fatal("fixture invariant broken: HEAD must be unborn")
	}

	base, note := resolveWorktreeBase(context.Background(), repo)
	if base != seedHead {
		t.Fatalf("base = %s, want origin/main %s", base, seedHead)
	}
	if !strings.Contains(note, "Base: origin/main") {
		t.Fatalf("note must name origin/main, got %q", note)
	}
}

func TestAnnotateWorktreeShowsDirtyAndLastCommit(t *testing.T) {
	repo := initTestGitRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "pending.txt"), []byte("x\n"), 0644); err != nil {
		t.Fatal(err)
	}
	got := annotateWorktree("result", subagent.Snapshot{
		Worktree: repo,
		Status:   subagent.StatusCompleted,
	})
	for _, want := range []string{"Isolated worktree:", "Worktree state: uncommitted changes", "last commit:", "Delivery hint"} {
		if !strings.Contains(got, want) {
			t.Fatalf("annotation missing %q:\n%s", want, got)
		}
	}

	deliveryGit(t, repo, "add", "-A")
	deliveryGit(t, repo, "commit", "-qm", "clean up")
	got = annotateWorktree("result", subagent.Snapshot{Worktree: repo, Status: subagent.StatusCompleted})
	if !strings.Contains(got, "Worktree state: clean; last commit:") ||
		!strings.Contains(got, "clean up") {
		t.Fatalf("clean annotation must show clean + last commit:\n%s", got)
	}
	if strings.Contains(got, "Delivery hint: the worktree still has uncommitted changes") {
		t.Fatalf("clean worktree must not carry the dirty delivery hint:\n%s", got)
	}
}

func TestAnnotateWorktreeShowsDeliveryNote(t *testing.T) {
	repo := initTestGitRepo(t)
	got := annotateWorktree("result", subagent.Snapshot{
		Worktree:     repo,
		WorktreeNote: "auto-commit failed: identity missing",
	})
	if !strings.Contains(got, "Worktree delivery note: auto-commit failed: identity missing") {
		t.Fatalf("annotation must surface the delivery failure note:\n%s", got)
	}
}

func TestFormatSubAgentSnapshotShowsWorktreeState(t *testing.T) {
	repo := initTestGitRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "pending.txt"), []byte("x\n"), 0644); err != nil {
		t.Fatal(err)
	}
	out := formatSubAgentSnapshot(subagent.Snapshot{
		ID:       "sa-1",
		Status:   subagent.StatusCompleted,
		Worktree: repo,
	})
	if !strings.Contains(out, "Worktree: "+repo+" (uncommitted changes; last commit:") {
		t.Fatalf("list_agents snapshot must show worktree dirty state:\n%s", out)
	}
}
