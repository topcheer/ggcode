// worktree regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// ---- from zz_issue4778_test.go ----

func zz4778Git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// The default base is the parent's HEAD, so a sub-agent sees local commits
// that were never pushed (#4778 follow-up: origin/main-first hid them).
func TestIssue4778_WorktreeBasesOnParentHEAD(t *testing.T) {
	dir := t.TempDir()
	zz4778Git(t, dir, "init", "-q", "-b", "main")
	zz4778Git(t, dir, "config", "user.email", "t@t")
	zz4778Git(t, dir, "config", "user.name", "t")

	zz4778Git(t, dir, "commit", "--allow-empty", "-m", "m1")
	zz4778Git(t, dir, "checkout", "-q", "-b", "feat")
	zz4778Git(t, dir, "commit", "--allow-empty", "-m", "f1")
	featTip := zz4778Git(t, dir, "rev-parse", "HEAD")

	tool := EnterWorktree{WorkingDir: dir}
	res, err := tool.Execute(context.Background(), []byte(`{"name":"wt4778b","description":"d"}`))
	if err != nil || res.IsError {
		t.Fatalf("enter_worktree failed: %v %s", err, res.Content)
	}
	if !strings.Contains(res.Content, "Base: HEAD") {
		t.Fatalf("result must name HEAD as the base:\n%s", res.Content)
	}
	if strings.Contains(res.Content, "Warning:") {
		t.Fatalf("a resolvable HEAD must not warn:\n%s", res.Content)
	}
	branchHead := zz4778Git(t, dir, "rev-parse", "wt4778b")
	if branchHead != featTip {
		t.Fatalf("worktree must base on the parent HEAD %s, got %s", featTip, branchHead)
	}
}

// With an unborn HEAD (fresh clone, never checked out) the resolver falls
// back to local main and says so.
func TestIssue4778_FallbackToLocalMainWarns(t *testing.T) {
	dir := t.TempDir()
	zz4778Git(t, dir, "init", "-q", "-b", "main")
	zz4778Git(t, dir, "config", "user.email", "t@t")
	zz4778Git(t, dir, "config", "user.name", "t")

	zz4778Git(t, dir, "commit", "--allow-empty", "-m", "m1")
	mainTip := zz4778Git(t, dir, "rev-parse", "main")
	zz4778Git(t, dir, "symbolic-ref", "HEAD", "refs/heads/unborn")

	tool := EnterWorktree{WorkingDir: dir}
	res, err := tool.Execute(context.Background(), []byte(`{"name":"wt4778b","description":"d"}`))
	if err != nil || res.IsError {
		t.Fatalf("enter_worktree failed: %v %s", err, res.Content)
	}
	for _, want := range []string{"Warning:", "NOT origin/main", "#4778"} {
		if !strings.Contains(res.Content, want) {
			t.Fatalf("fallback note missing %q:\n%s", want, res.Content)
		}
	}
	branchHead := zz4778Git(t, dir, "rev-parse", "wt4778b")
	if branchHead != mainTip {
		t.Fatalf("worktree must base on local main %s, got %s", mainTip, branchHead)
	}
}

// An unborn HEAD with a fetched origin/main uses the remote ref.
func TestIssue4778_WorktreeBasesOnOriginMain(t *testing.T) {
	origin := t.TempDir()
	zz4778Git(t, origin, "init", "-q", "--bare", "-b", "main", origin)
	seed := t.TempDir()
	zz4778Git(t, seed, "init", "-q", "-b", "main")
	zz4778Git(t, seed, "config", "user.email", "t@t")
	zz4778Git(t, seed, "config", "user.name", "t")
	zz4778Git(t, seed, "commit", "--allow-empty", "-m", "A")
	zz4778Git(t, seed, "remote", "add", "origin", origin)
	zz4778Git(t, seed, "push", "-q", "origin", "main")
	local := t.TempDir()
	zz4778Git(t, seed, "clone", "-q", origin, local)

	zz4778Git(t, seed, "commit", "--allow-empty", "-m", "B")
	zz4778Git(t, seed, "push", "-q", "origin", "main")

	localB := zz4778Git(t, local, "ls-remote", origin, "refs/heads/main")
	remoteHash := strings.Fields(localB)
	if len(remoteHash) == 0 {
		t.Fatal("cannot resolve remote main tip")
	}
	// Force the fallback path: HEAD unborn, origin/main resolvable (fetch
	// brings the object so the ref write is valid).
	zz4778Git(t, local, "fetch", "-q", "origin", "main")
	zz4778Git(t, local, "symbolic-ref", "HEAD", "refs/heads/unborn")

	tool := EnterWorktree{WorkingDir: local}
	res, err := tool.Execute(context.Background(), []byte(`{"name":"wt4778","description":"d"}`))
	if err != nil || res.IsError {
		t.Fatalf("enter_worktree failed: %v %s", err, res.Content)
	}
	if !strings.Contains(res.Content, "Base: origin/main") {
		t.Fatalf("result must name the origin/main base:\n%s", res.Content)
	}

	branchHead := zz4778Git(t, local, "rev-parse", "wt4778")
	if branchHead != remoteHash[0] {
		t.Fatalf("worktree branch %s must equal remote main tip %v", branchHead, remoteHash)
	}
}

