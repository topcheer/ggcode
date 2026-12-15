package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mustWriteTreeCR(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWriteCR(t, full, content)
}

// The self-review summary must not list harness state (.ggcode/) or anything
// a .gitignore rule matches - even when those files are TRACKED (git diff
// lists tracked files and gitignore does not apply to them).
func TestDiffSummaryGate_ExcludesHarnessStateAndIgnoredPaths(t *testing.T) {
	dir := initGitRepo(t)
	mustWriteCR(t, filepath.Join(dir, ".gitignore"), "build/\n*.gen.txt\n")
	for _, p := range []string{"main.go", "util.go", ".ggcode/state.json", "build/gen.go", "notes.gen.txt"} {
		mustWriteTreeCR(t, dir, p, "v1\n")
	}
	runGitCR(t, dir, "add", "-f", ".")
	runGitCR(t, dir, "commit", "-q", "-m", "init")

	// every tracked file now differs from HEAD
	for _, p := range []string{"main.go", "util.go", ".ggcode/state.json", "build/gen.go", "notes.gen.txt"} {
		mustWriteTreeCR(t, dir, p, "v2\n")
	}

	a := NewAgent(nil, nil, "sys", 5)
	a.SetWorkingDir(dir)
	stats := &RunStats{ToolCalls: map[string]int{"edit_file": 1}}

	out := a.checkDiffSummaryGate(stats)
	for _, want := range []string{"main.go", "util.go"} {
		if !strings.Contains(out, want) {
			t.Fatalf("summary must list real change %s, got:\n%s", want, out)
		}
	}
	for _, noise := range []string{".ggcode/state.json", "state.json", "build/gen.go", "notes.gen.txt"} {
		if strings.Contains(out, noise) {
			t.Fatalf("summary must not list %q, got:\n%s", noise, out)
		}
	}
}

// If filtering leaves fewer than the minimum, the gate stays silent instead
// of nagging about harness files only.
func TestDiffSummaryGate_SilentWhenOnlyNoiseChanged(t *testing.T) {
	dir := initGitRepo(t)
	mustWriteCR(t, filepath.Join(dir, ".gitignore"), "build/\n")
	for _, p := range []string{"main.go", ".ggcode/a.json", ".ggcode/b.json", "build/gen.go"} {
		mustWriteTreeCR(t, dir, p, "v1\n")
	}
	runGitCR(t, dir, "add", "-f", ".")
	runGitCR(t, dir, "commit", "-q", "-m", "init")
	for _, p := range []string{".ggcode/a.json", ".ggcode/b.json", "build/gen.go"} {
		mustWriteTreeCR(t, dir, p, "v2\n")
	}

	a := NewAgent(nil, nil, "sys", 5)
	a.SetWorkingDir(dir)
	if out := a.checkDiffSummaryGate(&RunStats{ToolCalls: map[string]int{"edit_file": 1}}); out != "" {
		t.Fatalf("only harness/ignored files changed - gate must stay silent, got:\n%s", out)
	}
}

