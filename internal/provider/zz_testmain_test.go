package provider

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	// home is the throwaway HOME: removed after the run, not deferred - a
	// deferred call never runs past os.Exit (leftover "provider-test-home-*"
	// dirs accumulated in $TMPDIR until 2026-12-29).
	home := ""
	if h, err := os.MkdirTemp("", "provider-test-home-"); err == nil {
		home = h
		os.Setenv("HOME", home)
	}
	code := m.Run()
	if home != "" {
		_ = os.RemoveAll(home)
	}
	os.Exit(code)
}
