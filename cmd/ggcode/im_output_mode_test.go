package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/util"
)

// The /im panel's output-mode callbacks write the config and switch the live
// runtime: o persists im.output_mode and the emitter (which forwards the mode
// to the manager), O persists the adapter override and reloads the manager's
// per-adapter modes; a rejected mode changes nothing (tui2-retirement S4#18).
func TestOpenTUIIMOutputModeCallbacksPersistAndApply(t *testing.T) {
	withIMOutputModeHome(t)
	cfgPath := filepath.Join(homeDir(t), ".ggcode", "ggcode.yaml")
	os.WriteFile(cfgPath, []byte("language: en\nim:\n  adapters:\n    slack-team:\n      platform: slack\n      enabled: true\n"), 0o644)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	mgr := im.NewManager()
	emitter := im.NewIMEmitter(mgr, "en", "")

	if got := emitter.OutputMode(); got != "verbose" {
		t.Fatalf("default emitter mode = %q, want verbose", got)
	}
	for _, mode := range []string{"quiet", "summary", "verbose"} {
		if err := setOpenTUIIMOutputMode(cfg, emitter, mode); err != nil {
			t.Fatalf("setOpenTUIIMOutputMode(%q): %v", mode, err)
		}
		if got := emitter.OutputMode(); got != mode {
			t.Fatalf("emitter mode = %q, want %q", got, mode)
		}
		if got := mgr.OutputMode(); got != mode {
			t.Fatalf("manager global after emitter.SetOutputMode(%q) = %q, want %q", mode, got, mode)
		}
		if got := mgr.ResolveOutputMode("not-started", mgr.OutputMode()); got != mode {
			t.Fatalf("an adapter without an override must follow the global: %q", got)
		}
		reloaded, err := config.Load(cfgPath)
		if err != nil {
			t.Fatalf("reload: %v", err)
		}
		if got := reloaded.IM.OutputMode; got != mode {
			t.Fatalf("on-disk im.output_mode = %q, want %q", got, mode)
		}
	}
	if err := setOpenTUIIMOutputMode(cfg, emitter, "loud"); err == nil {
		t.Fatal("an unknown global mode must be rejected")
	}
	if got := emitter.OutputMode(); got != "verbose" {
		t.Fatalf("a rejected mode changed the emitter: %q", got)
	}

	if err := setOpenTUIIMAdapterOutputMode(cfg, mgr, "slack-team", "summary"); err != nil {
		t.Fatalf("setOpenTUIIMAdapterOutputMode: %v", err)
	}
	if got := mgr.ResolveOutputMode("slack-team", "verbose"); got != "summary" {
		t.Fatalf("runtime did not pick up the adapter override: %q", got)
	}
	reloaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	a, ok := reloaded.GetIMAdapter("slack-team")
	if !ok || a.OutputMode != "summary" {
		t.Fatalf("on-disk adapter output_mode = %+v, want summary", a)
	}
	// Back to inherit: the override is cleared on disk and in the runtime.
	if err := setOpenTUIIMAdapterOutputMode(cfg, mgr, "slack-team", ""); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if got := mgr.ResolveOutputMode("slack-team", "quiet"); got != "quiet" {
		t.Fatalf("runtime kept a cleared override: %q", got)
	}
	reloaded, err = config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload after clear: %v", err)
	}
	if a, _ := reloaded.GetIMAdapter("slack-team"); a.OutputMode != "" {
		t.Fatalf("cleared override still on disk: %+v", a)
	}
	if err := setOpenTUIIMAdapterOutputMode(cfg, mgr, "nope", "quiet"); err == nil {
		t.Fatal("an unknown adapter must be rejected")
	}
	if err := setOpenTUIIMOutputMode(nil, emitter, "quiet"); err == nil {
		t.Fatal("a nil config must be rejected")
	}
}

// The startup wiring feeds the configured per-adapter modes to the runtime
// alongside the enabled flags.
func TestIMAdapterOutputModesFromConfig(t *testing.T) {
	modes := imAdapterOutputModes(config.IMConfig{Adapters: map[string]config.IMAdapterConfig{
		"slack-team": {OutputMode: "summary"},
		"tg-team":    {OutputMode: "  "},
		"qq-team":    {},
	}})
	if len(modes) != 1 || modes["slack-team"] != "summary" {
		t.Fatalf("modes = %v, want only slack-team=summary", modes)
	}
	mgr := im.NewManager()
	applyOpenTUIIMOutputModes(nil, mgr)
	applyOpenTUIIMOutputModes(&config.Config{}, mgr)
	if got := mgr.ResolveOutputMode("slack-team", "verbose"); got != "verbose" {
		t.Fatalf("without overrides the global applies: %q", got)
	}
}

func homeDir(t *testing.T) string {
	t.Helper()
	home := util.HomeDir()
	if home == "" {
		t.Fatal("home directory unavailable")
	}
	return home
}

func withIMOutputModeHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	orig := util.HomeDir()
	t.Setenv("HOME", home)
	t.Cleanup(func() { os.Setenv("HOME", orig) })
	if err := os.MkdirAll(filepath.Join(home, ".ggcode"), 0o755); err != nil {
		t.Fatal(err)
	}
}
