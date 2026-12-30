package acp

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	// Removed after the run, not deferred: a deferred call never runs past
	// os.Exit (leftover "acp-test-home-*" dirs piled up in $TMPDIR).
	home := ""
	if h, err := os.MkdirTemp("", "acp-test-home-"); err == nil {
		home = h
		os.Setenv("HOME", home)
	}
	code := m.Run()
	if home != "" {
		_ = os.RemoveAll(home)
	}
	os.Exit(code)
}
