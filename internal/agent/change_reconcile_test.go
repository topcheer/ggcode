package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestChangeReconcile_NoGitRepo(t *testing.T) {
	dir := t.TempDir()
	a := &Agent{
		changeReconcile: newChangeReconcileState(),
		workingDir:      dir,
	}
	stats := &RunStats{
		ToolCalls:   map[string]int{"edit_file": 1},
		FilesEdited: []string{filepath.Join(dir, "main.go")},
	}

	msg := a.checkChangeReconcile(stats)
	if msg != "" {
		t.Fatalf("expected empty message in non-git dir, got: %s", msg)
	}
}

func TestChangeReconcile_NoChanges(t *testing.T) {
	dir := initGitRepo(t)
	a := &Agent{
		changeReconcile: newChangeReconcileState(),
		workingDir:      dir,
	}
	stats := &RunStats{
		ToolCalls:   map[string]int{"edit_file": 1},
		FilesEdited: []string{filepath.Join(dir, "main.go")},
	}
	msg := a.checkChangeReconcile(stats)
	if msg != "" {
		t.Fatalf("expected empty when no changes, got: %s", msg)
	}
}

func TestChangeReconcile_AllExpected(t *testing.T) {
	dir := initGitRepo(t)

	mainGo := filepath.Join(dir, "main.go")
	mustWriteCR(t, mainGo, "package main\n")
	runGitCR(t, dir, "add", ".")
	runGitCR(t, dir, "commit", "-m", "init")

	mustWriteCR(t, mainGo, "package main\n\nfunc main() {}\n")

	a := &Agent{
		changeReconcile: newChangeReconcileState(),
		workingDir:      dir,
	}
	stats := &RunStats{
		ToolCalls:   map[string]int{"edit_file": 1},
		FilesEdited: []string{"main.go"},
	}
	msg := a.checkChangeReconcile(stats)
	if msg != "" {
		t.Fatalf("expected empty when only expected files changed, got: %s", msg)
	}
}

func TestChangeReconcile_UnexpectedSourceFile(t *testing.T) {
	dir := initGitRepo(t)

	mainGo := filepath.Join(dir, "main.go")
	helperGo := filepath.Join(dir, "helper.go")
	mustWriteCR(t, mainGo, "package main\n")
	mustWriteCR(t, helperGo, "package main\n")
	runGitCR(t, dir, "add", ".")
	runGitCR(t, dir, "commit", "-m", "init")

	mustWriteCR(t, mainGo, "package main\n\nfunc main() {}\n")
	mustWriteCR(t, helperGo, "package main\n\n// unexpected change\n")

	a := &Agent{
		changeReconcile: newChangeReconcileState(),
		workingDir:      dir,
	}
	stats := &RunStats{
		ToolCalls:   map[string]int{"edit_file": 1},
		FilesEdited: []string{"main.go"},
	}
	msg := a.checkChangeReconcile(stats)
	if msg == "" {
		t.Fatal("expected warning for unexpected source file change")
	}
	if !strings.Contains(msg, "helper.go") {
		t.Fatalf("expected 'helper.go' in message, got: %s", msg)
	}
}

func TestChangeReconcile_SideEffectFilesIgnored(t *testing.T) {
	dir := initGitRepo(t)

	mainGo := filepath.Join(dir, "main.go")
	goSum := filepath.Join(dir, "go.sum")
	mustWriteCR(t, mainGo, "package main\n")
	mustWriteCR(t, goSum, "initial content\n")
	runGitCR(t, dir, "add", ".")
	runGitCR(t, dir, "commit", "-m", "init")

	mustWriteCR(t, mainGo, "package main\n\nfunc main() {}\n")
	mustWriteCR(t, goSum, "modified by go mod tidy\n")

	a := &Agent{
		changeReconcile: newChangeReconcileState(),
		workingDir:      dir,
	}
	stats := &RunStats{
		ToolCalls:   map[string]int{"edit_file": 1},
		FilesEdited: []string{"main.go"},
	}
	msg := a.checkChangeReconcile(stats)
	if msg != "" {
		t.Fatalf("expected no warning for lock file side effect, got: %s", msg)
	}
}

func TestChangeReconcile_AlreadyFired(t *testing.T) {
	dir := initGitRepo(t)

	mainGo := filepath.Join(dir, "main.go")
	helperGo := filepath.Join(dir, "helper.go")
	mustWriteCR(t, mainGo, "package main\n")
	mustWriteCR(t, helperGo, "package main\n")
	runGitCR(t, dir, "add", ".")
	runGitCR(t, dir, "commit", "-m", "init")

	mustWriteCR(t, mainGo, "package main\n\nfunc main() {}\n")
	mustWriteCR(t, helperGo, "package main\n\n// changed\n")

	a := &Agent{
		changeReconcile: &changeReconcileState{fired: true},
		workingDir:      dir,
	}
	stats := &RunStats{
		ToolCalls:   map[string]int{"edit_file": 1},
		FilesEdited: []string{"main.go"},
	}
	msg := a.checkChangeReconcile(stats)
	if msg != "" {
		t.Fatal("expected empty when gate already fired")
	}
}

