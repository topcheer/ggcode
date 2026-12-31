// paths regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"encoding/json"
	"runtime"
	"slices"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from zz_issue2171_test.go ----

func TestCausalErrorFilesWindowsPaths(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want string
	}{
		{"drive letter", "error[E0308]: mismatched\n  --> C:\\src\\api.rs:12:5", "C:/src/api.rs"},
		{"relative backslash", "error: cannot borrow\n --> src\\main.rs:3:9", "src/main.rs"},
		{"go dot-backslash", ".\\internal\\foo.go:10:2: undefined: x", "internal/foo.go"},
		{"tsc paren form", "C:\\src\\api.ts(12,3): error TS2322", "C:/src/api.ts"},
		{"posix control", "src/api.go:12:2: undefined: x", "src/api.go"},
		{"posix jsx", "src/App.jsx:4:10: Cannot find module", "src/App.jsx"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := extractErrorFiles(c.out)
			found := false
			for _, f := range files {
				if f == c.want {
					found = true
				}
			}
			if !found {
				t.Fatalf("extractErrorFiles(%q) = %v, want %q (normalized) present", c.out, files, c.want)
			}
		})
	}
}

// ---- from zz_issue4007_test.go ----

var issue4007SampleArgs = map[string]string{
	"edit_file":        `{"file_path": "a.go", "old_text": "x", "new_text": "y"}`,
	"write_file":       `{"path": "b.go", "content": "..."}`,
	"multi_edit_file":  `{"file_path": "c.go", "edits": []}`,
	"multi_file_edit":  `{"files": [{"path": "d.go", "old_text": "x", "new_text": "y"}]}`,
	"multi_file_write": `{"files": [{"path": "e.go", "content": "..."}]}`,
	"batch_replace":    `{"pattern": "x", "replacement": "y", "files": ["f.go", "g.go"]}`,
	"lsp_rename":       `{"path": "h.go", "line": 1, "character": 1, "new_name": "Renamed"}`,
	"file_ops":         `{"operations": [{"action": "move", "source": "i.go", "destination": "j.go"}]}`,
	"notebook_edit":    `{"notebook_path": "n.ipynb", "operation": "add"}`,
}

func TestIssue4007ExtractEditedPathsCoversSuperset(t *testing.T) {
	for name := range sourceMutatingTools {
		sample, ok := issue4007SampleArgs[name]
		if !ok {
			t.Errorf("no sample args for source-mutating tool %q - extend issue4007SampleArgs", name)
			continue
		}
		paths := extractEditedPaths(provider.ToolCallDelta{Name: name, Arguments: json.RawMessage(sample)})
		if len(paths) == 0 {
			t.Errorf("extractEditedPaths(%q) returned no paths; post-edit trackers starve silently (#4007)", name)
		}
	}
}

