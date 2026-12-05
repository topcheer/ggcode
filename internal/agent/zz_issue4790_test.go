package agent

import (
	"os/exec"
	"testing"
)

func gitAvailable() bool {
	_, err := exec.LookPath("git")
	return err == nil
}

// Outside a ggcode worktree the refresh must be a no-op so legacy behavior is
// preserved exactly.
func TestIssue4790NonWorktreeNoProvenance(t *testing.T) {
	if !gitAvailable() {
		t.Skip("git not available")
	}
	dir := t.TempDir()

	g := newCompanionGuardState()
	g.refreshProvenance(dir)
	if len(g.selfAuthored) != 0 || g.base != "" {
		t.Fatalf("expected no provenance outside a worktree, got base=%q selfAuthored=%v", g.base, g.selfAuthored)
	}
}

// issue4790WorktreeFixture creates a git repo with committed src+test, then a
// ggcode-style worktree branch carrying a NEW test file for a later source
// edit — the S-20 stale-provenance scenario.

// Control: a PRE-EXISTING companion test (committed on main, unchanged on the
// branch) must still be reported when only the source is edited this run.

// Untracked (not yet committed) self-authored tests must also be forgiven.

// Control: a PRE-EXISTING companion test (committed on main, unchanged on the
// branch) must still be reported when only the source is edited this run.

// Untracked (not yet committed) self-authored tests must also be forgiven.

// Pre-fix pin: companion test authored earlier in the worktree flow (already
// committed on the branch) is reported as "not updated" — stale tracking state.
