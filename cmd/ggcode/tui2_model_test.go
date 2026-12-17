package main

import (
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

func TestOpenTUIModelOptionsEnumeratesAndDeduplicates(t *testing.T) {
	cfg := &config.Config{
		Vendor:   "openai",
		Endpoint: "main",
		Model:    "gpt-live",
		Vendors: map[string]config.VendorConfig{
			"openai": {
				DisplayName: "OpenAI",
				Endpoints: map[string]config.EndpointConfig{
					"main":   {Models: []string{"gpt-a", "gpt-a"}, SelectedModel: "gpt-live"},
					"backup": {DefaultModel: "o-mini"},
				},
			},
			"anthropic": {
				Endpoints: map[string]config.EndpointConfig{
					"main": {Models: []string{"claude-x"}},
				},
			},
		},
	}
	got := openTUIModelOptions(cfg)
	want := []struct{ vendor, endpoint, model, vendorName string }{
		{"anthropic", "main", "claude-x", "anthropic"},
		{"openai", "backup", "o-mini", "OpenAI"},
		{"openai", "main", "gpt-a", "OpenAI"},
		{"openai", "main", "gpt-live", "OpenAI"},
	}
	if len(got) != len(want) {
		t.Fatalf("options = %+v, want %d entries", got, len(want))
	}
	for i, w := range want {
		o := got[i]
		if o.Vendor != w.vendor || o.Endpoint != w.endpoint || o.Model != w.model ||
			o.VendorName != w.vendorName || o.EndpointName != w.endpoint {
			t.Fatalf("option %d = %+v, want %+v", i, o, w)
		}
	}
	if got := openTUIModelOptions(nil); len(got) != 0 {
		t.Fatalf("nil config options = %+v", got)
	}
}
