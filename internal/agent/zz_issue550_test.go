package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIssue550_NormalizeReconcilePath_AbsoluteMatchesRelative(t *testing.T) {
	wd := "/w/repo"
	abs := normalizeReconcilePath(wd, "/w/repo/internal/agent/foo.go")
	rel := normalizeReconcilePath(wd, "internal/agent/foo.go")
	if abs != rel {
		t.Fatalf("D1: absolute and git-relative forms of the same file must normalize equal: abs=%q rel=%q", abs, rel)
	}
	if rel != "internal/agent/foo.go" {
		t.Fatalf("D1: expected repo-root-relative canonical form, got %q", rel)
	}
}

func TestIssue550_NormalizeReconcilePath_OutsideRepoStaysAbsolute(t *testing.T) {
	got := normalizeReconcilePath("/w/repo", "/tmp/other/x.go")
	if got != "/tmp/other/x.go" {
		t.Fatalf("D1: path outside workingDir must keep its absolute form, got %q", got)
	}
}

func TestIssue550_NormalizeReconcilePath_TrimsPadding(t *testing.T) {
	if got := normalizeReconcilePath("/w/repo", " internal/agent/foo.go\n"); got != "internal/agent/foo.go" {
		t.Fatalf("D2: whitespace-padded path must normalize cleanly, got %q", got)
	}
}

func TestIssue550_ReconcileAbsolutePathEditNotFlagged(t *testing.T) {
	dir := initGitRepo(t)
	foo := filepath.Join(dir, "internal", "agent", "foo.go")
	if err := os.MkdirAll(filepath.Dir(foo), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWriteCR(t, foo, "package agent\n")
	runGitCR(t, dir, "add", ".")
	runGitCR(t, dir, "commit", "-m", "init")

	mustWriteCR(t, foo, "package agent\n\nfunc Foo() {}\n")

	a := &Agent{changeReconcile: newChangeReconcileState(), workingDir: dir}
	stats := &RunStats{
		ToolCalls:   map[string]int{"edit_file": 1},
		FilesEdited: []string{foo},
	}
	msg := a.checkChangeReconcile(stats)
	if msg != "" {
		t.Fatalf("D1: absolute-path edit of the only changed file must reconcile, got: %s", msg)
	}
}

func TestIssue550_ShortDirTokenIsScopedNotAll(t *testing.T) {
	cases := []struct {
		cmd  string
		want []string
	}{
		{"go test ./db/", []string{"db"}},
		{"go build ./a", []string{"a"}},
		{"go test ./x/y/", []string{"x/y"}},
		{"go test ./...", []string{"ALL"}},
		{"go test", []string{"."}},
	}
	for _, c := range cases {
		got := coverageExtractVerifyScopes(c.cmd)
		if len(got) != len(c.want) {
			t.Errorf("B1: coverageExtractVerifyScopes(%q) = %v, want %v", c.cmd, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("B1: coverageExtractVerifyScopes(%q)[%d] = %q, want %q", c.cmd, i, got[i], c.want[i])
			}
		}
	}
}

func TestIssue550_ShortDirScopeDoesNotVerifyUnrelatedPackages(t *testing.T) {
	s := newEditCoverageState()
	s.recordToolCall("edit_file", `{"file_path":"/w/repo/internal/agent/a.go"}`)
	s.recordToolCall("edit_file", `{"file_path":"/w/repo/internal/config/b.go"}`)
	msg := s.recordToolCall("run_command", `{"command":"go test ./db/"}`)
	if msg == "" {
		t.Fatal("B1: `go test ./db/` must not mark unrelated edited packages VERIFIED (ALL inflation)")
	}
	for _, pkg := range []string{"internal/agent", "internal/config"} {
		if !strings.Contains(msg, pkg) {
			t.Errorf("B1: warning must list %s as UNVERIFIED, got: %s", pkg, msg)
		}
	}
}
