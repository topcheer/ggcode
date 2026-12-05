package agent

import (
	"encoding/json"
	"testing"
)

func TestExtractFileHint(t *testing.T) {
	tests := []struct {
		name string
		args string
		want string
	}{
		{
			name: "path field",
			args: `{"path": "/src/main.go"}`,
			want: "/src/main.go",
		},
		{
			name: "file_path field",
			args: `{"file_path": "/src/main.go"}`,
			want: "/src/main.go",
		},
		{
			name: "no path",
			args: `{"pattern": "TODO"}`,
			want: "",
		},
		{
			name: "empty args",
			args: ``,
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractFileHint("read_file", []byte(tt.args))
			if got != tt.want {
				t.Errorf("extractFileHint() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestProductiveTools(t *testing.T) {
	productive := []string{"edit_file", "write_file", "run_command", "git_commit", "notebook_edit"}
	for _, tool := range productive {
		if !productiveTools[tool] {
			t.Errorf("%s should be productive", tool)
		}
	}

	nonProductive := []string{"read_file", "search_files", "grep", "glob", "list_directory"}
	for _, tool := range nonProductive {
		if productiveTools[tool] {
			t.Errorf("%s should not be productive", tool)
		}
	}
}

func TestExtractFileHintJSON(t *testing.T) {
	args, _ := json.Marshal(map[string]interface{}{
		"path": "/some/file.go",
		"edits": []map[string]string{
			{"old_text": "foo", "new_text": "bar"},
		},
	})
	got := extractFileHint("multi_edit_file", args)
	if got != "/some/file.go" {
		t.Errorf("extractFileHint with nested JSON = %q, want /some/file.go", got)
	}
}

func TestExtractFileHints(t *testing.T) {

	batch := []byte(`{"files":[{"path":"/a.go","offset":1,"limit":10},{"path":"/b.go"},{"path":"/c.go"},{"path":"/d.go"}]}`)
	got := extractFileHints("multi_file_read", batch)
	want := []string{"/a.go", "/b.go", "/c.go", "/d.go"}
	if len(got) != len(want) {
		t.Fatalf("batch: got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("batch[%d] = %q, want %q", i, got[i], want[i])
		}
	}

	single := extractFileHints("read_file", []byte(`{"path":"/x.go","offset":5}`))
	if len(single) != 1 || single[0] != "/x.go" {
		t.Errorf("single: got %v, want [/x.go]", single)
	}

	if got := extractFileHints("multi_file_read", []byte(`{"files": not-json`)); got != nil {
		t.Errorf("malformed: got %v, want nil", got)
	}

	if got := extractFileHints("multi_file_read", []byte(`{"files":[]}`)); got != nil {
		t.Errorf("empty batch: got %v, want nil", got)
	}
}

func TestDetectResearchMode(t *testing.T) {
	researchTasks := []string{
		"Research the latest trends in AI agents",
		"Analyze the codebase for security gaps",
		"Audit the authentication flow",
		"Investigate memory leak in goroutines",
		"Explore competitor implementations",
		"Evaluate different caching strategies",
		"Assess the impact of the refactoring",
		"Compare performance before and after optimization",
		"Benchmark the new parser against the old one",
		"Review the API for consistency",
	}
	for _, task := range researchTasks {
		if !detectResearchMode(task) {
			t.Errorf("detectResearchMode(%q) = false, want true", task)
		}
	}

	implTasks := []string{
		"Fix the bug in the login handler",
		"Add a new endpoint for user profiles",
		"Build the dashboard component",
		"Deploy the service to production",
		"Refactor the database connection pool",
	}
	for _, task := range implTasks {
		if detectResearchMode(task) {
			t.Errorf("detectResearchMode(%q) = true, want false", task)
		}
	}
}

func TestExtractWrittenPaths(t *testing.T) {
	got := extractWrittenPaths(`{"written_files":1,"written_paths":["/a.go"],"failed_files":1,"failed_paths":["/b.go"]}`)
	if len(got) != 1 || got[0] != "/a.go" {
		t.Fatalf("expected [/a.go], got %v", got)
	}
	if extractWrittenPaths("no json here") != nil {
		t.Fatal("non-JSON body must return nil")
	}
	if extractWrittenPaths(`{"ok":true}`) != nil {
		t.Fatal("body without written_paths must return nil")
	}
}
