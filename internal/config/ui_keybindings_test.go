package config

import (
	"testing"

	"gopkg.in/yaml.v3"
)

func TestUIConfigKeybindingsParse(t *testing.T) {
	var cfg Config
	src := []byte("ui:\n  keybindings:\n    palette.open: alt+p\n    toasts.open: ctrl+alt+t\n")
	if err := yaml.Unmarshal(src, &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got := cfg.UI.Keybindings["palette.open"]; got != "alt+p" {
		t.Fatalf("palette.open = %q, want alt+p", got)
	}
	if got := cfg.UI.Keybindings["toasts.open"]; got != "ctrl+alt+t" {
		t.Fatalf("toasts.open = %q, want ctrl+alt+t", got)
	}
}
