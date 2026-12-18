package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The search tools used to resolve an omitted or "." path against the process
// cwd, which is unrelated to the session when the TUI/daemon was launched
// from another directory. They now prefer the execution-context WorkingDir
// (the same base read_file/edit_file use) and fall back to the process cwd.
func TestSearchToolsDefaultToSessionWorkingDir(t *testing.T) {
	sessionDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(sessionDir, "a.txt"), []byte("needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The process cwd is a different, empty directory.
	t.Chdir(t.TempDir())

	for _, tc := range []struct {
		name string
		path string
	}{
		{name: "omitted", path: ""},
		{name: "dot", path: `,"path":"."`},
		{name: "dot_directory", path: `,"directory":"."`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := Grep{WorkingDir: sessionDir}.Execute(context.Background(),
				json.RawMessage(`{"pattern":"needle","output_mode":"content"`+tc.path+`}`))
			if err != nil || res.IsError {
				t.Fatalf("grep: err=%v isErr=%v content=%q", err, res.IsError, res.Content)
			}
			if !strings.Contains(res.Content, "a.txt:1:") || !strings.Contains(res.Content, "needle") {
				t.Errorf("grep did not search the session dir: %q", res.Content)
			}

			res, err = SearchFiles{WorkingDir: sessionDir}.Execute(context.Background(),
				json.RawMessage(`{"pattern":"needle"`+tc.path+`}`))
			if err != nil || res.IsError {
				t.Fatalf("search_files: err=%v isErr=%v content=%q", err, res.IsError, res.Content)
			}
			if !strings.Contains(res.Content, "a.txt:1: needle") {
				t.Errorf("search_files did not search the session dir: %q", res.Content)
			}

			res, err = Glob{WorkingDir: sessionDir}.Execute(context.Background(),
				json.RawMessage(`{"pattern":"*.txt"`+tc.path+`}`))
			if err != nil || res.IsError {
				t.Fatalf("glob: err=%v isErr=%v content=%q", err, res.IsError, res.Content)
			}
			if !strings.Contains(res.Content, "a.txt") {
				t.Errorf("glob did not search the session dir: %q", res.Content)
			}
		})
	}
}

// Without a WorkingDir the tools keep the historical behavior: the default
// path is the process cwd.
func TestSearchToolsFallBackToProcessCwd(t *testing.T) {
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)

	res, err := Grep{}.Execute(context.Background(), json.RawMessage(`{"pattern":"needle","output_mode":"content"}`))
	if err != nil || res.IsError {
		t.Fatalf("grep: err=%v isErr=%v content=%q", err, res.IsError, res.Content)
	}
	if !strings.Contains(res.Content, "a.txt:1:") || !strings.Contains(res.Content, "needle") {
		t.Errorf("grep did not search the process cwd: %q", res.Content)
	}

	res, err = SearchFiles{}.Execute(context.Background(), json.RawMessage(`{"pattern":"needle"}`))
	if err != nil || res.IsError {
		t.Fatalf("search_files: err=%v isErr=%v content=%q", err, res.IsError, res.Content)
	}
	if !strings.Contains(res.Content, "a.txt:1: needle") {
		t.Errorf("search_files did not search the process cwd: %q", res.Content)
	}
}

// An explicit path is never rewritten: only the default is resolved against
// the session directory.
func TestSearchToolsKeepExplicitPath(t *testing.T) {
	sessionDir := t.TempDir()
	otherDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(otherDir, "b.txt"), []byte("needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessionDir, "a.txt"), []byte("needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := Grep{WorkingDir: sessionDir}.Execute(context.Background(),
		json.RawMessage(`{"pattern":"needle","path":`+jsonString(otherDir)+`,"output_mode":"content"}`))
	if err != nil || res.IsError {
		t.Fatalf("grep: err=%v isErr=%v content=%q", err, res.IsError, res.Content)
	}
	if !strings.Contains(res.Content, "b.txt") || strings.Contains(res.Content, "a.txt") {
		t.Errorf("grep ignored the explicit path: %q", res.Content)
	}
}
