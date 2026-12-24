package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/util"
)

func loadIMOutputModeTestConfig(t *testing.T) (string, *Config) {
	t.Helper()
	withTestHome(t)
	home := util.HomeDir()
	cfgDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(cfgDir, "ggcode.yaml")
	yaml := "language: en\nim:\n  enabled: true\n  adapters:\n    slack-team:\n      platform: slack\n      enabled: true\n    tg-team:\n      platform: telegram\n      enabled: true\n      output_mode: compact\n"
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return cfgPath, cfg
}

// The per-adapter output_mode override persists to disk and can be cleared
// back to inherit; a mode that is not verbose/quiet/summary is rejected and
// changes nothing (tui2-retirement S4#18).
func TestSetIMAdapterOutputModePersistsAndValidates(t *testing.T) {
	cfgPath, cfg := loadIMOutputModeTestConfig(t)

	if err := cfg.SetIMAdapterOutputMode("slack-team", "summary"); err != nil {
		t.Fatalf("SetIMAdapterOutputMode: %v", err)
	}
	if got := adapterOutputMode(cfg, "slack-team"); got != "summary" {
		t.Fatalf("in-memory output_mode = %q, want summary", got)
	}
	reloaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := adapterOutputMode(reloaded, "slack-team"); got != "summary" {
		t.Fatalf("on-disk output_mode = %q, want summary", got)
	}

	// "" clears the override: the key is removed instead of written empty.
	if err := cfg.SetIMAdapterOutputMode("tg-team", ""); err != nil {
		t.Fatalf("clear: %v", err)
	}
	reloaded, err = Load(cfgPath)
	if err != nil {
		t.Fatalf("reload after clear: %v", err)
	}
	if got := adapterOutputMode(reloaded, "tg-team"); got != "" {
		t.Fatalf("cleared output_mode = %q, want empty", got)
	}
	imPath := IMPath(filepath.Dir(cfgPath))
	if data, err := os.ReadFile(imPath); err == nil && strings.Contains(string(data), "output_mode: compact") {
		t.Fatalf("stale override still on disk: %s", data)
	}

	if err := cfg.SetIMAdapterOutputMode("slack-team", "compact"); err == nil {
		t.Fatal("an unknown mode must be rejected")
	}
	if got := adapterOutputMode(cfg, "slack-team"); got != "summary" {
		t.Fatalf("a rejected mode changed the override: %q", got)
	}
	if err := cfg.SetIMAdapterOutputMode("nope", "quiet"); err == nil {
		t.Fatal("an unknown adapter must be rejected")
	}
}

// The global im.output_mode persists through the same save path as the
// im.output_mode config key.
func TestSetIMOutputModePersists(t *testing.T) {
	cfgPath, cfg := loadIMOutputModeTestConfig(t)
	for _, mode := range []string{"quiet", "summary", ""} {
		if err := cfg.SetIMOutputMode(mode); err != nil {
			t.Fatalf("SetIMOutputMode(%q): %v", mode, err)
		}
		reloaded, err := Load(cfgPath)
		if err != nil {
			t.Fatalf("reload after %q: %v", mode, err)
		}
		if got := reloaded.IM.OutputMode; got != mode {
			t.Fatalf("on-disk im.output_mode = %q, want %q", got, mode)
		}
	}
	if err := cfg.SetIMOutputMode("loud"); err == nil {
		t.Fatal("an unknown mode must be rejected")
	}
}

func adapterOutputMode(cfg *Config, name string) string {
	a, ok := cfg.GetIMAdapter(name)
	if !ok {
		return "<missing adapter " + name + ">"
	}
	return a.OutputMode
}
