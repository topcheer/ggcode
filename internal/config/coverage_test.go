package config

import (
	"testing"

	"github.com/topcheer/ggcode/internal/util"
)

func TestPreferredVendorAPIKeyEnvVar(t *testing.T) {
	got := PreferredVendorAPIKeyEnvVar("anthropic")
	if got == "" {
		t.Error("expected non-empty")
	}
}

func TestPreferredEndpointAPIKeyEnvVar(t *testing.T) {
	got := PreferredEndpointAPIKeyEnvVar("anthropic", "my-server")
	if got == "" {
		t.Error("expected non-empty")
	}
}

func TestPreferredAPIKeyEnvVar(t *testing.T) {
	got := PreferredAPIKeyEnvVar("anthropic", "my-server", "sk-ant", "sk-endpoint")
	if got == "" {
		t.Error("expected non-empty")
	}
}

func TestSanitizeEnvVarSegment(t *testing.T) {
	got := sanitizeEnvVarSegment("My Vendor")
	if got != "MY_VENDOR" {
		t.Errorf("expected 'MY_VENDOR', got %q", got)
	}
}

func TestVendorNames(t *testing.T) {
	cfg := &Config{Vendors: map[string]VendorConfig{
		"anthropic": {},
		"openai":    {},
	}}
	names := cfg.VendorNames()
	if len(names) != 2 {
		t.Errorf("expected 2, got %d", len(names))
	}
}

func TestEndpointNames(t *testing.T) {
	cfg := &Config{
		Vendor: "anthropic",
		Vendors: map[string]VendorConfig{
			"anthropic": {Endpoints: map[string]EndpointConfig{
				"default": {},
				"custom":  {},
			}},
		},
	}
	names := cfg.EndpointNames("anthropic")
	if len(names) != 2 {
		t.Errorf("expected 2, got %d", len(names))
	}
}

// ActiveEndpointConfig walks vendor -> endpoint and returns nil for every
// missing link, never a zero EndpointConfig a caller could mistake for a real
// selection; the one hit returns that endpoint's values.
func TestActiveEndpointConfig(t *testing.T) {
	withVendor := func(vendor, endpoint string) *Config {
		return &Config{
			Vendor:   vendor,
			Endpoint: endpoint,
			Vendors: map[string]VendorConfig{
				"anthropic": {Endpoints: map[string]EndpointConfig{
					"default": {BaseURL: "https://api.anthropic.com"},
				}},
			},
		}
	}
	tests := []struct {
		name    string
		cfg     *Config
		wantURL string // "" = nil result
	}{
		{"NilConfig", nil, ""},
		{"NoVendors", &Config{}, ""},
		{"UnknownVendor", withVendor("openai", "default"), ""},
		{"UnknownEndpoint", withVendor("anthropic", "custom"), ""},
		{"Selected", withVendor("anthropic", "default"), "https://api.anthropic.com"},
	}
	for _, tt := range tests {
		got := tt.cfg.ActiveEndpointConfig()
		if tt.wantURL == "" {
			if got != nil {
				t.Errorf("%s: expected nil endpoint config, got %+v", tt.name, got)
			}
			continue
		}
		if got == nil {
			t.Errorf("%s: expected the selected endpoint config, got nil", tt.name)
			continue
		}
		if got.BaseURL != tt.wantURL {
			t.Errorf("%s: BaseURL = %q, want %q", tt.name, got.BaseURL, tt.wantURL)
		}
	}
}

func TestSetEndpointModels(t *testing.T) {
	cfg := &Config{
		Vendors: map[string]VendorConfig{
			"anthropic": {Endpoints: map[string]EndpointConfig{
				"default": {
					Models:        []string{"claude-old-1", "claude-old-2", "claude-3"},
					SelectedModel: "claude-3",
					DefaultModel:  "claude-old-1",
				},
			}},
		},
	}

	cfg.SetEndpointModels("anthropic", "default", []string{"claude-4", "claude-4.5"})
	ep := cfg.Vendors["anthropic"].Endpoints["default"]

	if len(ep.Models) != 3 {
		t.Fatalf("expected 3 models, got %d: %v", len(ep.Models), ep.Models)
	}
	for _, unwanted := range []string{"claude-old-1", "claude-old-2"} {
		for _, m := range ep.Models {
			if m == unwanted {
				t.Errorf("pre-built model %q should have been replaced by API refresh", unwanted)
			}
		}
	}

	found := false
	for _, m := range ep.Models {
		if m == "claude-3" {
			found = true
		}
	}
	if !found {
		t.Error("SelectedModel 'claude-3' should be preserved")
	}
}

