package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCompanionGuardReset(t *testing.T) {
	g := newCompanionGuardState()
	g.fired = true
	g.reset()
	if g.fired {
		t.Error("expected fired=false after reset")
	}
}

func TestNormalizeCompanionPath(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		input, want string
	}{
		{"foo.go", filepath.Join(wd, "foo.go")},
		{"./foo.go", filepath.Join(wd, "foo.go")},
		{"dir/../foo.go", filepath.Join(wd, "foo.go")},
		{"/abs/path/foo.go", "/abs/path/foo.go"},
	}
	for _, tt := range tests {
		if got := normalizeCompanionPath(wd, tt.input); got != tt.want {
			t.Errorf("normalizePath(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}

	if got := normalizeCompanionPath("", "foo.go"); got != "foo.go" {
		t.Errorf("normalizePath(empty workDir, relative) = %q, want %q", got, "foo.go")
	}
}
