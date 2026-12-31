package image

import (
	"testing"
)

func TestCommandAvailable(t *testing.T) {

	if !commandAvailable("ls") {
		t.Error("expected ls to be available")
	}
	if commandAvailable("nonexistent-command-xyz-123") {
		t.Error("expected nonexistent command to not be available")
	}
}

func TestIsImageFileExtra(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"document.pdf", false},
		{"script.sh", false},
		{"noext", false},
	}
	for _, tt := range tests {
		got := IsImageFile(tt.path)
		if got != tt.want {
			t.Errorf("IsImageFile(%q) = %v, want %v", tt.path, got, tt.want)
		}
	}
}

func TestReadFile_NotFound(t *testing.T) {
	_, err := ReadFile("/nonexistent/image.png")
	if err == nil {
		t.Error("expected error for nonexistent file")
	}
}