func TestChangeReconcile_NoCodeChanged(t *testing.T) {
	dir := initGitRepo(t)

	mainGo := filepath.Join(dir, "main.go")
	mustWriteCR(t, mainGo, "package main\n")
	runGitCR(t, dir, "add", ".")
	runGitCR(t, dir, "commit", "-m", "init")

	mustWriteCR(t, mainGo, "package main\n\n// changed externally\n")

	a := &Agent{
		changeReconcile: newChangeReconcileState(),
		workingDir:      dir,
	}
	stats := &RunStats{
		ToolCalls: map[string]int{"run_command": 1},
	}
	msg := a.checkChangeReconcile(stats)

	if msg == "" {
		t.Fatal("expected warning when source file changed but agent didn't edit anything")
	}
}

func TestChangeReconcile_PreRunDirtyExcluded(t *testing.T) {
	dir := initGitRepo(t)

	mainGo := filepath.Join(dir, "main.go")
	helperGo := filepath.Join(dir, "helper.go")
	mustWriteCR(t, mainGo, "package main\n")
	mustWriteCR(t, helperGo, "package main\n")
	runGitCR(t, dir, "add", ".")
	runGitCR(t, dir, "commit", "-m", "init")

	mustWriteCR(t, helperGo, "package main\n\n// user's own change\n")

	a := &Agent{
		changeReconcile: newChangeReconcileState(),
		workingDir:      dir,
	}

	a.changeReconcile.capturePreRunState(dir)
	if a.changeReconcile.dirtyFileCount() != 1 {
		t.Fatalf("expected 1 pre-run dirty file, got %d", a.changeReconcile.dirtyFileCount())
	}

	mustWriteCR(t, mainGo, "package main\n\nfunc main() {}\n")

	stats := &RunStats{
		ToolCalls:   map[string]int{"edit_file": 1},
		FilesEdited: []string{"main.go"},
	}

	msg := a.checkChangeReconcile(stats)
	if msg != "" {
		t.Fatalf("expected no warning for pre-existing dirty file, got: %s", msg)
	}
}

func TestChangeReconcile_PreRunDirtyButAgentAlsoEdited(t *testing.T) {
	dir := initGitRepo(t)

	mainGo := filepath.Join(dir, "main.go")
	helperGo := filepath.Join(dir, "helper.go")
	mustWriteCR(t, mainGo, "package main\n")
	mustWriteCR(t, helperGo, "package main\n")
	runGitCR(t, dir, "add", ".")
	runGitCR(t, dir, "commit", "-m", "init")

	mustWriteCR(t, helperGo, "package main\n\n// user change\n")

	a := &Agent{
		changeReconcile: newChangeReconcileState(),
		workingDir:      dir,
	}
	a.changeReconcile.capturePreRunState(dir)

	mustWriteCR(t, mainGo, "package main\n\nfunc main() {}\n")
	mustWriteCR(t, helperGo, "package main\n\n// user change + agent change\n")

	stats := &RunStats{
		ToolCalls:   map[string]int{"edit_file": 2},
		FilesEdited: []string{"main.go", "helper.go"},
	}

	msg := a.checkChangeReconcile(stats)
	if msg != "" {
		t.Fatalf("expected no warning when agent edited all changed files, got: %s", msg)
	}
}

func TestChangeReconcile_ResetClearsPreRunState(t *testing.T) {
	dir := initGitRepo(t)

	mainGo := filepath.Join(dir, "main.go")
	mustWriteCR(t, mainGo, "package main\n")
	runGitCR(t, dir, "add", ".")
	runGitCR(t, dir, "commit", "-m", "init")

	mustWriteCR(t, mainGo, "package main\n\n// dirty\n")

	c := newChangeReconcileState()
	c.capturePreRunState(dir)
	if c.dirtyFileCount() != 1 {
		t.Fatalf("expected 1 dirty file before reset, got %d", c.dirtyFileCount())
	}

	c.reset()
	if c.dirtyFileCount() != 0 {
		t.Fatalf("expected 0 dirty files after reset, got %d", c.dirtyFileCount())
	}
	if c.fired || c.preRunCaptured {
		t.Fatal("expected fired and preRunCaptured to be false after reset")
	}
}

