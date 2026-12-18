package tool

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func exitWtGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
		"GIT_PAGER=cat", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func exitWtCommit(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	exitWtGit(t, dir, "add", ".")
	exitWtGit(t, dir, "commit", "-q", "-m", "add "+name)
}

func exitWtBranchExists(t *testing.T, repo, branch string) bool {
	t.Helper()
	c := exec.Command("git", "rev-parse", "--verify", "-q", branch+"^{commit}")
	c.Dir = repo
	return c.Run() == nil
}

// Regression: exit_worktree remove deleted the branch named after the
// worktree DIRECTORY. A worktree checked out on feature-x under a directory
// that happens to be called like an unrelated branch (wt-a, carrying its own
// commits) got that unrelated branch deleted instead.
func TestExitWorktreeKeepsUnrelatedDirNamedBranch(t *testing.T) {
	for _, tc := range []struct {
		name        string
		detach      bool
		wantDeleted string
	}{
		{"checked out feature-x", false, "feature-x"},
		{"detached HEAD", true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := t.TempDir()
			exitWtGit(t, repo, "init", "-q", "-b", "main")
			exitWtCommit(t, repo, "a.txt", "1")

			// Unrelated branch "wt-a" carrying an orphan commit.
			tmp := filepath.Join(repo, ".ggcode", "worktrees", "tmp-wta")
			exitWtGit(t, repo, "worktree", "add", "-q", "-b", "wt-a", tmp, "main")
			exitWtCommit(t, tmp, "orphan.txt", "x")
			exitWtGit(t, repo, "worktree", "remove", tmp)

			// Worktree at .ggcode/worktrees/wt-a, checked out on feature-x.
			wt := filepath.Join(repo, ".ggcode", "worktrees", "wt-a")
			exitWtGit(t, repo, "worktree", "add", "-q", "-b", "feature-x", wt, "main")
			if tc.detach {
				exitWtGit(t, wt, "switch", "-q", "--detach")
			}

			res, err := ExitWorktree{WorkingDir: wt}.Execute(context.Background(),
				json.RawMessage(`{"action":"remove","force_delete_branch":true,"description":"probe"}`))
			if err != nil {
				t.Fatal(err)
			}
			if res.IsError {
				t.Fatalf("exit_worktree remove failed: %s", res.Content)
			}
			if !exitWtBranchExists(t, repo, "wt-a") {
				t.Errorf("BUG: unrelated branch wt-a (with its orphan commit) was deleted; result: %s", res.Content)
			}
			if got := exitWtBranchExists(t, repo, "feature-x"); got != (tc.wantDeleted == "") {
				t.Errorf("feature-x exists=%v, result: %s", got, res.Content)
			}
			if !strings.Contains(res.Content, "wt-a only shares the worktree directory name") {
				t.Errorf("result must say why wt-a was left untouched: %s", res.Content)
			}
		})
	}
}

// The creation-branch flow is unchanged: the directory-named branch is the
// one enter_worktree created when its history is contained in the worktree.
func TestExitWorktreeStillDeletesCreationBranch(t *testing.T) {
	repo := t.TempDir()
	exitWtGit(t, repo, "init", "-q", "-b", "main")
	exitWtCommit(t, repo, "a.txt", "1")
	wt := filepath.Join(repo, ".ggcode", "worktrees", "agent-z")
	exitWtGit(t, repo, "worktree", "add", "-q", "-b", "agent-z", wt, "main")
	exitWtCommit(t, wt, "b.txt", "2")
	exitWtGit(t, wt, "switch", "-q", "-c", "feature-next")

	// force_delete_branch: the #5212 orphan probe is relative to the main
	// HEAD, so the creation branch's own commit reads as orphaned even though
	// feature-next contains it.
	res, err := ExitWorktree{WorkingDir: wt}.Execute(context.Background(),
		json.RawMessage(`{"action":"remove","discard_changes":true,"force_delete_branch":true,"description":"probe"}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("exit_worktree remove failed: %s", res.Content)
	}
	if exitWtBranchExists(t, repo, "agent-z") {
		t.Errorf("creation branch agent-z should be deleted (contained in the checked-out work): %s", res.Content)
	}
	if !exitWtBranchExists(t, repo, "feature-next") {
		t.Errorf("checked-out work branch feature-next must be kept: %s", res.Content)
	}
}
