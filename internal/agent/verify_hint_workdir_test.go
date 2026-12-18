package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/tool"
)

// A worktree (the agent's workingDir) carries its own Makefile / verify
// scripts while the process cwd is the main checkout. Script availability
// used to be checked against os.Getwd(), so `bash scripts/dev/verify-ci.sh`
// was reported unavailable and verification was skipped silently.
func TestVerifyCommandAvailabilityUsesAgentWorkingDir(t *testing.T) {
	worktree := t.TempDir()
	if err := os.MkdirAll(filepath.Join(worktree, "scripts", "dev"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktree, "Makefile"), []byte("verify-ci:\n\ttrue\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(worktree, "scripts", "dev", "verify-ci.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// the process sits in a different checkout that has no such script
	// (t.Chdir restores the package cwd: source-pin tests read files from it)
	t.Chdir(t.TempDir())

	if cmd := detectBuildSystem(worktree); cmd != "make verify-ci" {
		t.Fatalf("detectBuildSystem(worktree) = %q, want make verify-ci", cmd)
	}
	const command = "bash scripts/dev/verify-ci.sh"
	if verifyCommandAvailable(command) {
		t.Fatal("precondition: script must not be visible from the process cwd")
	}
	if !verifyCommandAvailableIn(worktree, command) {
		t.Fatal("verify script of the agent's worktree must be found when checked against workingDir")
	}
	// absolute paths keep working, flags are not scripts
	if !verifyCommandAvailableIn(worktree, "bash "+script) || !verifyCommandAvailableIn(worktree, "bash -e "+script) {
		t.Fatal("absolute script paths must remain available")
	}

	// end-to-end: executeVerifyCommand must run the worktree script instead of skipping
	a := NewAgent(&mockProvider{}, tool.NewRegistry(), "", 1)
	a.SetWorkingDir(worktree)
	res := a.executeVerifyCommand(context.Background(), command)
	if res.Skipped || !res.Passed {
		t.Fatalf("verify in worktree: skipped=%v passed=%v output=%q, want executed+passed", res.Skipped, res.Passed, res.Output)
	}
	if strings.Contains(res.Output, "tool not available") {
		t.Fatalf("verification was silently skipped: %q", res.Output)
	}
}
