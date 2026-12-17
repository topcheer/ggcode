package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProfilePathListAndName(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	def, err := ProfilePath("default")
	if err != nil {
		t.Fatalf("ProfilePath(default): %v", err)
	}
	if def != ConfigPath() {
		t.Fatalf("default profile = %q, want %q", def, ConfigPath())
	}
	work, err := ProfilePath("work")
	if err != nil {
		t.Fatalf("ProfilePath(work): %v", err)
	}
	want := filepath.Join(home, ".ggcode", "profiles", "work.yaml")
	if work != want {
		t.Fatalf("work profile = %q, want %q", work, want)
	}
	if _, err := ProfilePath("../evil"); err == nil {
		t.Fatal("path traversal profile name must be rejected")
	}

	if err := os.MkdirAll(filepath.Dir(work), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"work.yaml", "alt.yml", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(filepath.Dir(work), name), []byte("vendor: test\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	names := ListProfiles()
	if len(names) != 2 || names[0] != "alt" || names[1] != "work" {
		t.Fatalf("ListProfiles = %v, want [alt work]", names)
	}
	if got := ProfileNameForPath(work); got != "work" {
		t.Fatalf("ProfileNameForPath(work) = %q", got)
	}
	if got := ProfileNameForPath(ConfigPath()); got != "default" {
		t.Fatalf("ProfileNameForPath(default) = %q", got)
	}
}
