// board regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package swarm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/task"
)

// ---- from zz_board_quarantine_4363_test.go ----

func TestZZBoardCorruptQuarantine(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	teamID := "quarantine-team"
	path := newBoardTestManager(t).boardPersistPath(teamID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	original := "definitely-not-a-board-payload"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatalf("seed corrupt board: %v", err)
	}

	tm := newBoardTestManager(t).loadTeamBoard(teamID)
	if tm == nil {
		t.Fatal("loadTeamBoard must return a usable empty manager")
	}
	if got := len(tm.List()); got != 0 {
		t.Fatalf("corrupt board must load as empty, got %d tasks", got)
	}

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("corrupt board must be renamed away from live path, stat err=%v", err)
	}

	quarantined, err := filepath.Glob(path + ".corrupt-*")
	if err != nil || len(quarantined) != 1 {
		t.Fatalf("expected exactly one quarantine file, got %v (err=%v)", quarantined, err)
	}
	saved, err := os.ReadFile(quarantined[0])
	if err != nil || string(saved) != original {
		t.Fatalf("quarantine file must preserve original content verbatim, got %q (err=%v)", saved, err)
	}
}

func TestZZDepFindingsSkipKeepsLaterSmallEntries(t *testing.T) {
	_, board, _ := newClaimHarness(t)
	completed := task.StatusCompleted

	var depIDs []string

	for i := 0; i < 5; i++ {
		dep := board.Create("big-dep", "d", "", nil)
		if _, err := board.Update(dep.ID, task.UpdateOptions{
			Status:   &completed,
			Metadata: map[string]string{resultMetaKey: strings.Repeat("f", 780)},
		}); err != nil {
			t.Fatalf("big dep %d: %v", i, err)
		}
		depIDs = append(depIDs, dep.ID)
	}

	big6 := board.Create("over-budget-dep", "d", "", nil)
	if _, err := board.Update(big6.ID, task.UpdateOptions{
		Status:   &completed,
		Metadata: map[string]string{resultMetaKey: strings.Repeat("g", 780)},
	}); err != nil {
		t.Fatalf("over-budget dep: %v", err)
	}
	depIDs = append(depIDs, big6.ID)

	tail := board.Create("tail-dep", "d", "", nil)
	if _, err := board.Update(tail.ID, task.UpdateOptions{
		Status:   &completed,
		Metadata: map[string]string{resultMetaKey: "tiny tail finding"},
	}); err != nil {
		t.Fatalf("tail dep: %v", err)
	}
	depIDs = append(depIDs, tail.ID)

	main := board.Create("claim me", "d", "", nil)
	if _, err := board.Update(main.ID, task.UpdateOptions{AddBlockedBy: depIDs}); err != nil {
		t.Fatalf("wire deps: %v", err)
	}
	tk, ok := board.Get(main.ID)
	if !ok {
		t.Fatal("main task missing")
	}

	out := depFindingsPrompt(board, tk)
	if !strings.Contains(out, "tiny tail finding") {
		t.Fatalf("later small entry must survive an over-budget skip, got:\n%.200s", out)
	}
	if strings.Contains(out, "gggggg") {
		t.Fatalf("over-budget entry itself must still be skipped")
	}
}

// ---- from zz_board_root_test.go ----

// #5540 + #5829: team IDs are random per Manager (team-<6hex>), so two
// Managers can never mint the same team; combined with the BoardRoot
// override, boards are fully isolated on disk. Production default (empty
// BoardRoot) keeps the shared config-dir path.
func TestBoardRootIsolatesDeterministicTeams(t *testing.T) {
	rootA := t.TempDir()
	rootB := t.TempDir()

	mA := newBoardTestManager(t)
	mA.BoardRoot = rootA
	mB := newBoardTestManager(t)
	mB.BoardRoot = rootB

	teamA := mA.CreateTeam("test", "leader")
	teamB := mB.CreateTeam("test", "leader")
	if teamA.ID == teamB.ID {
		t.Fatalf("random team IDs must differ across managers, got %s twice", teamA.ID)
	}

	// Different IDs (and roots): each writes its own board file.
	tmA, errA := mA.EnsureTaskManager(teamA.ID)
	if errA != nil {
		t.Fatalf("ensure A: %v", errA)
	}
	tmB, errB := mB.EnsureTaskManager(teamB.ID)
	if errB != nil {
		t.Fatalf("ensure B: %v", errB)
	}
	mA.persistTeamBoardNow(teamA.ID, tmA)
	mB.persistTeamBoardNow(teamB.ID, tmB)

	if mA.boardPersistPath(teamA.ID) == mB.boardPersistPath(teamB.ID) {
		t.Fatal("same team id under different BoardRoots must map to different paths")
	}
	if got := mA.boardPersistPath(teamA.ID); !strings.HasPrefix(got, rootA) {
		t.Fatalf("manager A board path must live under rootA, got %s", got)
	}
	if got := mB.boardPersistPath(teamB.ID); !strings.HasPrefix(got, rootB) {
		t.Fatalf("manager B board path must live under rootB, got %s", got)
	}

	// Production default: empty BoardRoot keeps the legacy config-dir path.
	mDef := newBoardTestManager(t)
	if def := mDef.boardPersistPath("team-x"); def == "" || strings.HasPrefix(def, rootA) || strings.HasPrefix(def, rootB) {
		t.Fatalf("default root must be the config dir, got %s", def)
	}
}
