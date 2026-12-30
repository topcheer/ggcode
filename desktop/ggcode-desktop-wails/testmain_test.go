package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMain(m *testing.M) {
	// Removed after the run, not deferred: a deferred call never runs past
	// os.Exit (leftover dirs piled up in $TMPDIR).
	home, err := os.MkdirTemp("", "ggcode-desktop-test-home-")
	if err != nil {
		panic("test home setup: " + err.Error())
	}
	os.Setenv("HOME", home)

	os.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))

	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}