// ---- from zz_issue5212_test.go ----

// #5212: discard_changes=true used to silently authorize `git branch -D` on
// branches carrying unpushed commits (a completed local fix awaiting PR was
// lost that way). The flag consents to UNCOMMITTED FILE changes only; branch
// deletion now needs the dedicated force_delete_branch override.

// #5212 automated-sweeper face: trial_fork's cleanup force-removed losing
// worktrees even when they still carried UNCOMMITTED changes (the losing
// trial's last save is silently discarded). The sweeper must probe status
// and KEEP dirty worktrees, reporting them for manual recovery.

// #5212: discard_changes=true used to silently authorize `git branch -D` on
// branches carrying unpushed commits (a completed local fix awaiting PR was
// lost that way). The flag consents to UNCOMMITTED FILE changes only; branch
// deletion now needs the dedicated force_delete_branch override.
func TestIssue5212DiscardChangesKeepsUnpushedBranch(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	origin := root + "/origin.git"
	mainRepo := root + "/main"

	run := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	run("init", "--bare", "-b", "main", origin)
	run("clone", origin, mainRepo)
	run("-C", mainRepo, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "--allow-empty", "-m", "base")
	run("-C", mainRepo, "push", "origin", "main")

	wtPath := root + "/main/.ggcode/worktrees/wt-5201"
	run("-C", mainRepo, "worktree", "add", "-b", "wt-5201", wtPath, "main")
	run("-C", wtPath, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "--allow-empty", "-m", "local fix awaiting PR")

	tw := ExitWorktree{WorkingDir: wtPath}
	input := func(discard, force bool) json.RawMessage {
		return json.RawMessage(`{"action":"remove","description":"t","discard_changes":` +
			boolStr(discard) + `,"force_delete_branch":` + boolStr(force) + `}`)
	}

	res, err := tw.Execute(ctx, input(true, false))
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected error result: %s", res.Content)
	}
	if branchGone(t, mainRepo, "wt-5201") {
		t.Fatalf("BUG #5212: discard_changes=true silently deleted branch with unpushed commits")
	}
	if !allContained(res.Content, "branch kept", "tip SHAs:") {
		t.Fatalf("keep result missing evidence: %s", res.Content)
	}

	run("-C", mainRepo, "worktree", "add", wtPath, "wt-5201")
	res, err = tw.Execute(ctx, input(true, true))
	if err != nil {
		t.Fatalf("execute(force): %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected error result (force): %s", res.Content)
	}
	if !branchGone(t, mainRepo, "wt-5201") {
		t.Fatalf("force_delete_branch=true did not delete the branch")
	}
	if !allContained(res.Content, "WARNING", "force-deleted branch", "tip SHAs:") {
		t.Fatalf("force result missing SHA evidence: %s", res.Content)
	}
}

func allContained(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func branchGone(t *testing.T, repo, branch string) bool {
	t.Helper()
	out, err := exec.Command("git", "-C", repo, "rev-parse", "--verify", "--quiet", branch).Output()
	if err != nil {
		return true
	}
	return len(out) == 0
}

// #5212 automated-sweeper face: trial_fork's cleanup force-removed losing
// worktrees even when they still carried UNCOMMITTED changes (the losing
// trial's last save is silently discarded). The sweeper must probe status
// and KEEP dirty worktrees, reporting them for manual recovery.
func TestIssue5212TrialForkCleanupKeepsDirtyWorktree(t *testing.T) {
	root := t.TempDir()
	mainRepo := root + "/main"
	run := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main", mainRepo)
	run("-C", mainRepo, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "--allow-empty", "-m", "base")
	cleanWt := root + "/wt-clean"
	dirtyWt := root + "/wt-dirty"
	run("-C", mainRepo, "worktree", "add", "-q", "-b", "trial/clean", cleanWt, "main")
	run("-C", mainRepo, "worktree", "add", "-q", "-b", "trial/dirty", dirtyWt, "main")
	if err := os.WriteFile(dirtyWt+"/wip.txt", []byte("uncommitted work"), 0o644); err != nil {
		t.Fatal(err)
	}

	tf := TrialForkTool{}
	kept := tf.cleanupWorktrees(mainRepo, []string{cleanWt, dirtyWt})

	if len(kept) != 1 || kept[0] != dirtyWt {
		t.Fatalf("dirty worktree must be kept, got %v", kept)
	}
	if _, err := os.Stat(cleanWt); !os.IsNotExist(err) {
		t.Errorf("clean worktree must be removed, still present: %v", err)
	}
	if _, err := os.Stat(dirtyWt + "/wip.txt"); err != nil {
		t.Fatalf("BUG #5212: uncommitted work was silently discarded: %v", err)
	}

}
