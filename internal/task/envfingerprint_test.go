package task

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitOK(t *testing.T) {
	t.Helper()
	if err := exec.Command("git", "--version").Run(); err != nil {
		t.Skip("git not available")
	}
}

func initRepo(t *testing.T) string {
	t.Helper()
	gitOK(t)
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "a.txt")
	run("commit", "-q", "-m", "init")
	return dir
}

func TestCaptureEnvFingerprint(t *testing.T) {
	if CaptureEnvFingerprint("") != nil {
		t.Fatal("empty dir must yield no fingerprint")
	}
	if CaptureEnvFingerprint(t.TempDir()) != nil {
		t.Fatal("a directory outside a work tree must yield no fingerprint")
	}
	dir := initRepo(t)
	fp := CaptureEnvFingerprint(dir)
	if fp == nil || fp.Branch != "main" || len(fp.Head) != 40 || fp.DirtyTotal != 0 {
		t.Fatalf("clean fingerprint = %+v", fp)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fp = CaptureEnvFingerprint(dir)
	if fp.DirtyTotal != 1 || len(fp.DirtyFiles) != 1 || fp.DirtyFiles[0] != "b.txt" {
		t.Fatalf("dirty fingerprint = %+v", fp)
	}
	// Round trip through the session encoding.
	back := DecodeEnvFingerprint(EncodeEnvFingerprint(fp))
	if back == nil || back.Head != fp.Head || back.Branch != fp.Branch {
		t.Fatalf("decoded = %+v, want %+v", back, fp)
	}
	if DecodeEnvFingerprint(nil) != nil || DecodeEnvFingerprint([]byte("not json")) != nil {
		t.Fatal("invalid or empty data must decode to nil")
	}
}

func TestDiffEnvFingerprintsAndNote(t *testing.T) {
	prev := &EnvFingerprint{Branch: "main", Head: "1111111111111111", DirtyFiles: []string{"a.go", "b.go"}}
	cur := &EnvFingerprint{Branch: "feature", Head: "2222222222222222", DirtyFiles: []string{"b.go", "c.go"}}
	findings := DiffEnvFingerprints(prev, cur)
	joined := strings.Join(findings, "\n")
	for _, want := range []string{"branch switched: main → feature", "HEAD moved: 1111111 → 2222222", "dirty at snapshot, clean now (committed, reverted, or changed externally): a.go", "newly modified since snapshot: c.go"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("findings lack %q:\n%s", want, joined)
		}
	}
	if got := DiffEnvFingerprints(nil, cur); got != nil {
		t.Fatalf("diff with a missing side = %v", got)
	}
	if got := DiffEnvFingerprints(prev, &EnvFingerprint{Branch: "main", Head: "1111111111111111", DirtyFiles: []string{"a.go", "b.go"}}); len(got) != 0 {
		t.Fatalf("identical fingerprints produced %v", got)
	}
	note := ReconciliationNote("1 completed, 1 in progress, 0 pending", findings)
	if !strings.Contains(note, "task board restored (1 completed, 1 in progress, 0 pending)") || !strings.Contains(note, "Re-verify affected outputs") {
		t.Fatalf("note = %q", note)
	}
	if ReconciliationNote("x", nil) != "" {
		t.Fatal("no findings must produce no note")
	}
}

