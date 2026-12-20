package tool

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	if home, err := os.MkdirTemp("", "tool-test-home-"); err == nil {
		defer os.RemoveAll(home)
		os.Setenv("HOME", home)
	}
	// Tests run without the resident screen ring unless they install a fake
	// with stubScreenRing: the probe paths they stub must stay in charge,
	// and no test may start a real capture stream on the desktop.
	screenRingSourceFn = func() *screenRingSource { return nil }
	os.Exit(m.Run())
}
