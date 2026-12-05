package agent

import (
	"testing"
)

func TestCommandIsBuildLike(t *testing.T) {
	tests := []struct {
		cmd  string
		want bool
	}{
		{"go build ./...", true},
		{"go test ./...", true},
		{"go vet ./...", true},
		{"make build", true},
		{"npm run build", true},
		{"cargo build", true},
		{"pytest", true},
		{"echo hello", false},
		{"ls -la", false},
		{"git status", false},
		{"", false},
	}
	for _, tt := range tests {
		got := commandIsBuildLike(map[string]interface{}{"command": tt.cmd})
		if got != tt.want {
			t.Errorf("commandIsBuildLike(%q) = %v, want %v", tt.cmd, got, tt.want)
		}
	}
}

func TestExtractFileOpsMkdirTarget(t *testing.T) {

	got := extractFileOpsMkdirTarget(map[string]interface{}{
		"operations": []interface{}{
			map[string]interface{}{"action": "mkdir", "source": "foo"},
		},
	})
	if got != "foo" {
		t.Fatalf("expected 'foo', got %q", got)
	}

	got = extractFileOpsMkdirTarget(map[string]interface{}{
		"operations": []interface{}{
			map[string]interface{}{"action": "delete", "source": "foo"},
		},
	})
	if got != "" {
		t.Fatalf("expected empty for non-mkdir, got %q", got)
	}

	got = extractFileOpsMkdirTarget(nil)
	if got != "" {
		t.Fatalf("expected empty for nil, got %q", got)
	}
}
