//go:build darwin && goolm

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #1188/#1200: disabling the global hotkey persists the preference. When the
// persist fails the previously-enabled flag is restored BEFORE the hotkey is
// re-registered, so the user keeps a working hotkey instead of a half-applied
// "off" that a later toggle could not bring back.
func TestIssue1188_DisablePersistFailureRestoresAndReregistersHotkey(t *testing.T) {
	a := newIssue615App(t, true, nil)

	// Make dc.Save() fail without touching production code: $HOME/.ggcode is a
	// regular file, so the MkdirAll inside Save is refused.
	blocked := t.TempDir()
	if err := os.WriteFile(filepath.Join(blocked, ".ggcode"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", blocked)
	t.Cleanup(a.stopHotkeyPoller)

	err := a.SetGlobalHotkeyEnabled(false)
	if err == nil || !strings.Contains(err.Error(), "persist global hotkey setting") {
		t.Fatalf("SetGlobalHotkeyEnabled(false) = %v, want persist failure", err)
	}
	if !a.dc.IsGlobalHotkeyEnabled() {
		t.Fatal("persisted hotkey preference must roll back to enabled after a failed save (#1188)")
	}
	if !hotkeyPollerRunning() {
		t.Fatal("rollback must re-register the previously-enabled hotkey: poller not running (#1200)")
	}
}
