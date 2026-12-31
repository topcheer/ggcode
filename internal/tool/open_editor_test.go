package tool

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestOpenEditor_NonExistentFile(t *testing.T) {
	tool := OpenEditorTool{}
	input, _ := json.Marshal(map[string]string{
		"path":        "/nonexistent/path/to/file.go",
		"description": "test",
	})
	result, err := tool.Execute(t.Context(), input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.IsError {
		t.Error("expected error for non-existent file")
	}
	if !strings.Contains(result.Content, "file not found") {
		t.Errorf("expected 'file not found' message, got: %s", result.Content)
	}
}

func TestOpenEditor_MissingPath(t *testing.T) {
	tool := OpenEditorTool{}
	input, _ := json.Marshal(map[string]string{
		"description": "test",
	})
	result, _ := tool.Execute(t.Context(), input)
	if !result.IsError {
		t.Error("expected error for missing path")
	}
}

func TestOpenEditor_DetectEditorFromEnv(t *testing.T) {
	t.Setenv("EDITOR", "")
	t.Setenv("VISUAL", "")
	t.Setenv("GGCODE_EDITOR", "myeditor")

	got := detectEditor()
	if got != "myeditor" {
		t.Errorf("expected 'myeditor', got %q", got)
	}
}

func TestOpenEditor_DetectEditorPriority(t *testing.T) {
	t.Setenv("EDITOR", "vim")
	t.Setenv("VISUAL", "emacs")
	t.Setenv("GGCODE_EDITOR", "")

	got := detectEditor()
	if got != "emacs" {
		t.Errorf("expected 'emacs' (VISUAL), got %q", got)
	}
}

func TestOpenEditor_EditorName(t *testing.T) {
	cases := map[string]string{
		"code":     "VS Code",
		"cursor":   "Cursor",
		"nvim":     "Neovim",
		"vim":      "Vim",
		"subl":     "Sublime Text",
		"open":     "system default",
		"myeditor": "myeditor",
	}
	for binary, expected := range cases {
		if got := editorName(binary); got != expected {
			t.Errorf("editorName(%q) = %q, want %q", binary, got, expected)
		}
	}
}

func TestOpenEditor_BuildCommandVSCode(t *testing.T) {
	tmpFile := filepath.Join(t.TempDir(), "test.go")
	os.WriteFile(tmpFile, []byte("package main\n"), 0644)

	cmd, info := buildEditorCommand("code", tmpFile, 42, 0)
	if info.platformOpener || info.lineDropped {
		t.Fatalf("known editor must honor line: %+v", info)
	}
	if cmd == nil {
		t.Fatal("expected non-nil command")
	}

	found := false
	for _, arg := range cmd.Args {
		if strings.Contains(arg, ":42") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected :42 in args, got %v", cmd.Args)
	}

	cmd, _ = buildEditorCommand("code", tmpFile, 42, 10)
	found = false
	for _, arg := range cmd.Args {
		if strings.Contains(arg, ":42:10") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected :42:10 in args, got %v", cmd.Args)
	}
}

func TestOpenEditor_BuildCommandVim(t *testing.T) {
	tmpFile := filepath.Join(t.TempDir(), "test.go")
	os.WriteFile(tmpFile, []byte("package main\n"), 0644)

	cmd, _ := buildEditorCommand("vim", tmpFile, 10, 0)
	if cmd == nil {
		t.Fatal("expected non-nil command")
	}
	hasLineFlag := false
	for _, arg := range cmd.Args {
		if arg == "+10" {
			hasLineFlag = true
		}
	}
	if !hasLineFlag {
		t.Errorf("expected +10 flag for vim, got %v", cmd.Args)
	}
}

func TestOpenEditor_BuildCommandJetBrains(t *testing.T) {
	tmpFile := filepath.Join(t.TempDir(), "test.go")
	os.WriteFile(tmpFile, []byte("package main\n"), 0644)

	cmd, _ := buildEditorCommand("idea", tmpFile, 25, 0)
	if cmd == nil {
		t.Fatal("expected non-nil command")
	}
	hasLine := false
	for _, arg := range cmd.Args {
		if arg == "25" {
			hasLine = true
		}
	}
	if !hasLine {
		t.Errorf("expected --line 25 for IntelliJ, got %v", cmd.Args)
	}
}

func TestOpenEditor_BuildCommandFallback(t *testing.T) {
	tmpFile := filepath.Join(t.TempDir(), "test.txt")
	os.WriteFile(tmpFile, []byte("hello\n"), 0644)

	cmd, info := buildEditorCommand("myeditor", tmpFile, 0, 0)
	if cmd == nil {
		t.Fatal("expected non-nil command for unknown editor")
	}

	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		if !info.platformOpener {
			t.Fatalf("unknown editor on %s must set platformOpener", runtime.GOOS)
		}
	}
	if info.lineDropped {
		t.Error("lineDropped must stay false when no line was requested")
	}
}

