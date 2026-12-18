package tui2

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsPreviewable(t *testing.T) {
	cases := []struct {
		name string
		mode os.FileMode
		want bool
	}{
		{name: "regular", mode: 0, want: true},
		{name: "regular perms", mode: 0o644, want: true},
		{name: "directory", mode: os.ModeDir | 0o755, want: false},
		{name: "symlink", mode: os.ModeSymlink | 0o777, want: false},
		{name: "fifo", mode: os.ModeNamedPipe | 0o600, want: false},
		{name: "socket", mode: os.ModeSocket, want: false},
		{name: "char device", mode: os.ModeDevice | os.ModeCharDevice, want: false},
		{name: "block device", mode: os.ModeDevice, want: false},
	}
	for _, tc := range cases {
		if got := isPreviewable(tc.mode); got != tc.want {
			t.Fatalf("isPreviewable(%s) = %t, want %t", tc.name, got, tc.want)
		}
	}
}

func TestFileTypeLabel(t *testing.T) {
	cases := []struct {
		name string
		mode os.FileMode
		want string
	}{
		{name: "directory", mode: os.ModeDir | 0o755, want: "Directory"},
		{name: "symlink", mode: os.ModeSymlink | 0o777, want: "Symbolic link"},
		{name: "fifo", mode: os.ModeNamedPipe | 0o600, want: "Named pipe (FIFO)"},
		{name: "socket", mode: os.ModeSocket, want: "Socket"},
		{name: "device", mode: os.ModeDevice, want: "Device"},
	}
	for _, tc := range cases {
		if got := fileTypeLabel(tc.mode); got != tc.want {
			t.Fatalf("fileTypeLabel(%s) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestFilePreviewSampleReadsRegularFile covers the normal path and the byte
// cap: the preview must never pull in more than filePreviewBytes.
func TestFilePreviewSampleReadsRegularFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "note.txt")
	body := strings.Repeat("a", filePreviewBytes+1024)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	sample, info, err := filePreviewSample(path)
	if err != nil {
		t.Fatalf("filePreviewSample: %v", err)
	}
	if !isPreviewable(info.Mode()) {
		t.Fatalf("regular file reported as not previewable: %v", info.Mode())
	}
	if len(sample) != filePreviewBytes {
		t.Fatalf("read %d bytes, want %d", len(sample), filePreviewBytes)
	}
}

// TestFilePreviewSampleMissingFile keeps the error path that the detail pane
// renders as "Cannot read file".
func TestFilePreviewSampleMissingFile(t *testing.T) {
	if _, _, err := filePreviewSample(filepath.Join(t.TempDir(), "gone")); err == nil {
		t.Fatal("filePreviewSample on a missing file returned no error")
	}
}
