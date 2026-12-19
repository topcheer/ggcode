//go:build darwin

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// clipboardFilePaths shells out to osascript. A wedged helper used to hang the
// Wails binding forever; the call is now bounded and the helper is killed.
func TestClipboardFilePathsIsBoundedByDeadline(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "osascript")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	oldTimeout := clipboardOSScriptTimeout
	clipboardOSScriptTimeout = 300 * time.Millisecond
	defer func() { clipboardOSScriptTimeout = oldTimeout }()

	start := time.Now()
	_, err := clipboardFilePaths()
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected an error from the stalled osascript, got success")
	}
	if elapsed > 5*time.Second {
		t.Fatalf("clipboardFilePaths returned after %s; the 300ms deadline was not enforced", elapsed)
	}
}
