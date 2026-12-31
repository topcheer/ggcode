// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package update

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---- from zz_issue1832_test.go ----

func writeManifest1832(t *testing.T, dir, sourceName string, targets []string) PreparedUpdate {
	t.Helper()
	source := filepath.Join(dir, sourceName)
	if err := os.WriteFile(source, []byte("new-binary"), 0o755); err != nil {
		t.Fatalf("write source: %v", err)
	}
	manifest := HelperManifest{SourceBinary: source, TargetPaths: targets}
	data, _ := json.Marshal(manifest)
	mp := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(mp, data, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	return PreparedUpdate{ManifestPath: mp}
}

func TestApplyBinaryRollsBackEarlierTargetsOnFailure(t *testing.T) {
	dir := t.TempDir()
	target1 := filepath.Join(dir, "bin", "ggcode")
	if err := os.MkdirAll(filepath.Dir(target1), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target1, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	blocker := filepath.Join(dir, "blocked")
	if err := os.WriteFile(blocker, []byte("i am a file"), 0o644); err != nil {
		t.Fatal(err)
	}
	target2 := filepath.Join(blocker, "version", "ggcode")

	s := &Service{}
	prepared := writeManifest1832(t, dir, "staged.bin", []string{target1, target2})

	err := s.ApplyBinary(prepared)
	if err == nil {
		t.Fatal("ApplyBinary must fail when a target dir cannot be created")
	}
	if !strings.Contains(err.Error(), "rolled back") && !strings.Contains(err.Error(), "rollback") {
		t.Fatalf("error should mention rollback, got: %v", err)
	}
	restored, rerr := os.ReadFile(target1)
	if rerr != nil {
		t.Fatalf("target1 unreadable after rollback: %v", rerr)
	}
	if string(restored) != "old-binary" {
		t.Fatalf("target1 not rolled back: got %q, want %q", restored, "old-binary")
	}
}

func TestApplyBinaryRollsBackFreshTarget(t *testing.T) {
	dir := t.TempDir()
	target1 := filepath.Join(dir, "ggcode-new")
	blocker := filepath.Join(dir, "blocked")
	if err := os.WriteFile(blocker, []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	target2 := filepath.Join(blocker, "sub", "ggcode")

	s := &Service{}
	prepared := writeManifest1832(t, dir, "staged.bin", []string{target1, target2})

	if err := s.ApplyBinary(prepared); err == nil {
		t.Fatal("ApplyBinary must fail")
	}
	if _, err := os.Stat(target1); !os.IsNotExist(err) {
		t.Fatalf("fresh target1 must be removed on rollback, stat err = %v", err)
	}
}

func TestApplyBinaryAllTargetsSucceed(t *testing.T) {
	dir := t.TempDir()
	target1 := filepath.Join(dir, "a", "ggcode")
	target2 := filepath.Join(dir, "b", "v2", "ggcode")

	s := &Service{}
	prepared := writeManifest1832(t, dir, "staged.bin", []string{target1, target2})

	if err := s.ApplyBinary(prepared); err != nil {
		t.Fatalf("ApplyBinary() error = %v", err)
	}
	for _, p := range []string{target1, target2} {
		got, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		if string(got) != "new-binary" {
			t.Fatalf("%s = %q, want %q", p, got, "new-binary")
		}
	}
}

// ---- from zz_issue2806_test.go ----

func TestIssue2806ResolvePathFollowsSymlink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real", "ggcode")
	if err := os.MkdirAll(filepath.Dir(real), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "bin", "ggcode")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if resolvePath(link) != resolvePath(real) {
		t.Errorf("symlink %q and target %q resolve differently: %q vs %q - self-report recurrence (#2806)",
			link, real, resolvePath(link), resolvePath(real))
	}
}

func TestIssue2806ResolvePathPlainFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "ggcode")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := resolvePath(p)
	if !filepath.IsAbs(got) {
		t.Errorf("resolvePath(plain) = %q, not absolute", got)
	}
	if again := resolvePath(got); again != got {
		t.Errorf("resolvePath not idempotent: %q then %q", got, again)
	}
}

func TestIssue2806NoBareAbsComparison(t *testing.T) {
	src, err := os.ReadFile("detect.go")
	if err != nil {
		t.Fatalf("read detect.go: %v", err)
	}
	s := string(src)
	fnStart := strings.Index(s, "func FindOtherInstalls")
	if fnStart < 0 {
		t.Fatal("FindOtherInstalls not found")
	}
	fn := s[fnStart:]
	if end := strings.Index(fn, "\n}\n"); end > 0 {
		fn = fn[:end]
	}
	if strings.Contains(fn, "filepath.Abs(currentPath)") || strings.Contains(fn, "filepath.Abs(path)") {
		t.Error("bare Abs comparison inside FindOtherInstalls (#2806 recurrence) - must use resolvePath")
	}
	if !strings.Contains(fn, "resolvePath(currentPath)") || !strings.Contains(fn, "resolvePath(path)") {
		t.Error("FindOtherInstalls does not resolve both sides via resolvePath")
	}
}
