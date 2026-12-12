package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNewVendorCreatedAfterLoadIsPersisted pins the onboarding path for a
// custom provider: the vendor does not exist when the config is loaded, so it
// has no load-time snapshot entry. It used to be dropped from the global
// vendors file while the selection pointing at it was saved, and the next
// start failed with `vendor "x" is not configured`.
func TestNewVendorCreatedAfterLoadIsPersisted(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	path := ConfigPath()

	cfg, err := LoadWithInstance(path, "")
	if err != nil {
		t.Fatalf("loading fresh config: %v", err)
	}
	if err := cfg.AddVendor("acme", "Acme", "sk-acme-vendor"); err != nil {
		t.Fatalf("AddVendor: %v", err)
	}
	if err := cfg.AddEndpoint("acme", "default", "openai", "http://127.0.0.1:9/v1", "sk-acme-endpoint"); err != nil {
		t.Fatalf("AddEndpoint: %v", err)
	}
	if err := cfg.SetActiveSelection("acme", "default", "acme-model"); err != nil {
		t.Fatalf("SetActiveSelection: %v", err)
	}
	if err := cfg.SaveScoped("global"); err != nil {
		t.Fatalf("SaveScoped: %v", err)
	}

	if _, err := os.Stat(VendorsPath(ConfigDir())); err != nil {
		t.Fatalf("a vendor created after load must be written to vendors.yaml: %v", err)
	}

	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("reloading: %v", err)
	}
	resolved, err := reloaded.ResolveActiveEndpoint()
	if err != nil {
		t.Fatalf("the saved selection must resolve after reload: %v", err)
	}
	if reloaded.Vendor != "acme" || reloaded.Endpoint != "default" || reloaded.Model != "acme-model" {
		t.Fatalf("selection = %q/%q/%q, want acme/default/acme-model", reloaded.Vendor, reloaded.Endpoint, reloaded.Model)
	}
	if resolved.APIKey != "sk-acme-endpoint" {
		t.Fatal("the endpoint credential must survive the reload")
	}

	// Keys live in keys.env, never in the YAML files.
	for _, file := range []string{path, VendorsPath(ConfigDir())} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "sk-acme") {
			t.Fatalf("%s must not contain a plaintext API key:\n%s", filepath.Base(file), data)
		}
	}
	keys, err := os.ReadFile(KeysEnvPath())
	if err != nil || !strings.Contains(string(keys), "sk-acme-endpoint") {
		t.Fatalf("keys.env must hold the endpoint key, got err=%v content=%q", err, keys)
	}
}
