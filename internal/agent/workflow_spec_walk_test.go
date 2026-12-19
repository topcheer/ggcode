package agent

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// globFreshOnDisk used to walk the whole tree once per requirement of every
// guarded command and once more per probed step. A 10k-file tree with N
// guarded commands is now walked once per round: the fresh-file snapshot is
// reused until a tool call runs (disk generation) or wfSnapshotTTL passes.
func TestWorkflowFreshSnapshotWalksOncePerRound(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 100; i++ {
		dir := filepath.Join(root, fmt.Sprintf("pkg%02d", i))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for j := 0; j < 100; j++ {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%02d.go", j)), []byte("package p\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	e := &workflowEngine{
		loadDir:   filepath.Join(root, ".ggcode"),
		startedAt: time.Now(),
		loaded:    true,
		steps: map[string]WorkflowStep{
			"gen":     {ID: "gen", Mode: "block", OnCommands: []string{"make gen"}, ArtifactGlob: "gen/*.txt"},
			"lint":    {ID: "lint", Mode: "block", OnCommands: []string{"make lint"}, ArtifactGlob: "lint/*.txt"},
			"release": {ID: "release", Mode: "block", OnCommands: []string{"git push*", "make deploy", "kubectl apply*"}, Requires: []string{"gen", "lint"}},
		},
		order: []string{"gen", "lint", "release"},
	}
	// A fresh artifact for gen, written after the run started.
	mustWriteTreeCR(t, root, "gen/out.txt", "generated\n")

	walks := 0
	e.walkDir = func(root string, fn fs.WalkDirFunc) error {
		walks++
		return filepath.WalkDir(root, fn)
	}
	check := func(cmd string) *WorkflowViolation {
		t.Helper()
		args, _ := json.Marshal(map[string]string{"command": cmd})
		return e.checkPreconditions("run_command", args)
	}

	// One round, three guarded commands: each check grounds both requirements.
	for _, cmd := range []string{"git push origin main", "make deploy", "kubectl apply -f k8s"} {
		if v := check(cmd); v == nil || v.Missing != "lint" {
			t.Fatalf("%s: want a lint violation, got %+v", cmd, v)
		}
	}
	if walks != 1 {
		t.Fatalf("three guarded commands walked the 10k-file tree %d times, want 1", walks)
	}
	if !e.isComplete("gen") {
		t.Fatal("fresh gen/out.txt must ground the gen step")
	}
	if e.isComplete("lint") {
		t.Fatal("lint has no artifact and must stay outstanding")
	}

	// Post-command round: the generation moved, the probe of the outstanding
	// step walks once and the second probe in the same round reuses it.
	e.bumpDiskGen()
	walks = 0
	e.probeArtifactsOnDisk()
	e.probeArtifactsOnDisk()
	if walks != 1 {
		t.Fatalf("post-command probe walked %d times in one round, want 1", walks)
	}

	// Next round after a tool call produced the missing artifact: a fresh
	// walk sees it, and a same-round re-check does not walk again.
	e.bumpDiskGen()
	mustWriteTreeCR(t, root, "lint/out.txt", "linted\n")
	walks = 0
	if !e.groundIfFresh("lint") {
		t.Fatal("fresh lint/out.txt must ground the lint step after the generation moved")
	}
	if e.groundIfFresh("lint") != true || walks != 1 {
		t.Fatalf("second grounding in the round: walks=%d want 1", walks)
	}
	if v := check("git push origin main"); v != nil {
		t.Fatalf("both requirements grounded: push must pass, got %+v", v)
	}
}
