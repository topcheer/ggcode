package util

import (
	"testing"
)

func TestHomeDir_RespectsEnv(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	home := HomeDir()
	if home != tmpDir {
		t.Errorf("expected %q, got %q", tmpDir, home)
	}
}
func TestConfigDir(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	cfg := ConfigDir()
	expected := tmpDir + "/.ggcode"
	if cfg != expected {
		t.Errorf("expected %q, got %q", expected, cfg)
	}
}

// An empty HOME (and no profile fallback) must not panic and must not invent a
// config dir.
func TestConfigDir_EmptyHome(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	if got := ConfigDir(); got != "" {
		t.Fatalf("ConfigDir() with empty HOME = %q, want empty", got)
	}
}
