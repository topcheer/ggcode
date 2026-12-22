package config

import "testing"

// The adaptive effort switcher is gone: without a user setting the effort is
// "high", never "server default"; an explicit endpoint setting always wins.
func TestResolveEndpointDefaultReasoningEffort(t *testing.T) {
	base := func(effort string) *Config {
		return &Config{
			Language: "en",
			Vendors: map[string]VendorConfig{
				"openai": {
					Endpoints: map[string]EndpointConfig{
						"default": {
							Protocol:        "openai",
							BaseURL:         "https://api.openai.com",
							APIKey:          "sk-test",
							MaxTokens:       4096,
							DefaultModel:    "gpt-test",
							ReasoningEffort: effort,
						},
					},
				},
			},
		}
	}

	ep, err := base("").ResolveEndpoint("openai", "default")
	if err != nil {
		t.Fatalf("ResolveEndpoint: %v", err)
	}
	if ep.ReasoningEffort != "high" {
		t.Fatalf("ReasoningEffort = %q, want high (manual-only default)", ep.ReasoningEffort)
	}

	ep, err = base(" low ").ResolveEndpoint("openai", "default")
	if err != nil {
		t.Fatalf("ResolveEndpoint: %v", err)
	}
	if ep.ReasoningEffort != "low" {
		t.Fatalf("ReasoningEffort = %q, want the endpoint's own low", ep.ReasoningEffort)
	}
	if DefaultReasoningEffort != "high" {
		t.Fatalf("DefaultReasoningEffort = %q, want high", DefaultReasoningEffort)
	}
}
