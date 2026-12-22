package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/task"
	"github.com/topcheer/ggcode/internal/tui2"
)

// The host helpers snapshot the live board onto the backend's session,
// restore it into the (process-wide) manager and keep the resume note for the
// prompt layer (audit S2#91 S3#38 S2#90).
func TestOpenTUITaskBoardHelpers(t *testing.T) {
	pol := permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.ParsePermissionMode("bypass"))
	backend := tui2.NewAgentBackend(nil, pol) // no agent: saveSession no-ops, the session is still updated
	ses := &session.Session{ID: "board-helpers", Title: "Board", Messages: nil}
	backend.AttachSession(nil, ses)

	mgr := task.NewManager()
	mgr.Create("one", "", "", nil)
	mgr.Create("two", "", "", nil)
	snapshotOpenTUITaskBoard(backend, mgr, t.TempDir())
	if len(ses.TasksJSON) == 0 || !strings.Contains(string(ses.TasksJSON), `"one"`) {
		t.Fatalf("session board after snapshot = %q", ses.TasksJSON)
	}

	fresh := task.NewManager()
	fresh.Create("stale", "", "", nil)
	restoreOpenTUITaskBoard(fresh, ses)
	if len(fresh.List()) != 2 {
		t.Fatalf("restored board = %+v", fresh.List())
	}
	// An empty snapshot (new session) clears the board.
	restoreOpenTUITaskBoard(fresh, &session.Session{ID: "new"})
	if len(fresh.List()) != 0 {
		t.Fatalf("board after restoring an empty snapshot = %+v", fresh.List())
	}
	restoreOpenTUITaskBoard(nil, ses) // no-ops
	restoreOpenTUITaskBoard(fresh, nil)

	hold := &resumeNoteHolder{}
	ses.TasksJSON = nil
	if got := reconcileOpenTUIResume(hold, ses, t.TempDir()); got != "" || hold.get() != "" {
		t.Fatalf("empty board produced note %q", got)
	}
	mgr2 := task.NewManager()
	mgr2.Create("pending", "", "", nil)
	snap, _ := mgr2.SnapshotJSON()
	ses.TasksJSON = snap
	ses.TasksEnvJSON = []byte(`{"branch":"main","head":"` + strings.Repeat("a", 40) + `"}`)
	// Not a git work tree: CaptureEnvFingerprint is nil, so nothing to compare.
	if got := reconcileOpenTUIResume(hold, ses, t.TempDir()); got != "" {
		t.Fatalf("note without a current fingerprint = %q", got)
	}
	if got := reconcileOpenTUIResume(hold, nil, t.TempDir()); got != "" || hold.get() != "" {
		t.Fatalf("nil session produced note %q", got)
	}

	// End to end in a real work tree: the snapshot's HEAD no longer matches.
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	if err := exec.Command("git", "--version").Run(); err != nil {
		t.Skip("git not available")
	}
	run("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "a.txt")
	run("commit", "-q", "-m", "init")
	cur := task.CaptureEnvFingerprint(dir)
	stale := *cur
	stale.Head = strings.Repeat("b", 40)
	ses.TasksEnvJSON = task.EncodeEnvFingerprint(&stale)
	note := reconcileOpenTUIResume(hold, ses, dir)
	if !strings.Contains(note, "HEAD moved") || !strings.Contains(note, "0 completed, 0 in progress, 1 pending") || hold.get() != note {
		t.Fatalf("resume note = %q (holder %q)", note, hold.get())
	}
	// Same workspace as the snapshot: the note clears with the session switch.
	ses.TasksEnvJSON = task.EncodeEnvFingerprint(cur)
	if got := reconcileOpenTUIResume(hold, ses, dir); got != "" || hold.get() != "" {
		t.Fatalf("unchanged workspace kept note %q", got)
	}
}
