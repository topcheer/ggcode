package memory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectMemoryFilesForPath_CurrentDirOnly(t *testing.T) {
	tmpDir := t.TempDir()
	repoDir := filepath.Join(tmpDir, "repo")
	featureDir := filepath.Join(repoDir, "internal", "feature")
	for _, dir := range []string{repoDir, featureDir} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := os.WriteFile(filepath.Join(repoDir, "GGCODE.md"), []byte("root"), 0644); err != nil {
		t.Fatalf("write root memory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(featureDir, "CLAUDE.md"), []byte("feature"), 0644); err != nil {
		t.Fatalf("write feature memory: %v", err)
	}

	files, err := ProjectMemoryFilesForPath(filepath.Join(featureDir, "main.go"))
	if err != nil {
		t.Fatalf("ProjectMemoryFilesForPath() error = %v", err)
	}

	repoMemory := filepath.Join(repoDir, "GGCODE.md")
	for _, f := range files {
		if f == repoMemory {
			t.Fatalf("should not find parent dir memory file, got %v", files)
		}
	}

	found := false
	for _, f := range files {
		if f == filepath.Join(featureDir, "CLAUDE.md") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected to find feature dir CLAUDE.md, got %v", files)
	}
}

func TestResolveProjectMemoryInitTarget_CurrentDirOnly(t *testing.T) {
	tmpDir := t.TempDir()
	subDir := filepath.Join(tmpDir, "repo", "internal", "tui")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	target, existing, err := ResolveProjectMemoryInitTarget(subDir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if target != filepath.Join(subDir, "AGENTS.md") {
		t.Fatalf("expected current-dir target, got %q", target)
	}
	if len(existing) != 0 {
		t.Fatalf("expected no existing files, got %v", existing)
	}
}

func TestGenerateProjectMemory_UsesCurrentRepoFacts(t *testing.T) {
	tmpDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(tmpDir, ".git"), 0755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(tmpDir, "cmd", "ggcode"), 0755); err != nil {
		t.Fatalf("mkdir cmd: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(tmpDir, "internal", "tui"), 0755); err != nil {
		t.Fatalf("mkdir internal/tui: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(tmpDir, "npm"), 0755); err != nil {
		t.Fatalf("mkdir npm: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "README.md"), []byte("# demo\n\nA terminal-based AI coding agent.\n"), 0644); err != nil {
		t.Fatalf("write README: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte("module example.com/demo\n\nrequire github.com/charmbracelet/bubbletea v1.0.0\n"), 0644); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "Makefile"), []byte("build:\n\ttest\n\ntest:\n\tgo test ./...\n\nlint:\n\tgo vet ./...\n"), 0644); err != nil {
		t.Fatalf("write Makefile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "ggcode.example.yaml"), []byte("vendor: zai\nendpoint: x\nvendors:\n  zai: {}\n"), 0644); err != nil {
		t.Fatalf("write example config: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(tmpDir, "internal", "permission"), 0755); err != nil {
		t.Fatalf("mkdir permission: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "internal", "permission", "mode.go"), []byte("const AutopilotMode = 1"), 0644); err != nil {
		t.Fatalf("write mode.go: %v", err)
	}

	content, err := GenerateProjectMemory(tmpDir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(content, "example.com/demo") {
		t.Fatalf("expected module in generated content, got %q", content)
	}
	if !strings.Contains(content, "A terminal-based AI coding agent.") {
		t.Fatalf("expected README summary in generated content, got %q", content)
	}

	if strings.Contains(content, "`cmd/ggcode/`") {
		t.Fatalf("foreign module must not receive ggcode-specific path hints, got %q", content)
	}
	if !strings.Contains(content, "`go test ./... && go vet ./...`") {
		t.Fatalf("expected validation command in generated content, got %q", content)
	}
	if !strings.Contains(content, "vendor` / `endpoint` / `vendors`") {
		t.Fatalf("expected config convention in generated content, got %q", content)
	}
}

func TestBuildProjectMemoryHint_EmptyReturnsEmpty(t *testing.T) {
	if got := BuildProjectMemoryHint(nil, ""); got != "" {
		t.Fatalf("nil input should return empty string, got %q", got)
	}
	if got := BuildProjectMemoryHint([]string{}, ""); got != "" {
		t.Fatalf("empty slice should return empty string, got %q", got)
	}
}

func TestBuildProjectMemoryHint_SingleFile(t *testing.T) {
	got := BuildProjectMemoryHint([]string{"/repo/GGCODE.md"}, "/repo")
	for _, want := range []string{"## Project Memory", "GGCODE.md", "read_file"} {
		if !strings.Contains(got, want) {
			t.Fatalf("hint should contain %q, got %q", want, got)
		}
	}
}

func TestBuildProjectMemoryHint_MultipleFiles(t *testing.T) {
	got := BuildProjectMemoryHint([]string{
		"/repo/GGCODE.md",
		"/repo/CLAUDE.md",
		"/repo/AGENTS.md",
	}, "/repo")
	for _, want := range []string{"GGCODE.md", "CLAUDE.md", "AGENTS.md"} {
		if !strings.Contains(got, want) {
			t.Fatalf("hint should contain %q, got %q", want, got)
		}
	}
}

func TestBuildProjectMemoryHint_DeduplicatesByBaseName(t *testing.T) {

	got := BuildProjectMemoryHint([]string{
		"/repo/GGCODE.md",
		"/repo/GGCODE.md",
	}, "/repo")
	count := strings.Count(got, "GGCODE.md")
	if count != 1 {
		t.Fatalf("expected GGCODE.md to appear once (deduplicated), got %d occurrences", count)
	}
}

func TestBuildProjectMemoryHint_GlobalFileShowsFullPath(t *testing.T) {

	got := BuildProjectMemoryHint([]string{
		"/Users/test/.ggcode/GGCODE.md",
	}, "/Users/test/project")
	if !strings.Contains(got, "/Users/test/.ggcode/GGCODE.md") {
		t.Fatalf("hint should contain full path for global file, got %q", got)
	}
}

func TestBuildProjectMemoryHint_NestedFilesNotCollapsed(t *testing.T) {

	got := BuildProjectMemoryHint([]string{
		"/repo/AGENTS.md",
		"/repo/packages/api/AGENTS.md",
	}, "/repo")
	count := 0
	for _, line := range strings.Split(got, "\n") {
		if strings.Contains(line, "AGENTS.md") {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("expected 2 distinct AGENTS.md entries, got %d in %q", count, got)
	}
	if !strings.Contains(got, "packages/api/AGENTS.md") {
		t.Fatalf("nested file should be labeled by relative path, got %q", got)
	}
}

func TestNestedProjectMemoryFilesForPath_ClosestWins(t *testing.T) {
	tmpDir := t.TempDir()
	repo := filepath.Join(tmpDir, "repo")
	pkg := filepath.Join(repo, "packages", "api")
	for _, dir := range []string{filepath.Join(pkg, "src"), filepath.Join(repo, ".git")} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	writeMemoryFile(t, filepath.Join(repo, "AGENTS.md"), "repo rules")
	writeMemoryFile(t, filepath.Join(pkg, "AGENTS.md"), "api rules")

	files, err := NestedProjectMemoryFilesForPath(filepath.Join(pkg, "src", "main.go"))
	if err != nil {
		t.Fatalf("NestedProjectMemoryFilesForPath() error = %v", err)
	}
	iRoot := sliceIndexOf(files, filepath.Join(repo, "AGENTS.md"))
	iPkg := sliceIndexOf(files, filepath.Join(pkg, "AGENTS.md"))
	if iRoot < 0 || iPkg < 0 {
		t.Fatalf("expected both nested memory files, got %v", files)
	}
	if iRoot > iPkg {
		t.Fatalf("repo-level file must precede the deeper one (closest wins), got %v", files)
	}

	for _, f := range files {
		if f == filepath.Join(tmpDir, "AGENTS.md") {
			t.Fatalf("ancestor workspace memory leaked into discovery: %v", files)
		}
	}
}

func TestNestedProjectMemoryFilesForPath_NoRepoFallsBackToDirOnly(t *testing.T) {
	tmpDir := t.TempDir()
	parent := filepath.Join(tmpDir, "workspace")
	child := filepath.Join(parent, "child")
	if err := os.MkdirAll(child, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeMemoryFile(t, filepath.Join(parent, "AGENTS.md"), "parent rules")
	writeMemoryFile(t, filepath.Join(child, "GGCODE.md"), "child rules")

	files, err := NestedProjectMemoryFilesForPath(filepath.Join(child, "main.go"))
	if err != nil {
		t.Fatalf("NestedProjectMemoryFilesForPath() error = %v", err)
	}
	if sliceIndexOf(files, filepath.Join(child, "GGCODE.md")) < 0 {
		t.Fatalf("expected target-dir memory file, got %v", files)
	}

	for _, f := range files {
		if f == filepath.Join(parent, "AGENTS.md") {
			t.Fatalf("ancestor memory loaded without repo boundary: %v", files)
		}
	}
}

func TestNestedProjectMemoryFilesForPath_TargetIsRepoRootDir(t *testing.T) {
	tmpDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmpDir, ".git"), 0755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	writeMemoryFile(t, filepath.Join(tmpDir, "GGCODE.md"), "root rules")

	files, err := NestedProjectMemoryFilesForPath(tmpDir)
	if err != nil {
		t.Fatalf("NestedProjectMemoryFilesForPath() error = %v", err)
	}
	if sliceIndexOf(files, filepath.Join(tmpDir, "GGCODE.md")) < 0 {
		t.Fatalf("expected repo-root memory file, got %v", files)
	}
}

func writeMemoryFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func sliceIndexOf(files []string, want string) int {
	for i, f := range files {
		if f == want {
			return i
		}
	}
	return -1
}

func TestIssue1615_HtmlBannerNotSummary(t *testing.T) {
	dir := t.TempDir()
	readme := "# ggcode\n\n<p align=\"center\">\n<img src=\"banner.png\" alt=\"banner\">\n</p>\n\nAn AI coding agent for the terminal.\n"
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte(readme), 0o644); err != nil {
		t.Fatal(err)
	}
	got := detectReadmeSummary(dir)
	if strings.Contains(got, "<") || strings.Contains(got, "img") {
		t.Fatalf("HTML banner leaked into summary: %q", got)
	}
	if !strings.Contains(got, "An AI coding agent") {
		t.Fatalf("real description must win, got %q", got)
	}
}

func TestIssue1636_TechStackGated(t *testing.T) {
	dir := t.TempDir()

	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/user/tool\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Tool\nMCP and Plugin System\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "npm"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "python"), 0o755); err != nil {
		t.Fatal(err)
	}
	stack := detectTechStack(dir)
	if len(stack) != 1 || stack[0] != "Go codebase" {
		t.Fatalf("foreign repo must keep only the generic line, got %v", stack)
	}
}
