// endpoint regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/auth"
)

// ---- from zz_issue2622_test.go ----

func TestResolveEndpointSelectionClaudeOAuthExpiredNoRefresh(t *testing.T) {
	withTestHome(t)
	t.Setenv("HOME", t.TempDir())
	store := auth.DefaultStore()
	if err := store.Save(&auth.Info{
		ProviderID:  auth.ProviderAnthropic,
		Type:        "oauth",
		AccessToken: "stale-at",
		ExpiresAt:   time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	cfg := DefaultConfig()
	cfg.Vendor = auth.ProviderAnthropic
	cfg.Endpoint = "oauth"
	cfg.Model = "claude-sonnet-4-5"

	_, err := cfg.ResolveEndpointSelection(cfg.Vendor, cfg.Endpoint, cfg.Model)
	if err == nil {
		t.Fatal("expired token with no refresh token must NOT resolve (before #2622 this returned the stale access token)")
	}
	if !strings.Contains(err.Error(), "/login") {
		t.Fatalf("error must carry the re-login hint, got: %v", err)
	}
}

func TestResolveEndpointSelectionOpenCodeOAuthExpiredNoRefresh(t *testing.T) {
	withTestHome(t)
	t.Setenv("HOME", t.TempDir())
	store := auth.DefaultStore()
	if err := store.Save(&auth.Info{
		ProviderID:  "opencode",
		Type:        "oauth",
		AccessToken: "stale-at",
		ExpiresAt:   time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	cfg := DefaultConfig()
	cfg.Vendor = "opencode"

	cfg.Vendors["opencode"].Endpoints["opencode-oauth"] = EndpointConfig{
		DisplayName:  "OpenCode OAuth",
		Protocol:     "anthropic",
		BaseURL:      "https://opencode.ai/zen/v1",
		DefaultModel: "claude-sonnet-4-5",
		AuthType:     "oauth",
	}
	cfg.Endpoint = "opencode-oauth"
	cfg.Model = "claude-sonnet-4-5"

	_, err := cfg.ResolveEndpointSelection(cfg.Vendor, cfg.Endpoint, cfg.Model)
	if err == nil {
		t.Fatal("expired opencode token with no refresh token must NOT resolve (#2622)")
	}
	if !strings.Contains(err.Error(), "ggcode login opencode") {
		t.Fatalf("error must carry the opencode re-login command, got: %v", err)
	}
}

// ---- from zz_issue3522_test.go ----

func TestIssue3522_BadEndpointZeroSideEffects(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	if err := os.MkdirAll(filepath.Join(dir, ".ggcode"), 0700); err != nil {
		t.Fatal(err)
	}
	keysPath := KeysEnvPath()
	if err := os.WriteFile(keysPath, []byte("# Managed by ggcode - DO NOT EDIT manually.\n"), 0600); err != nil {
		t.Fatal(err)
	}

	c := &Config{Vendors: map[string]VendorConfig{
		"zai": {Endpoints: map[string]EndpointConfig{
			"main": {},
		}},
	}}

	err := c.SetEndpointAPIKey("zai", "typo-endpoint", "sk-secret-3522", false)
	if err == nil {
		t.Fatal("typo'd endpoint must error")
	}
	if !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("error should name the missing endpoint, got: %v", err)
	}

	data, err := os.ReadFile(keysPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "sk-secret-3522") {
		t.Fatalf("plaintext secret persisted to keys.env on a FAILED call:\n%s", string(data))
	}

	for _, ev := range os.Environ() {
		if strings.Contains(ev, "sk-secret-3522") {
			t.Fatalf("plaintext secret leaked into process env on a FAILED call: %s", ev)
		}
	}

	if ref := c.Vendors["zai"].Endpoints["main"].APIKey; ref != "" {
		t.Fatalf("endpoint main api_key mutated on failed call: %q", ref)
	}
}

func TestIssue3522_GoodEndpointStillPersists(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)

	c := &Config{Vendors: map[string]VendorConfig{
		"zai": {Endpoints: map[string]EndpointConfig{
			"main": {},
		}},
	}}
	if err := c.SetEndpointAPIKey("zai", "main", "sk-good-3522", false); err != nil {
		t.Fatalf("valid endpoint must succeed: %v", err)
	}
	if got := c.Vendors["zai"].Endpoints["main"].APIKey; !strings.HasPrefix(got, "${") {
		t.Fatalf("endpoint must hold an env reference, got %q", got)
	}
	data, err := os.ReadFile(KeysEnvPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "sk-good-3522") {
		t.Fatalf("valid call must persist the key to keys.env:\n%s", string(data))
	}
}
