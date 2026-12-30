package wailskit

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	os.Setenv("GGCODE_WAILSKIT_DISABLE_A2A", "1")
	// Removed after the run, not deferred: a deferred call never runs past
	// os.Exit (leftover "wailskit-test-home-*" dirs piled up in $TMPDIR).
	home := ""
	if h, err := os.MkdirTemp("", "wailskit-test-home-"); err == nil {
		home = h
		os.Setenv("HOME", home)
	}
	code := m.Run()
	if home != "" {
		_ = os.RemoveAll(home)
	}
	os.Unsetenv("GGCODE_WAILSKIT_DISABLE_A2A")
	os.Exit(code)
}