func TestUniqueNonEmptyStrings(t *testing.T) {
	got := uniqueNonEmptyStrings("a", "", "b", "a", "  ", "c")
	if len(got) != 3 {
		t.Errorf("expected 3, got %d: %v", len(got), got)
	}
}

func TestAddVendor(t *testing.T) {
	cfg := &Config{Vendors: map[string]VendorConfig{}}
	err := cfg.AddVendor("my-vendor", "My Vendor", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := cfg.Vendors["my-vendor"]; !ok {
		t.Error("vendor not added")
	}
}

func TestRemoveVendor(t *testing.T) {
	cfg := &Config{Vendors: map[string]VendorConfig{
		"my-vendor": {},
	}}
	err := cfg.RemoveVendor("my-vendor")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := cfg.Vendors["my-vendor"]; ok {
		t.Error("vendor not removed")
	}
}

func TestExpandEnvRecursive(t *testing.T) {
	m := map[string]interface{}{
		"path": "$HOME/test",
	}
	got := ExpandEnvRecursive(m)
	if got == nil {
		t.Error("expected non-nil")
	}
}

func TestRemoveIMAdapter(t *testing.T) {
	withTestHome(t)
	cfg := &Config{
		IM: IMConfig{
			Adapters: map[string]IMAdapterConfig{
				"slack": {},
			},
		},
	}
	cfg.RemoveIMAdapter("slack")
	if _, ok := cfg.IM.Adapters["slack"]; ok {
		t.Error("adapter not removed")
	}
}

func TestSetIMAdapterEnabled(t *testing.T) {
	withTestHome(t)
	cfg := &Config{
		IM: IMConfig{
			Adapters: map[string]IMAdapterConfig{
				"slack": {},
			},
		},
	}
	cfg.SetIMAdapterEnabled("slack", true)
	if !cfg.IM.Adapters["slack"].Enabled {
		t.Error("expected enabled")
	}
}

// SetIMAdapterExtra refuses a nil config, an unknown adapter and an empty key,
// and leaves the adapter map untouched on every refusal (no phantom adapter,
// no half-written key). The success path and its im.yaml patch are covered by
// TestIMAdapterPatchKeepsEnvRefsAndMigratesPlaintext and
// TestSetIMAdapterExtra_Instance.
func TestSetIMAdapterExtraValidation(t *testing.T) {
	withTestHome(t)
	newCfg := func() *Config {
		return &Config{
			IM: IMConfig{
				Adapters: map[string]IMAdapterConfig{
					"slack": {},
				},
			},
		}
	}
	tests := []struct {
		name    string
		nilCfg  bool
		adapter string
		key     string
		wantErr string
	}{
		{"NilConfig", true, "slack", "key", "config is nil"},
		{"EmptyKey", false, "slack", "  ", "key is required"},
		{"UnknownAdapter", false, "nonexistent", "key", `IM adapter "nonexistent" not found`},
	}
	for _, tt := range tests {
		var cfg *Config
		if !tt.nilCfg {
			cfg = newCfg()
		}
		err := cfg.SetIMAdapterExtra(tt.adapter, tt.key, "value")
		if err == nil {
			t.Errorf("%s: expected error %q, got nil", tt.name, tt.wantErr)
			continue
		}
		if err.Error() != tt.wantErr {
			t.Errorf("%s: error = %q, want %q", tt.name, err.Error(), tt.wantErr)
		}
		if tt.nilCfg {
			continue
		}
		if _, ok := cfg.IM.Adapters["nonexistent"]; ok {
			t.Errorf("%s: refused call must not create the adapter", tt.name)
		}
		if extra := cfg.IM.Adapters["slack"].Extra; len(extra) != 0 {
			t.Errorf("%s: refused call must not write into Extra, got %v", tt.name, extra)
		}
	}
}

func TestConfigFirstNonEmpty(t *testing.T) {
	got := util.FirstNonEmpty("", "", "hello", "world")
	if got != "hello" {
		t.Errorf("expected 'hello', got %q", got)
	}
}
