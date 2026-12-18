package permission

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mustJSON(t *testing.T, v map[string]interface{}) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPathSignature(t *testing.T) {
	tmp := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmp, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Every path maps to its own symlink-resolved absolute spelling: no
	// "*.go" or "*_test.go" widening, and extensionless paths no longer
	// collapse onto their directory.
	inputs := []string{
		filepath.Join(tmp, "foo.go"),
		filepath.Join(tmp, "bar.go"),
		filepath.Join(tmp, "sub", "baz.go"),
		filepath.Join(tmp, "handler_test.go"),
		filepath.Join(tmp, "README.md"),
		filepath.Join(tmp, "config"),
		filepath.Join(tmp, "authorized_keys"),
	}
	seen := map[string]string{}
	for _, in := range inputs {
		if err := os.WriteFile(in, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		want, err := filepath.EvalSymlinks(in)
		if err != nil {
			t.Fatal(err)
		}
		got := pathSignature(in)
		if got != want {
			t.Errorf("pathSignature(%q) = %q, want %q", in, got, want)
		}
		if prev, dup := seen[got]; dup {
			t.Errorf("pathSignature(%q) and pathSignature(%q) both = %q", in, prev, got)
		}
		seen[got] = in
	}
	if got := pathSignature(""); got != "" {
		t.Errorf("pathSignature(\"\") = %q, want empty", got)
	}
}

func TestCommandSignature(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"go build ./...", "go build"},
		{"git status", "git status"},
		{"ls -la", "ls -la"},
		{"npm", "npm"},
		{"", ""},
	}
	for _, tt := range tests {
		got := commandSignature(tt.input)
		if got != tt.want {
			t.Errorf("commandSignature(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestMakeKey_FileTool(t *testing.T) {
	input := mustJSON(t, map[string]interface{}{"file_path": "/project/src/main.go"})
	key, ok := MakeKey("edit_file", input)
	if !ok {
		t.Fatal("expected ok=true")
	}
	want := "edit_file:/project/src/main.go"
	if key != want {
		t.Errorf("MakeKey = %q, want %q", key, want)
	}
}

func TestMakeKey_CommandTool(t *testing.T) {
	input := mustJSON(t, map[string]interface{}{"command": "go test ./..."})
	key, ok := MakeKey("run_command", input)
	if !ok {
		t.Fatal("expected ok=true")
	}
	want := "run_command:go test"
	if key != want {
		t.Errorf("MakeKey = %q, want %q", key, want)
	}
}

func TestMakeKey_NoPath(t *testing.T) {

	input := mustJSON(t, map[string]interface{}{"query": "something"})
	key, ok := MakeKey("code_search", input)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if !strings.HasPrefix(key, "code_search:") {
		t.Errorf("MakeKey = %q, want signed key with %q prefix", key, "code_search:")
	}
}

func TestApprovalMemory_AutoApproveAfterThreshold(t *testing.T) {
	am := NewApprovalMemory()
	input := mustJSON(t, map[string]interface{}{"file_path": "/project/src/handler.go"})

	if am.ShouldAutoApprove("edit_file", input) {
		t.Fatal("should not auto-approve initially")
	}

	for i := 0; i < 3; i++ {
		am.RecordApproval("edit_file", input)
	}

	if !am.ShouldAutoApprove("edit_file", input) {
		t.Fatal("should auto-approve after 3 approvals")
	}

	// A sibling with the same extension is a different path: approving one
	// file three times must not free the whole directory/*.go family.
	input2 := mustJSON(t, map[string]interface{}{"file_path": "/project/src/other.go"})
	if am.ShouldAutoApprove("edit_file", input2) {
		t.Fatal("a different file in the same directory must not be auto-approved")
	}
}

func TestApprovalMemory_DenyResetsCount(t *testing.T) {
	am := NewApprovalMemory()
	input := mustJSON(t, map[string]interface{}{"file_path": "/project/src/main.go"})

	am.RecordApproval("edit_file", input)
	am.RecordApproval("edit_file", input)

	am.RecordDeny("edit_file", input)

	if am.ShouldAutoApprove("edit_file", input) {
		t.Fatal("should not auto-approve after deny reset")
	}

	for i := 0; i < 3; i++ {
		am.RecordApproval("edit_file", input)
	}
	if !am.ShouldAutoApprove("edit_file", input) {
		t.Fatal("should auto-approve after 3 more approvals post-deny")
	}
}

func TestApprovalMemory_DifferentToolsSeparate(t *testing.T) {
	am := NewApprovalMemory()
	input := mustJSON(t, map[string]interface{}{"file_path": "/project/src/main.go"})

	for i := 0; i < 3; i++ {
		am.RecordApproval("edit_file", input)
	}

	if am.ShouldAutoApprove("write_file", input) {
		t.Fatal("different tool should not be auto-approved")
	}
}

func TestApprovalMemory_Reset(t *testing.T) {
	am := NewApprovalMemory()
	input := mustJSON(t, map[string]interface{}{"command": "go test ./..."})

	for i := 0; i < 3; i++ {
		am.RecordApproval("run_command", input)
	}
	if !am.ShouldAutoApprove("run_command", input) {
		t.Fatal("should be auto-approved before reset")
	}

	am.Reset()

	if am.ShouldAutoApprove("run_command", input) {
		t.Fatal("should not be auto-approved after reset")
	}
}

func TestApprovalMemory_NilSafe(t *testing.T) {
	var am *ApprovalMemory
	input := mustJSON(t, map[string]interface{}{"file_path": "/x.go"})

	if am.ShouldAutoApprove("edit_file", input) {
		t.Fatal("nil receiver should not auto-approve")
	}
	am.RecordApproval("edit_file", input)
	am.RecordDeny("edit_file", input)
	am.Reset()
}

func TestApprovalMemory_AutoApprovedKeys(t *testing.T) {
	am := NewApprovalMemory()
	input1 := mustJSON(t, map[string]interface{}{"file_path": "/project/src/a.go"})
	input2 := mustJSON(t, map[string]interface{}{"command": "npm test"})

	for i := 0; i < 3; i++ {
		am.RecordApproval("edit_file", input1)
		am.RecordApproval("run_command", input2)
	}

	keys := am.AutoApprovedKeys()
	if len(keys) != 2 {
		t.Fatalf("expected 2 auto-approved keys, got %d: %v", len(keys), keys)
	}
}
