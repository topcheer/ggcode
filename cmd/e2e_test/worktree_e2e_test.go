//go:build integration

package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/tool"
)

func TestIntegration_WorktreeCreateAndVerify(t *testing.T) {
	dir := initE2EGitRepo(t)

	enterTool := tool.EnterWorktree{WorkingDir: dir}
	result, err := enterTool.Execute(context.Background(), json.RawMessage(`{"name":"feat-test"}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("enter_worktree failed: %s", result.Content)
	}

	wtPath := filepath.Join(dir, ".ggcode", "worktrees", "feat-test")
	realWant, _ := filepath.EvalSymlinks(wtPath)
	realGot, _ := filepath.EvalSymlinks(result.SuggestedWorkingDir)
	if realGot != realWant {
		t.Errorf("SuggestedWorkingDir = %q, want %q", result.SuggestedWorkingDir, wtPath)
	}

	cmd := exec.Command("git", "branch", "--list", "feat-test")
	cmd.Dir = dir
	out, _ := cmd.Output()
	if !strings.Contains(string(out), "feat-test") {
		t.Errorf("branch 'feat-test' not found: %s", string(out))
	}

	info, err := os.Stat(wtPath)
	if err != nil {
		t.Fatalf("worktree directory does not exist: %v", err)
	}
	if !info.IsDir() {
		t.Error("worktree path is not a directory")
	}

	exec.Command("git", "worktree", "remove", "--force", wtPath).Run()
}

func TestIntegration_WorktreeWriteInWorktree(t *testing.T) {
	dir := initE2EGitRepo(t)

	enterTool := tool.EnterWorktree{WorkingDir: dir}
	result, err := enterTool.Execute(context.Background(), json.RawMessage(`{"name":"write-test"}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("enter_worktree failed: %s", result.Content)
	}

	wtPath := result.SuggestedWorkingDir
	defer exec.Command("git", "worktree", "remove", "--force", wtPath).Run()

	sandbox := func(string) bool { return true }
	writeTool := tool.WriteFile{SandboxCheck: sandbox}

	newFile := filepath.Join(wtPath, "new_feature.go")
	writeResult, err := writeTool.Execute(context.Background(), json.RawMessage(
		fmt.Sprintf(`{"path":%q,"content":"package main\n"}`, newFile),
	))
	if err != nil {
		t.Fatal(err)
	}
	if writeResult.IsError {
		t.Fatalf("write_file failed: %s", writeResult.Content)
	}

	if _, err := os.Stat(newFile); err != nil {
		t.Fatalf("file not created in worktree: %v", err)
	}

	mainFile := filepath.Join(dir, "new_feature.go")
	if _, err := os.Stat(mainFile); !os.IsNotExist(err) {
		t.Error("file should NOT exist in main working tree")
	}

	cmd := exec.Command("git", "status", "--porcelain")
	cmd.Dir = wtPath
	out, _ := cmd.Output()
	if !strings.Contains(string(out), "new_feature.go") {
		t.Errorf("git status in worktree should show new file: %s", string(out))
	}

	cmd = exec.Command("git", "status", "--porcelain")
	cmd.Dir = dir
	out, _ = cmd.Output()
	if strings.Contains(string(out), "new_feature.go") {
		t.Errorf("git status in main repo should NOT show worktree file: %s", string(out))
	}
}

func TestIntegration_WorktreeRoundTripRemove(t *testing.T) {
	dir := initE2EGitRepo(t)

	enterTool := tool.EnterWorktree{WorkingDir: dir}
	result, _ := enterTool.Execute(context.Background(), json.RawMessage(`{"name":"roundtrip"}`))
	if result.IsError {
		t.Fatalf("enter failed: %s", result.Content)
	}
	wtPath := result.SuggestedWorkingDir

	sandbox := func(string) bool { return true }
	writeTool := tool.WriteFile{SandboxCheck: sandbox}
	writeTool.Execute(context.Background(), json.RawMessage(
		fmt.Sprintf(`{"path":%q,"content":"test"}`, filepath.Join(wtPath, "test.txt")),
	))

	exitTool := tool.ExitWorktree{WorkingDir: wtPath}
	result, _ = exitTool.Execute(context.Background(), json.RawMessage(`{"action":"remove","discard_changes":true}`))
	if result.IsError {
		t.Fatalf("exit remove failed: %s", result.Content)
	}

	realDir, _ := filepath.EvalSymlinks(dir)
	if result.SuggestedWorkingDir != realDir {
		t.Errorf("SuggestedWorkingDir after remove = %q, want %q", result.SuggestedWorkingDir, realDir)
	}

	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Error("worktree directory should be removed")
	}

	cmd := exec.Command("git", "worktree", "list")
	cmd.Dir = dir
	out, _ := cmd.Output()
	if strings.Contains(string(out), "roundtrip") {
		t.Errorf("worktree should not appear in worktree list: %s", string(out))
	}
}

func TestIntegration_WorktreeKeepPreserves(t *testing.T) {
	dir := initE2EGitRepo(t)

	enterTool := tool.EnterWorktree{WorkingDir: dir}
	result, _ := enterTool.Execute(context.Background(), json.RawMessage(`{"name":"keep-me"}`))
	if result.IsError {
		t.Fatalf("enter failed: %s", result.Content)
	}
	wtPath := result.SuggestedWorkingDir

	exitTool := tool.ExitWorktree{WorkingDir: wtPath}
	result, _ = exitTool.Execute(context.Background(), json.RawMessage(`{"action":"keep"}`))
	if result.IsError {
		t.Fatalf("exit keep failed: %s", result.Content)
	}

	if _, err := os.Stat(wtPath); os.IsNotExist(err) {
		t.Error("worktree should still exist after keep")
	}

	exec.Command("git", "worktree", "remove", "--force", wtPath).Run()
}