func TestChangeReconcile_PreRunDirtyNewUnexpectedStillDetected(t *testing.T) {
	dir := initGitRepo(t)

	mainGo := filepath.Join(dir, "main.go")
	helperGo := filepath.Join(dir, "helper.go")
	thirdGo := filepath.Join(dir, "third.go")
	mustWriteCR(t, mainGo, "package main\n")
	mustWriteCR(t, helperGo, "package main\n")
	mustWriteCR(t, thirdGo, "package main\n")
	runGitCR(t, dir, "add", ".")
	runGitCR(t, dir, "commit", "-m", "init")

	mustWriteCR(t, helperGo, "package main\n\n// user change\n")

	a := &Agent{
		changeReconcile: newChangeReconcileState(),
		workingDir:      dir,
	}
	a.changeReconcile.capturePreRunState(dir)

	mustWriteCR(t, mainGo, "package main\n\nfunc main() {}\n")
	mustWriteCR(t, thirdGo, "package main\n\n// side effect\n")

	stats := &RunStats{
		ToolCalls:   map[string]int{"edit_file": 1},
		FilesEdited: []string{"main.go"},
	}
	msg := a.checkChangeReconcile(stats)

	if msg == "" {
		t.Fatal("expected warning for unexpected third.go change")
	}
	if !strings.Contains(msg, "third.go") {
		t.Fatalf("expected 'third.go' in message, got: %s", msg)
	}
	if strings.Contains(msg, "helper.go") {
		t.Fatalf("helper.go should be excluded as pre-existing, but found in: %s", msg)
	}
}

func TestChangeReconcile_UntrackedSideEffectFileDetected(t *testing.T) {
	dir := initGitRepo(t)

	mainGo := filepath.Join(dir, "main.go")
	mustWriteCR(t, mainGo, "package main\n")
	runGitCR(t, dir, "add", ".")
	runGitCR(t, dir, "commit", "-m", "init")

	mustWriteCR(t, mainGo, "package main\n\nfunc main() {}\n")
	genDir := filepath.Join(dir, "gen")
	if err := os.MkdirAll(genDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	mustWriteCR(t, filepath.Join(genDir, "api_pb2.go"), "package gen\n")

	a := &Agent{
		changeReconcile: newChangeReconcileState(),
		workingDir:      dir,
	}
	stats := &RunStats{
		ToolCalls:   map[string]int{"edit_file": 1},
		FilesEdited: []string{"main.go"},
	}
	msg := a.checkChangeReconcile(stats)
	if msg == "" {
		t.Fatal("expected warning for untracked generated source file")
	}
	if !strings.Contains(msg, "api_pb2.go") {
		t.Fatalf("expected 'api_pb2.go' in message, got: %s", msg)
	}
}

func TestChangeReconcile_PreExistingUntrackedExcluded(t *testing.T) {
	dir := initGitRepo(t)

	mainGo := filepath.Join(dir, "main.go")
	mustWriteCR(t, mainGo, "package main\n")
	runGitCR(t, dir, "add", ".")
	runGitCR(t, dir, "commit", "-m", "init")

	mustWriteCR(t, filepath.Join(dir, "wip.go"), "package main\n")

	a := &Agent{
		changeReconcile: newChangeReconcileState(),
		workingDir:      dir,
	}
	a.changeReconcile.capturePreRunState(dir)
	if a.changeReconcile.dirtyFileCount() != 1 {
		t.Fatalf("expected pre-run snapshot to include untracked file, got %d dirty", a.changeReconcile.dirtyFileCount())
	}

	mustWriteCR(t, mainGo, "package main\n\nfunc main() {}\n")
	stats := &RunStats{
		ToolCalls:   map[string]int{"edit_file": 1},
		FilesEdited: []string{"main.go"},
	}
	msg := a.checkChangeReconcile(stats)
	if msg != "" {
		t.Fatalf("expected no warning for pre-existing untracked file, got: %s", msg)
	}
}

func TestChangeReconcile_UntrackedAgentDeclaredNotFlagged(t *testing.T) {
	dir := initGitRepo(t)

	mainGo := filepath.Join(dir, "main.go")
	mustWriteCR(t, mainGo, "package main\n")
	runGitCR(t, dir, "add", ".")
	runGitCR(t, dir, "commit", "-m", "init")

	mustWriteCR(t, mainGo, "package main\n\nfunc main() {}\n")
	mustWriteCR(t, filepath.Join(dir, "newfile.go"), "package main\n")

	a := &Agent{
		changeReconcile: newChangeReconcileState(),
		workingDir:      dir,
	}
	stats := &RunStats{
		ToolCalls:   map[string]int{"edit_file": 1, "write_file": 1},
		FilesEdited: []string{"main.go", "newfile.go"},
	}
	msg := a.checkChangeReconcile(stats)
	if msg != "" {
		t.Fatalf("expected no warning when agent declared the new file, got: %s", msg)
	}
}

func runGitCR(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v in %s: %v", args, dir, err)
	}
}

