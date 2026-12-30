package tool

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	// Removed after the run, not deferred: a deferred call never runs past
	// os.Exit (leftover "tool-test-home-*" dirs piled up in $TMPDIR).
	home := ""
	if h, err := os.MkdirTemp("", "tool-test-home-"); err == nil {
		home = h
		os.Setenv("HOME", home)
	}
	// Tests run without the resident screen ring unless they install a fake
	// with stubScreenRing: the probe paths they stub must stay in charge,
	// and no test may start a real capture stream on the desktop.
	screenRingSourceFn = func() *screenRingSource { return nil }
	code := m.Run()
	if home != "" {
		_ = os.RemoveAll(home)
	}
	os.Exit(code)
}
