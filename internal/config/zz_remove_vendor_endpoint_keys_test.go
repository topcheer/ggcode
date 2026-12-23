package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// RemoveVendor used to clear only the vendor-level key ref: endpoint-scoped
// refs (${VENDOR_EP_API_KEY}) stayed in keys.env and in the process env, so a
// deleted vendor left its endpoint secrets behind (#6222 review blocker).
func TestRemoveVendorClearsEndpointScopedKeys(t *testing.T) {
	dir := t.TempDir()
	keysEnvPathOverride = filepath.Join(dir, "keys.env")
	defer func() { keysEnvPathOverride = "" }()

	secrets := []string{"sk-DEFAULT-KEY", "sk-EU-KEY"}
	c := testConfig2105(t, "rmv")
	for _, ep := range []struct{ name, key string }{{"default", secrets[0]}, {"eu", secrets[1]}} {
		if err := c.AddEndpoint("rmv", ep.name, "openai", "https://rmv.example/"+ep.name, ep.key); err != nil {
			t.Fatalf("AddEndpoint %s: %v", ep.name, err)
		}
	}
	before, err := os.ReadFile(filepath.Join(dir, "keys.env"))
	if err != nil {
		t.Fatalf("keys.env before: %v", err)
	}
	for _, key := range secrets {
		if !strings.Contains(string(before), key) {
			t.Fatalf("precondition: keys.env must hold %s:\n%s", key, before)
		}
	}

	if err := c.RemoveVendor("rmv"); err != nil {
		t.Fatalf("RemoveVendor: %v", err)
	}

	after, err := os.ReadFile(filepath.Join(dir, "keys.env"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("keys.env after: %v", err)
	}
	for _, key := range secrets {
		if strings.Contains(string(after), key) {
			t.Fatalf("removed vendor's endpoint key %s still in keys.env:\n%s", key, after)
		}
	}
	for _, kv := range os.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		for _, key := range secrets {
			if strings.Contains(value, key) {
				t.Fatalf("%s still carries the removed vendor's key after RemoveVendor", name)
			}
		}
	}
	if len(c.Vendors) != 0 {
		t.Fatalf("vendor still configured: %v", c.Vendors)
	}
}