// mustWriteCRIn writes content creating parent directories (nested paths).
func mustWriteCRIn(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	mustWriteCR(t, path, content)
}

func mustWriteCR(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// Production repro: .ggcode/tool-usage-hints.json - ggcode's own usage cache,
// rewritten on nearly every turn - surfaced as "changed in git but NOT
// explicitly edited by you". The whole .ggcode/ directory is runtime state
// and must never be reconciled, whether untracked or tracked-and-modified.
func TestChangeReconcile_GgcodeRuntimeDirIgnored(t *testing.T) {
	dir := initGitRepo(t)

	mainGo := filepath.Join(dir, "main.go")
	trackedHints := filepath.Join(dir, ".ggcode", "tracked-hints.json")
	mustWriteCR(t, mainGo, "package main\n")
	mustWriteCRIn(t, trackedHints, `{"a":1}`)
	runGitCR(t, dir, "add", ".")
	runGitCR(t, dir, "commit", "-m", "init")

	mustWriteCR(t, mainGo, "package main\n\nfunc main() {}\n")
	// untracked runtime file (the exact case from the screenshot)
	mustWriteCRIn(t, filepath.Join(dir, ".ggcode", "tool-usage-hints.json"), `{"b":2}`)
	// tracked runtime file modified by ggcode
	mustWriteCRIn(t, trackedHints, `{"a":2}`)
	// a nested sibling worktree path too
	mustWriteCRIn(t, filepath.Join(dir, ".ggcode", "worktrees", "w1", "x.go"), "package w1\n")

	a := &Agent{
		changeReconcile: newChangeReconcileState(),
		workingDir:      dir,
	}
	stats := &RunStats{
		ToolCalls:   map[string]int{"edit_file": 1},
		FilesEdited: []string{"main.go"},
	}
	msg := a.checkChangeReconcile(stats)
	if msg != "" {
		t.Fatalf("expected no warning for .ggcode/ runtime files, got: %s", msg)
	}
}

// Negative guard: the exclusion is scoped to the .ggcode/ directory, not to
// anything merely containing "ggcode" in its name.
func TestChangeReconcile_NonGgcodePathStillReported(t *testing.T) {
	dir := initGitRepo(t)

	mainGo := filepath.Join(dir, "main.go")
	mustWriteCR(t, mainGo, "package main\n")
	runGitCR(t, dir, "add", ".")
	runGitCR(t, dir, "commit", "-m", "init")

	mustWriteCR(t, mainGo, "package main\n\nfunc main() {}\n")
	mustWriteCRIn(t, filepath.Join(dir, "ggcode", "config.json"), `{"x":1}`)     // sibling dir, NOT excluded
	mustWriteCRIn(t, filepath.Join(dir, "src", ".ggcode-hints.json"), `{"y":2}`) // dotted file name, NOT excluded

	a := &Agent{
		changeReconcile: newChangeReconcileState(),
		workingDir:      dir,
	}
	stats := &RunStats{
		ToolCalls:   map[string]int{"edit_file": 1},
		FilesEdited: []string{"main.go"},
	}
	msg := a.checkChangeReconcile(stats)
	if msg == "" {
		t.Fatal("expected warning for non-.ggcode unexpected files")
	}
	for _, want := range []string{filepath.Join("ggcode", "config.json"), filepath.Join("src", ".ggcode-hints.json")} {
		if !strings.Contains(msg, want) {
			t.Errorf("expected %q in message, got: %s", want, msg)
		}
	}
}

func TestIsGgcodeRuntimePath(t *testing.T) {
	yes := []string{
		filepath.Join(".ggcode", "tool-usage-hints.json"),
		filepath.Join(".ggcode", "worktrees", "fix", "a.go"),
		filepath.Join(".ggcode", "skills", "deploy", "SKILL.md"),
		filepath.Join("sub", ".ggcode", "state.json"),
		filepath.Join("/abs", "ws", ".ggcode", "x.json"),
	}
	for _, p := range yes {
		if !isGgcodeRuntimePath(p) {
			t.Errorf("expected %q to be treated as ggcode runtime path", p)
		}
	}
	no := []string{
		"",
		".ggcode-hints.json",
		filepath.Join("ggcode", "config.json"),
		filepath.Join("src", ".ggcode", "..", "out.json"), // cleaned by caller; cleaned form is not under .ggcode/
	}
	for _, p := range no {
		clean := filepath.Clean(p)
		if isGgcodeRuntimePath(clean) {
			t.Errorf("expected %q NOT to be treated as ggcode runtime path", clean)
		}
	}
}