func TestIsHarnessStatePath(t *testing.T) {
	for _, p := range []string{".ggcode", ".ggcode/x.json", "./.ggcode/deep/y.json", ".ggcode\\win.json"} {
		if !isHarnessStatePath(p) {
			t.Errorf("isHarnessStatePath(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"ggcode.json", "src/.ggcode-like/x.go", "internal/tui/model.go"} {
		if isHarnessStatePath(p) {
			t.Errorf("isHarnessStatePath(%q) = true, want false", p)
		}
	}
}

// The harness directory must stay out of the summary however git prints it:
// quoted because a name is not ASCII, in a rename's "old => new" notation, as
// an untracked directory with a space in it, and cut to ".../tail.go" when the
// path is long (git diff --stat shortens long names to the terminal width).
func TestDiffSummaryGate_HarnessStateInEveryPrintedForm(t *testing.T) {
	dir := initGitRepo(t)
	long := filepath.Join(".ggcode", "worktrees", strings.Repeat("long-name-", 6),
		strings.Repeat("deep"+string(filepath.Separator), 6), strings.Repeat("f", 60)+".go")
	tracked := []string{"main.go", "util.go", ".ggcode/short.json", ".ggcode/memory/经验/记录.md", long, "old/c.go"}
	for _, p := range tracked {
		mustWriteTreeCR(t, dir, p, "v1\n")
	}
	runGitCR(t, dir, "add", "-f", ".")
	runGitCR(t, dir, "commit", "-q", "-m", "init")
	for _, p := range tracked[:5] {
		mustWriteTreeCR(t, dir, p, "v2\n")
	}
	runGitCR(t, dir, "mv", "old/c.go", ".ggcode/moved-c.go")
	mustWriteTreeCR(t, dir, ".ggcode/untracked dir/u file.md", "x\n")
	mustWriteTreeCR(t, dir, ".ggcode/未跟踪/新.md", "x\n")

	a := NewAgent(nil, nil, "sys", 5)
	a.SetWorkingDir(dir)
	out := a.checkDiffSummaryGate(&RunStats{ToolCalls: map[string]int{"edit_file": 1}})
	// The heading names .ggcode/ itself; only the listed files are judged.
	files := out[strings.Index(out, "\n")+1:]
	for _, want := range []string{"main.go", "util.go"} {
		if !strings.Contains(files, want) {
			t.Errorf("summary must list real change %s, got:\n%s", want, out)
		}
	}
	for _, noise := range []string{"ggcode", "记录", "未跟踪", "untracked dir", "moved-c", strings.Repeat("f", 40), "short.json"} {
		if strings.Contains(files, noise) {
			t.Errorf("summary must not list harness state %q, got:\n%s", noise, out)
		}
	}
}

// A workspace can be a subdirectory of a bigger repository; its harness
// directory then sits at proj/.ggcode/, not at the repository root.
func TestDiffSummaryGate_HarnessStateOfASubdirectoryWorkspace(t *testing.T) {
	repo := initGitRepo(t)
	proj := filepath.Join(repo, "proj")
	for _, p := range []string{"top.md", "proj/main.go", "proj/util.go", "proj/.ggcode/state.json", "proj/.ggcode/memory/记录.md"} {
		mustWriteTreeCR(t, repo, p, "v1\n")
	}
	runGitCR(t, repo, "add", "-f", ".")
	runGitCR(t, repo, "commit", "-q", "-m", "init")
	for _, p := range []string{"top.md", "proj/main.go", "proj/util.go", "proj/.ggcode/state.json", "proj/.ggcode/memory/记录.md"} {
		mustWriteTreeCR(t, repo, p, "v2\n")
	}

	a := NewAgent(nil, nil, "sys", 5)
	a.SetWorkingDir(proj)
	out := a.checkDiffSummaryGate(&RunStats{ToolCalls: map[string]int{"edit_file": 1}})
	files := out[strings.Index(out, "\n")+1:]
	for _, want := range []string{"main.go", "util.go"} {
		if !strings.Contains(files, want) {
			t.Errorf("summary must list real change %s, got:\n%s", want, out)
		}
	}
	for _, noise := range []string{"ggcode", "state.json", "记录"} {
		if strings.Contains(files, noise) {
			t.Errorf("summary must not list harness state %q, got:\n%s", noise, out)
		}
	}
}

// A stat line is harness state by its path alone, however git wrote the path.
func TestDiffStatLineIsHarnessState(t *testing.T) {
	harness := []string{
		" .ggcode/short.json                                    | 2 +-",
		` ".ggcode/memory/\347\273\217\351\252\214/\350\256\260\345\275\225.md" | 2 +-`,
		" old/c.go => .ggcode/moved-c.go                         | 0",
		" src/{a.go => .ggcode/b.go}                             | 0",
		" .ggcode/{a => b}.json                                  | 1 +",
	}
	for _, line := range harness {
		if !isHarnessStateStatLine(line) {
			t.Errorf("isHarnessStateStatLine(%q) = false, want true", line)
		}
	}
	task := []string{
		" main.go                                               | 2 +-",
		` "docs/\344\270\255\346\226\207.md"                         | 2 +-`,
		" src/{a => b}/c.go                                     | 1 +",
		" a | b.go                                              | 2 +-",
		` old.go => "renamed \346\226\207.go"                        | 0`,
	}
	for _, line := range task {
		if isHarnessStateStatLine(line) {
			t.Errorf("isHarnessStateStatLine(%q) = true, want false", line)
		}
	}
}