// BoardReconciliationNote flags a restored board only when the workspace
// changed since its snapshot, and only for a non-empty board.
func TestBoardReconciliationNote(t *testing.T) {
	dir := initRepo(t)
	mgr := NewManager()
	mgr.Create("ship it", "", "", nil)
	snap, err := mgr.SnapshotJSON()
	if err != nil {
		t.Fatal(err)
	}
	cur := CaptureEnvFingerprint(dir)
	env := EncodeEnvFingerprint(cur)

	if got := BoardReconciliationNote(snap, env, dir); got != "" {
		t.Fatalf("unchanged workspace produced a note: %q", got)
	}
	if got := BoardReconciliationNote(snap, nil, dir); got != "" {
		t.Fatalf("missing fingerprint produced a note: %q", got)
	}
	empty, _ := NewManager().SnapshotJSON()
	if got := BoardReconciliationNote(empty, env, dir); got != "" {
		t.Fatalf("empty board produced a note: %q", got)
	}
	stale := *cur
	stale.Head = strings.Repeat("a", 40)
	if got := BoardReconciliationNote(snap, EncodeEnvFingerprint(&stale), dir); !strings.Contains(got, "HEAD moved") || !strings.Contains(got, "0 completed, 0 in progress, 1 pending") {
		t.Fatalf("stale snapshot note = %q", got)
	}
	var generic map[string]any
	if err := json.Unmarshal(snap, &generic); err != nil {
		t.Fatalf("snapshot not json: %v", err)
	}
}

// DisplayBranchName renders a detached HEAD - git names it "HEAD" - and an
// unborn branch ("" from the capture) as "(detached)" (L5: "HEAD" used to be
// shown verbatim in the "branch switched" finding).
func TestDisplayBranchNameDetachedHEAD(t *testing.T) {
	for in, want := range map[string]string{"HEAD": "(detached)", "": "(detached)", "main": "main", "feature/x": "feature/x"} {
		if got := DisplayBranchName(in); got != want {
			t.Errorf("DisplayBranchName(%q) = %q, want %q", in, got, want)
		}
	}
	// End to end: a detached checkout captures "HEAD" as the branch and the
	// finding names it "(detached)".
	dir := initRepo(t)
	if out, err := exec.Command("git", "-C", dir, "checkout", "-q", "--detach", "HEAD").CombinedOutput(); err != nil {
		t.Fatalf("git checkout --detach: %v: %s", err, out)
	}
	fp := CaptureEnvFingerprint(dir)
	if fp == nil || fp.Branch != "HEAD" {
		t.Fatalf("CaptureEnvFingerprint on a detached HEAD = %+v, want Branch HEAD", fp)
	}
	prev := *fp
	prev.Branch = "main"
	for _, f := range DiffEnvFingerprints(&prev, fp) {
		if strings.Contains(f, "branch switched") && !strings.Contains(f, "main → (detached)") {
			t.Fatalf("detached finding = %q", f)
		}
	}
}

// BoardReconciliationNoteWith compares against a fingerprint the caller
// captured a moment earlier (L4); nil means "not a work tree", like a nil
// capture, and on the real tree it equals the dir-taking form.
func TestBoardReconciliationNoteWithUsesGivenFingerprint(t *testing.T) {
	dir := initRepo(t)
	mgr := NewManager()
	mgr.Create("ship it", "", "", nil)
	snap, err := mgr.SnapshotJSON()
	if err != nil {
		t.Fatal(err)
	}
	cur := CaptureEnvFingerprint(dir)
	stale := *cur
	stale.Head = strings.Repeat("a", 40)
	if got := BoardReconciliationNoteWith(snap, EncodeEnvFingerprint(&stale), cur); !strings.Contains(got, "HEAD moved") {
		t.Fatalf("note with the given fingerprint = %q", got)
	}
	if got := BoardReconciliationNoteWith(snap, EncodeEnvFingerprint(cur), cur); got != "" {
		t.Fatalf("unchanged workspace produced a note: %q", got)
	}
	if got := BoardReconciliationNoteWith(snap, EncodeEnvFingerprint(&stale), nil); got != "" {
		t.Fatalf("a nil current fingerprint produced a note: %q", got)
	}
	if a, b := BoardReconciliationNote(snap, EncodeEnvFingerprint(&stale), dir), BoardReconciliationNoteWith(snap, EncodeEnvFingerprint(&stale), cur); a != b || a == "" {
		t.Fatalf("BoardReconciliationNote = %q, With = %q; want the same note", a, b)
	}
}
