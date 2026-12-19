//go:build windows

package update

import (
	"os"
	"path/filepath"
	"testing"
)

// The Windows entry point takes the rename-aside path; the semantics are
// exercised on every platform by the replaceBinaryFor tests, this one pins
// that replaceBinary dispatches to it on Windows.
func TestReplaceBinaryOnWindowsUsesRenameAside(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "ggcode.exe")
	writeFile(t, target, "OLD-IMAGE")

	if err := replaceBinary(target, []byte("NEW-IMAGE")); err != nil {
		t.Fatalf("replaceBinary: %v", err)
	}
	if got := readFile(t, target); got != "NEW-IMAGE" {
		t.Fatalf("target = %q, want the new image", got)
	}
	if _, err := os.Stat(target + ".old"); !os.IsNotExist(err) {
		t.Fatalf(".old must be removed once it is no longer mapped (stat err=%v)", err)
	}
}
