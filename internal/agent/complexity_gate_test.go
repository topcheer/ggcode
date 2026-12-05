package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestGitBaselineMetrics_TrackedFile exercises the real git baseline path
// against this repository: the gate's own source file is tracked, so a
// baseline must be available and non-empty. The baseline is read from the
// committed (HEAD) version of the file, so the anchor must be a function
// that is part of the gate's own API rather than one that may be removed.
func TestGitBaselineMetrics_TrackedFile(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	absPath := filepath.Join(wd, "complexity_gate.go")
	baseline, ok := gitBaselineMetrics(absPath, wd)
	if !ok {
		t.Fatal("expected baseline to be available for a tracked file in a git repo")
	}
	if len(baseline) == 0 {
		t.Fatal("expected non-empty baseline for complexity_gate.go")
	}
	found := false
	for name := range baseline {
		if strings.Contains(name, "gitBaselineMetrics") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected gitBaselineMetrics in baseline, have %d functions: %v", len(baseline), baseline)
	}
}

// TestGitBaselineMetrics_RepoMetadataEdge checks that the "exists on disk but
// not in HEAD" wording used to classify untracked files matches reality for a
// genuinely untracked temp file inside a git repo.
func TestGitBaselineMetrics_UntrackedFileInRepo(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	untracked := filepath.Join(wd, "zz_tmp_untracked_gate_fixture.go")
	if err := os.WriteFile(untracked, []byte("package agent\n"), 0644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(untracked)

	baseline, ok := gitBaselineMetrics(untracked, wd)
	if !ok {
		t.Fatal("expected available (empty) baseline for untracked file, got unavailable")
	}
	if len(baseline) != 0 {
		t.Fatalf("expected empty baseline for untracked file, got %d funcs", len(baseline))
	}
}

// --- helpers ---

// TestComplexityGate_NewRegressionInOtherFileStillFires covers #1202 defect 2:
// the old global one-shot fired flag suppressed ALL later advisories; the
// per-function dedup must let a new regression in a different file fire.

// TestComplexityGate_GeneratedFilesSkipped covers #1202 defect 3: advisories
// must not fire for generated code (.pb.go suffix and "Code generated" marker).

// TestComplexityGate_LengthOnlyHotspotDetected covers #1202 defect 4: a
// long-but-simple function (complexity far below the threshold, length > 120)
// must be detected now that the analyze threshold no longer pre-filters it out.

// injectComplexityBaseline swaps the gate's baseline resolver for a test fake.

// complexGateSample writes a complexity-25 function into name and returns its
// content (for baseline comparisons).

// writeComplexFunc writes a Go file containing a complexity-25 function.

// TestComplexityGate_NewRegressionInOtherFileStillFires covers #1202 defect 2:
// the old global one-shot fired flag suppressed ALL later advisories; the
// per-function dedup must let a new regression in a different file fire.

// TestComplexityGate_GeneratedFilesSkipped covers #1202 defect 3: advisories
// must not fire for generated code (.pb.go suffix and "Code generated" marker).

// TestComplexityGate_LengthOnlyHotspotDetected covers #1202 defect 4: a
// long-but-simple function (complexity far below the threshold, length > 120)
// must be detected now that the analyze threshold no longer pre-filters it out.

// TestComplexityGate_LegacyHotspotNotBlamed covers #1202 defect 1: a hotspot
// unchanged relative to its baseline (pre-existing legacy code the agent did
// not touch) must NOT be reported.

// TestComplexityGate_WorsenedHotspotReported ensures the baseline comparison
// still catches a function the agent made worse.
