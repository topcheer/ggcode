package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
)

// The shared per-session hooks (tui2_host_hooks.go) keep the home shell's
// exact behaviour: /commit and /review refuse outside a repository or with
// nothing to act on, and build their prompt from the workspace's git state.
func gitInit(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.email", "t@example.com"}, {"config", "user.name", "t"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
}

func TestOpenTUICommitPromptReadsTheWorkspace(t *testing.T) {
	notRepo := t.TempDir()
	if _, err := openTUICommitPrompt(notRepo, false, ""); err == nil || err.Error() != "not a git repository" {
		t.Fatalf("outside a repository /commit must refuse, got %v", err)
	}
	repo := t.TempDir()
	gitInit(t, repo)
	if _, err := openTUICommitPrompt(repo, false, ""); err == nil || err.Error() != "nothing to commit: working tree clean" {
		t.Fatalf("a clean tree /commit must refuse, got %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	staged := exec.Command("git", "add", "a.go")
	staged.Dir = repo
	if out, err := staged.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v: %s", err, out)
	}
	prompt, err := openTUICommitPrompt(repo, true, "feat: add a")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Create a git commit", "This is an --amend", "User-specified commit message:\nfeat: add a", "Staged --stat:", "Staged diff:"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("commit prompt lacks %q:\n%s", want, prompt)
		}
	}
}

func TestOpenTUIReviewPromptReadsTheWorkingTree(t *testing.T) {
	if _, err := openTUIReviewPrompt(t.TempDir()); err == nil || err.Error() != "not a git repository" {
		t.Fatalf("outside a repository /review must refuse, got %v", err)
	}
	repo := t.TempDir()
	gitInit(t, repo)
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	add := exec.Command("git", "add", "a.go")
	add.Dir = repo
	if out, err := add.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v: %s", err, out)
	}
	cmd := exec.Command("git", "commit", "-qm", "init")
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v: %s", err, out)
	}
	if _, err := openTUIReviewPrompt(repo); err == nil || err.Error() != "no working-tree changes to review" {
		t.Fatalf("a clean tree /review must refuse, got %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("package b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prompt, err := openTUIReviewPrompt(repo)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, "Review the current working-tree changes") || !strings.Contains(prompt, "-package a") || !strings.Contains(prompt, "+package b") {
		t.Fatalf("review prompt must carry the diff:\n%s", prompt)
	}
}

// Tags persist through the store the hook was built with, and the active
// session's in-memory copy follows (the sidebar shows the new tags at once).
func TestSessionHooksTagsPersistThroughTheStore(t *testing.T) {
	home := writeTestHome(t)
	t.Setenv("HOME", home)
	store, err := session.NewJSONLStore(filepath.Join(home, ".ggcode", "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	ses := newOpenTUISession(cfg, t.TempDir())
	if err := store.Save(ses); err != nil {
		t.Fatal(err)
	}
	// Persist-eligible: a session with a user turn keeps appended meta.
	if err := store.AppendMessageToDisk(ses, provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hello"}}}); err != nil {
		t.Fatal(err)
	}
	hooks := tui2SessionHooks{cfg: cfg, store: store}
	tags, err := hooks.SessionTags()(ses.ID, []string{"#Review", "later"}, nil)
	if err != nil || strings.Join(tags, ",") != "#Review,later" {
		t.Fatalf("add: %v %v", tags, err)
	}
	tags, err = hooks.SessionTags()(ses.ID, nil, []string{"review"})
	if err != nil || len(tags) != 1 || tags[0] != "later" {
		t.Fatalf("remove must match a tag whatever its # prefix: %v %v", tags, err)
	}
	if loaded, _ := store.Load(ses.ID); loaded == nil || len(loaded.Tags) != 1 {
		t.Fatalf("tags must persist: %+v", loaded)
	}
}
