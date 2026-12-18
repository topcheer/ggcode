package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// isolateEnvVar removes name from the process environment for the duration of
// the test and restores whatever was there before.
func isolateEnvVar(t *testing.T, name string) {
	t.Helper()
	orig, had := os.LookupEnv(name)
	if err := os.Unsetenv(name); err != nil {
		t.Fatalf("Unsetenv(%s) error = %v", name, err)
	}
	t.Cleanup(func() {
		if had {
			_ = os.Setenv(name, orig)
			return
		}
		_ = os.Unsetenv(name)
	})
}

// A plaintext key in YAML (A) next to a stale keys.env entry for the same
// variable (B): the migration must move A into keys.env, replacing B, so the
// effective key is A in the migrating process AND after a restart. Keeping B
// would have flipped the key from A to B on the next start.
func TestMigratePlaintextAPIKeys_YamlPlaintextOverridesStaleKeysEnv(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GGCODE_SKIP_AUTOCONFIG", "")
	isolateEnvVar(t, "ZAI_API_KEY")

	cfgDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(cfgDir, "ggcode.yaml")
	yaml := "vendor: zai\nendpoint: cn-coding-openai\nvendors:\n  zai:\n    api_key: yaml-plaintext-A\n    endpoints:\n      cn-coding-openai:\n        protocol: openai\n        base_url: https://example.com\n"
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(KeysEnvPath(), []byte("export ZAI_API_KEY='stale-keys-env-B'\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got := cfg.Vendors["zai"].APIKey; got != "yaml-plaintext-A" {
		t.Fatalf("effective key after migration = %q, want the yaml plaintext", got)
	}

	keysData, err := os.ReadFile(KeysEnvPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(keysData), "ZAI_API_KEY='yaml-plaintext-A'") {
		t.Errorf("keys.env was not updated with the yaml plaintext:\n%s", keysData)
	}
	if strings.Contains(string(keysData), "stale-keys-env-B") {
		t.Errorf("keys.env still carries the stale value:\n%s", keysData)
	}
	// Load moves the vendors section out to vendors.yaml; whichever file holds
	// it must carry the ${VAR} reference and no plaintext.
	var onDisk strings.Builder
	for _, p := range []string{cfgPath, VendorsPath(cfgDir)} {
		if cfgData, err := os.ReadFile(p); err == nil {
			onDisk.Write(cfgData)
		}
	}
	if !strings.Contains(onDisk.String(), "${ZAI_API_KEY}") {
		t.Errorf("config was not rewritten to the env reference:\n%s", onDisk.String())
	}
	if strings.Contains(onDisk.String(), "yaml-plaintext-A") {
		t.Errorf("plaintext key still in config:\n%s", onDisk.String())
	}

	// Restart: a fresh process does not inherit the variable the migration
	// exported above, so ${ZAI_API_KEY} must resolve from keys.env.
	if err := os.Unsetenv("ZAI_API_KEY"); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load() after restart error = %v", err)
	}
	if got := reloaded.Vendors["zai"].APIKey; got != "yaml-plaintext-A" {
		t.Fatalf("effective key after restart = %q, want the migrated plaintext (stale keys.env value must not resurface)", got)
	}
}