func TestIssue4007SpecificShapes(t *testing.T) {
	t.Run("batch_replace files is a string array", func(t *testing.T) {
		paths := extractEditedPaths(provider.ToolCallDelta{
			Name:      "batch_replace",
			Arguments: json.RawMessage(`{"pattern": "x", "replacement": "y", "files": ["f.go", "g.go", "h.go"]}`),
		})
		want := []string{"f.go", "g.go", "h.go"}
		if !slices.Equal(paths, want) {
			t.Errorf("batch_replace: got %v, want %v", paths, want)
		}
	})
	t.Run("file_ops move yields source and destination", func(t *testing.T) {
		paths := extractEditedPaths(provider.ToolCallDelta{
			Name: "file_ops",
			Arguments: json.RawMessage(`{"operations": [
				{"action": "move", "source": "old/x.go", "destination": "new/x.go"},
				{"action": "delete", "source": "gone.go"}
			]}`),
		})
		want := []string{"old/x.go", "new/x.go", "gone.go"}
		if !slices.Equal(paths, want) {
			t.Errorf("file_ops: got %v, want %v", paths, want)
		}
	})
	t.Run("multi_edit_file yields its target file", func(t *testing.T) {
		paths := extractEditedPaths(provider.ToolCallDelta{
			Name:      "multi_edit_file",
			Arguments: json.RawMessage(`{"file_path": "c.go", "edits": []}`),
		})
		if !slices.Equal(paths, []string{"c.go"}) {
			t.Errorf("multi_edit_file: got %v, want [c.go]", paths)
		}
	})
	t.Run("lsp_rename yields the symbol's file", func(t *testing.T) {
		paths := extractEditedPaths(provider.ToolCallDelta{
			Name:      "lsp_rename",
			Arguments: json.RawMessage(`{"path": "h.go", "line": 1, "character": 1, "new_name": "R"}`),
		})
		if !slices.Equal(paths, []string{"h.go"}) {
			t.Errorf("lsp_rename: got %v, want [h.go]", paths)
		}
	})
	t.Run("read_file is not an edit: dead branch removed", func(t *testing.T) {
		paths := extractEditedPaths(provider.ToolCallDelta{
			Name:      "read_file",
			Arguments: json.RawMessage(`{"path": "b.go"}`),
		})
		if len(paths) != 0 {
			t.Errorf("read_file: got %v, want none (extraction is for source-mutating tools only)", paths)
		}
	})
	t.Run("malformed arguments still yield nil", func(t *testing.T) {
		if p := extractEditedPaths(provider.ToolCallDelta{Name: "edit_file", Arguments: json.RawMessage(`{not-json`)}); p != nil {
			t.Errorf("malformed args: got %v, want nil", p)
		}
		if p := extractEditedPaths(provider.ToolCallDelta{Name: "edit_file"}); p != nil {
			t.Errorf("empty args: got %v, want nil", p)
		}
	})
}

// ---- from zz_issue714_test.go ----

func TestIssue714_CaseDistinctPathsPlatformAware(t *testing.T) {
	fold := batchPathFoldActive()
	switch runtime.GOOS {
	case "darwin", "windows":
		if !fold {
			t.Fatalf("pathFoldActive should be true on %s", runtime.GOOS)
		}
		if normalizeBatchPath("Config.yaml") != normalizeBatchPath("config.yaml") {
			t.Fatalf("case-insensitive platform: Config.yaml and config.yaml must match")
		}
	default:
		if fold {
			t.Fatalf("pathFoldActive should be false on %s", runtime.GOOS)
		}
		if normalizeBatchPath("Config.yaml") == normalizeBatchPath("config.yaml") {
			t.Fatalf("case-sensitive platform: Config.yaml and config.yaml are different files, must not fold")
		}
	}
}

func TestIssue714_FoldIsASCIIO(t *testing.T) {
	got := asciiFoldLower("Config.YAML")
	if got != "config.yaml" {
		t.Fatalf("asciiFoldLower = %q, want config.yaml", got)
	}

	if in, out := "配置/Config.yaml", asciiFoldLower("配置/Config.yaml"); len(in) != len(out) {
		t.Fatalf("byte length changed: %q -> %q", in, out)
	}
}

func TestIssue714_CaseSensitiveNoFalseConflict(t *testing.T) {
	calls := []provider.ToolCallDelta{
		{Name: "edit_file", Arguments: json.RawMessage(`{"file_path":"Config.yaml","old_text":"a","new_text":"b"}`)},
		{Name: "edit_file", Arguments: json.RawMessage(`{"file_path":"config.yaml","old_text":"a","new_text":"b"}`)},
	}
	conflicts := detectBatchEditConflicts(calls)
	if batchPathFoldActive() {
		if len(conflicts) == 0 {
			t.Fatalf("case-insensitive platform: expected a conflict for the same file")
		}
		return
	}
	if len(conflicts) != 0 {
		t.Fatalf("case-sensitive platform: Config.yaml vs config.yaml are different files, got false conflicts: %v", conflicts)
	}
}
