package config

import (
	"path/filepath"
	"testing"
)

// newIMKeyDeleteConfig saves a default config with one adapter that has two
// env keys and two extra keys.
func newIMKeyDeleteConfig(t *testing.T) (*Config, string) {
	t.Helper()
	withTestHome(t)
	path := filepath.Join(t.TempDir(), "ggcode.yaml")
	cfg := DefaultConfig()
	cfg.FilePath = path
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save returned error: %v", err)
	}
	if err := cfg.AddIMAdapter("bot", IMAdapterConfig{
		Enabled:  true,
		Platform: "custom",
		Extra:    map[string]interface{}{"keep": "k", "drop": "d"},
		Env:      map[string]string{"KEEP_ME": "1", "DROP_ME": "2"},
	}); err != nil {
		t.Fatalf("AddIMAdapter returned error: %v", err)
	}
	return cfg, path
}

// S4#21: DeleteIMAdapterEnv removes exactly the named key - in memory and on
// disk - and leaves the rest of the env block and the adapter alone.
func TestDeleteIMAdapterEnvRemovesOnlyTheNamedKey(t *testing.T) {
	cfg, path := newIMKeyDeleteConfig(t)
	if err := cfg.DeleteIMAdapterEnv("bot", "DROP_ME"); err != nil {
		t.Fatalf("DeleteIMAdapterEnv returned error: %v", err)
	}
	adapter, ok := cfg.GetIMAdapter("bot")
	if !ok {
		t.Fatalf("adapter missing after the delete")
	}
	if _, still := adapter.Env["DROP_ME"]; still {
		t.Fatalf("DROP_ME still in memory: %#v", adapter.Env)
	}
	if adapter.Env["KEEP_ME"] != "1" {
		t.Fatalf("KEEP_ME must survive: %#v", adapter.Env)
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	got := reloaded.IM.Adapters["bot"]
	if _, still := got.Env["DROP_ME"]; still {
		t.Fatalf("DROP_ME still on disk: %#v", got.Env)
	}
	if got.Env["KEEP_ME"] != "1" {
		t.Fatalf("KEEP_ME must survive on disk: %#v", got.Env)
	}
	if got.Platform != "custom" || got.Extra["keep"] != "k" || got.Extra["drop"] != "d" {
		t.Fatalf("delete must not touch the rest of the adapter: %#v", got)
	}
	for _, bad := range [][2]string{{"bot", ""}, {"bot", "   "}, {"nobody", "DROP_ME"}} {
		if err := cfg.DeleteIMAdapterEnv(bad[0], bad[1]); err == nil {
			t.Fatalf("DeleteIMAdapterEnv(%q, %q) must fail", bad[0], bad[1])
		}
	}
}

// DeleteIMAdapterExtra removes exactly the named extra key, in memory and on
// disk; the other keys (including the env block) survive.
func TestDeleteIMAdapterExtraRemovesOnlyTheNamedKey(t *testing.T) {
	cfg, path := newIMKeyDeleteConfig(t)
	if err := cfg.DeleteIMAdapterExtra("bot", "drop"); err != nil {
		t.Fatalf("DeleteIMAdapterExtra returned error: %v", err)
	}
	adapter, ok := cfg.GetIMAdapter("bot")
	if !ok {
		t.Fatalf("adapter missing after the delete")
	}
	if _, still := adapter.Extra["drop"]; still {
		t.Fatalf("drop still in memory: %#v", adapter.Extra)
	}
	if adapter.Extra["keep"] != "k" {
		t.Fatalf("keep must survive: %#v", adapter.Extra)
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	got := reloaded.IM.Adapters["bot"]
	if _, still := got.Extra["drop"]; still {
		t.Fatalf("drop still on disk: %#v", got.Extra)
	}
	if got.Extra["keep"] != "k" {
		t.Fatalf("keep must survive on disk: %#v", got.Extra)
	}
	if got.Env["KEEP_ME"] != "1" || got.Env["DROP_ME"] != "2" {
		t.Fatalf("delete must not touch the env block: %#v", got.Env)
	}
	for _, bad := range [][2]string{{"bot", ""}, {"nobody", "drop"}} {
		if err := cfg.DeleteIMAdapterExtra(bad[0], bad[1]); err == nil {
			t.Fatalf("DeleteIMAdapterExtra(%q, %q) must fail", bad[0], bad[1])
		}
	}
}
