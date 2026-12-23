package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

// The vendor confirm dialog promises "every endpoint and key under it": a
// vendor delete must clear every endpoint-scoped key, not only the vendor's
// own (#6222 review blocker - RemoveVendor used to skip the endpoints).
func TestConnectRemoveVendorClearsEveryEndpointKey(t *testing.T) {
	fv := newConnectFakeVendor(t)
	c, cfg, home, _ := newConnectTestHost(t, fv, "sk-default-KEY")
	if err := cfg.AddVendor("otherco", "OtherCo", ""); err != nil {
		t.Fatalf("AddVendor: %v", err)
	}
	if err := cfg.AddEndpoint("otherco", "default", "openai", fv.server.URL+"/other/v1", "sk-other-default-KEY"); err != nil {
		t.Fatalf("AddEndpoint default: %v", err)
	}
	if err := cfg.AddEndpoint("otherco", "eu", "openai", fv.server.URL+"/other/eu/v1", "sk-other-eu-KEY"); err != nil {
		t.Fatalf("AddEndpoint eu: %v", err)
	}

	if err := c.remove("vendor", "otherco", ""); err != nil {
		t.Fatalf("remove vendor otherco: %v", err)
	}

	keys, err := os.ReadFile(filepath.Join(home, ".ggcode", "keys.env"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, gone := range []string{"sk-other-default-KEY", "sk-other-eu-KEY"} {
		if strings.Contains(string(keys), gone) {
			t.Fatalf("keys.env kept %s of the removed vendor:\n%s", gone, keys)
		}
	}
	if !strings.Contains(string(keys), "sk-default-KEY") {
		t.Fatalf("keys.env lost the untouched vendor's key:\n%s", keys)
	}
	for _, kv := range os.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		if strings.Contains(value, "sk-other-") {
			t.Fatalf("%s still carries a key of the removed vendor", name)
		}
	}
	reloaded, err := config.Load(cfg.FilePath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, ok := reloaded.Vendors["otherco"]; ok {
		t.Fatal("otherco still persisted")
	}
	if _, ok := reloaded.Vendors["fakeco"]; !ok {
		t.Fatal("fakeco must survive")
	}
}
