// lock regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tmux

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---- from issue1313_test.go ----

func TestIssue1313_LockBlocksSecondAcquirer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tmux-panes.json")

	unlock1, err := lockTmuxStore(path)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}

	acquired := make(chan struct{})
	go func() {
		unlock2, err := lockTmuxStore(path)
		if err != nil {
			t.Errorf("second acquire: %v", err)
			return
		}
		close(acquired)
		unlock2()
	}()

	select {
	case <-acquired:
		t.Fatal("#1313: second lock acquired while first still held - mutual exclusion broken")
	case <-time.After(150 * time.Millisecond):
	}

	unlock1()

	select {
	case <-acquired:
	case <-time.After(3 * time.Second):
		t.Fatal("second lock never acquired after release (deadlock)")
	}
}

func TestIssue1313_SaveKeepsWorkspaceEntries(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tmux-panes.json")

	panesA := []Pane{{ID: "%1", Workspace: "wsA", Command: "a"}}
	panesB := []Pane{{ID: "%2", Workspace: "wsB", Command: "b"}}

	if err := saveWorkspaceState(path, "wsA", panesA, nil); err != nil {
		t.Fatalf("save wsA: %v", err)
	}
	if err := saveWorkspaceState(path, "wsB", panesB, nil); err != nil {
		t.Fatalf("save wsB: %v", err)
	}

	gotA, _, err := loadWorkspaceState(path, "wsA")
	if err != nil || len(gotA) != 1 {
		t.Fatalf("wsA lost after wsB save: panes=%v err=%v", gotA, err)
	}
	gotB, _, err := loadWorkspaceState(path, "wsB")
	if err != nil || len(gotB) != 1 {
		t.Fatalf("wsB missing: panes=%v err=%v", gotB, err)
	}

	if _, err := os.Stat(path + ".tmp"); err == nil {
		t.Fatal("fixed-name .tmp left behind")
	}
}

// ---- from zz_issue4372_4373_test.go ----

func TestIssue4372ListPaneIDsPassesAllServerFlag(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "fake-tmux")
	argvFile := filepath.Join(dir, "argv")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"" + argvFile + "\"\nprintf '%%0\\n%%1\\n'\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Skipf("shell-script fake binary: %v", err)
	}
	c := &Client{bin: fake}

	ids, err := c.ListPaneIDs(context.Background())
	if err != nil {
		t.Fatalf("ListPaneIDs: %v", err)
	}
	if len(ids) != 2 || ids["%0"] == struct{}{} == false || ids["%1"] == struct{}{} == false {
		t.Fatalf("expected ids %%0 and %%1, got %v", ids)
	}

	raw, err := os.ReadFile(argvFile)
	if err != nil {
		t.Fatalf("fake tmux was never invoked: %v", err)
	}
	argv := strings.Fields(string(raw))
	hasAll := false
	for _, a := range argv {
		if a == "-a" {
			hasAll = true
		}
	}
	if !hasAll {
		t.Fatalf("list-panes invoked without -a (argv=%q) - panes in other windows would be marked stale (#4372)", argv)
	}
}

func TestIssue4373SaveCreatesStoreDirBeforeLock(t *testing.T) {

	root := t.TempDir()
	path := filepath.Join(root, "deep", "nested", "tmux-panes.json")
	panes := []Pane{{ID: "%0", Workspace: "ws"}}
	if err := saveWorkspaceState(path, "ws", panes, nil); err != nil {
		t.Fatalf("first save into fresh directory failed (#4373): %v", err)
	}

	if _, _, err := loadWorkspaceState(path, "ws"); err != nil {
		t.Fatalf("load after fresh save: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("store file missing after save: %v", err)
	}
}