func TestOpenEditor_FallbackReportsDroppedLine(t *testing.T) {
	tmpFile := filepath.Join(t.TempDir(), "x.txt")
	os.WriteFile(tmpFile, []byte("hi\n"), 0644)
	_, info := buildEditorCommand("myeditor", tmpFile, 42, 0)
	if !info.lineDropped {
		t.Fatal("unknown editor with requested line must report lineDropped")
	}
}

// No editor env and no launcher on PATH: detectEditor must report no editor
// rather than fall through to something platform-specific. PATH is emptied so
// the host's vim/vscode cannot be picked up.
func TestOpenEditor_NoEditorDetected(t *testing.T) {
	t.Setenv("EDITOR", "")
	t.Setenv("VISUAL", "")
	t.Setenv("GGCODE_EDITOR", "")
	t.Setenv("GID_EDITOR", "")
	t.Setenv("PATH", t.TempDir())

	if got := detectEditor(); got != "" {
		t.Fatalf("detectEditor() = %q with no editor env and an empty PATH, want \"\"", got)
	}
}

func TestOpenEditor_LaunchAndVerify(t *testing.T) {

	tmpDir := t.TempDir()
	scriptPath := filepath.Join(tmpDir, "fake-editor.sh")
	markerPath := filepath.Join(tmpDir, "marker")
	script := "#!/bin/sh\necho launched > " + markerPath + "\n"
	os.WriteFile(scriptPath, []byte(script), 0755)

	targetFile := filepath.Join(tmpDir, "target.txt")
	os.WriteFile(targetFile, []byte("content\n"), 0644)

	cmd := exec.Command(scriptPath, targetFile)
	if err := startDetached(cmd); err != nil {
		t.Fatalf("startDetached failed: %v", err)
	}

	// #5825: do NOT call cmd.Wait() here — startDetached already owns the
	// Cmd via its "tool.openEditor.reap" goroutine; a second concurrent Wait
	// on the same exec.Cmd is a data race (Go 1.27 os/exec internals). The
	// marker poll below is the readiness check (extended to 5s: without the
	// removed Wait barrier, first scheduling under -race can lag).
	for i := 0; i < 500; i++ {
		if _, err := os.Stat(markerPath); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	data, err := os.ReadFile(markerPath)
	if err != nil {
		t.Fatalf("marker file not created: %v", err)
	}
	if strings.TrimSpace(string(data)) != "launched" {
		t.Errorf("expected 'launched', got %q", string(data))
	}
}

func TestOpenEditor_IdeLaunchers(t *testing.T) {
	launchers := ideLaunchers()
	if len(launchers) == 0 {
		t.Error("expected non-empty IDE launcher list")
	}

	found := false
	for _, l := range launchers {
		if l == "code" {
			found = true
		}
	}
	if !found {
		t.Error("expected 'code' in IDE launcher list")
	}
}
