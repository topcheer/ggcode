package config

import (
	"testing"

	"github.com/topcheer/ggcode/internal/auth"
)

// resolvedDefaultLimits resolves an endpoint's DEFAULT model through the
// full chain (model limits -> explicit endpoint limits -> capability table
// -> inference) and returns the effective (context window, max output).
func resolvedDefaultLimits(t *testing.T, cfg *Config, vendor, endpoint string) (int, int) {
	t.Helper()
	ep := cfg.Vendors[vendor].Endpoints[endpoint]
	cfg.Vendor, cfg.Endpoint, cfg.Model = vendor, endpoint, ep.DefaultModel
	r, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatalf("ResolveActiveEndpoint(%s/%s) error = %v", vendor, endpoint, err)
	}
	return r.ContextWindow, r.MaxTokens
}

// Built-in endpoints keep endpoint-level limits at 0 (= automatic). A value
// baked from the DEFAULT model's name used to pin every other model on the
// endpoint to it - zai "glm-5.3-flash" on the Standard API endpoints (default
// model glm-4.5-air) resolved to 128K / 98304 instead of its own 1M / 131072 -
// and the relay-catalog refresh, which is gated on unset endpoint limits,
// never ran for a built-in endpoint. Only DevEco pins a real catalog ceiling.
func TestDefaultEndpointsLeaveLimitsAutomatic(t *testing.T) {
	cfg := DefaultConfig()
	for vName, vc := range cfg.Vendors {
		for eName, ep := range vc.Endpoints {
			if vName == auth.ProviderDevEco {
				continue
			}
			if ep.ContextWindow != 0 || ep.MaxTokens != 0 {
				t.Errorf("%s/%s bakes endpoint limits (context %d, max %d); built-in endpoints must stay 0 so per-model resolution wins",
					vName, eName, ep.ContextWindow, ep.MaxTokens)
			}
		}
	}
}

// The effective limits come from the per-model capability table, never from
// the endpoint's default model.
func TestResolveUsesPerModelTableNotDefaultModelLimits(t *testing.T) {
	cases := []struct {
		name, endpoint, model string
		wantCW, wantMT        int
	}{
		{"standard api: flash is 1M, not glm-4.5-air's 128K", "cn-api-openai", "glm-5.3-flash", 1000000, 131072},
		{"global standard api: same", "global-api-openai", "glm-5.3-flash", 1000000, 131072},
		{"coding plan: 1M model is not glm-5-turbo's 200K", "cn-coding-openai", "glm-5.4", 1048576, 131072},
		{"coding plan (anthropic protocol)", "cn-coding-anthropic", "glm-5.3-flash", 1000000, 131072},
		{"flashx-legal has its own row", "cn-coding-openai", "glm-5.3-flashx-legal", 1000000, 131072},
		{"vendor-exact row wins", "cn-coding-openai", "z-ai/glm-5.3-flashx-legal", 1048576, 131072},
		{"vendor-scoped id with no exact row falls back to the base row", "cn-coding-openai", "some-gateway/glm-5.3-flashx-legal", 1000000, 131072},
		{"region-suffixed id falls back to the base row", "cn-coding-openai", "glm-5.4@eu", 1048576, 131072},
	}
	for _, tc := range cases {
		cfg := DefaultConfig()
		cfg.Vendor, cfg.Endpoint, cfg.Model = "zai", tc.endpoint, tc.model
		r, err := cfg.ResolveActiveEndpoint()
		if err != nil {
			t.Fatalf("%s: ResolveActiveEndpoint() error = %v", tc.name, err)
		}
		if r.ContextWindow != tc.wantCW || r.MaxTokens != tc.wantMT {
			t.Errorf("%s: %s resolved to context %d / max %d, want %d / %d (per-model table)",
				tc.name, tc.model, r.ContextWindow, r.MaxTokens, tc.wantCW, tc.wantMT)
		}
	}
}

// Explicit values keep their precedence: model limits over endpoint limits
// over the table.
func TestExplicitLimitsStillBeatTheTable(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Vendor, cfg.Endpoint, cfg.Model = "zai", "cn-coding-openai", "glm-5.3-flash"
	vc := cfg.Vendors["zai"]
	ep := vc.Endpoints["cn-coding-openai"]
	ep.ContextWindow, ep.MaxTokens = 123456, 4567
	vc.Endpoints["cn-coding-openai"] = ep
	cfg.Vendors["zai"] = vc
	r, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatalf("ResolveActiveEndpoint() error = %v", err)
	}
	if r.ContextWindow != 123456 || r.MaxTokens != 4567 {
		t.Fatalf("explicit endpoint limits: got %d / %d, want 123456 / 4567", r.ContextWindow, r.MaxTokens)
	}

	ep.ModelLimits = map[string]ModelLimitConfig{"glm-5.3-flash": {ContextWindow: 9999, MaxTokens: 99}}
	vc.Endpoints["cn-coding-openai"] = ep
	cfg.Vendors["zai"] = vc
	r, err = cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatalf("ResolveActiveEndpoint() error = %v", err)
	}
	if r.ContextWindow != 9999 || r.MaxTokens != 99 {
		t.Fatalf("model limits: got %d / %d, want 9999 / 99", r.ContextWindow, r.MaxTokens)
	}
}

// The public model-level readers go through the same resolver as the synced
// lookup, so a vendor-scoped id resolves to its base row instead of the
// 128K glm- pattern floor.
func TestModelContextWindowResolvesVendorScopedIDs(t *testing.T) {
	cases := []struct {
		model string
		want  int
	}{
		{"glm-5.3-flash", 1000000},
		{"z-ai/glm-5.3-flashx", 1048576},              // vendor-exact row wins
		{"@cf/zai-org/glm-5.3-flashx-legal", 1000000}, // last segment -> base row
		{"some-gateway/glm-5.3-flashx-legal", 1000000},
		{"glm-5.3-flashx-legal", 1000000},
	}
	for _, tc := range cases {
		if got := ModelContextWindow(tc.model); got != tc.want {
			t.Errorf("ModelContextWindow(%q) = %d, want %d", tc.model, got, tc.want)
		}
		if got := LookupSyncedContextWindow(tc.model); got != tc.want {
			t.Errorf("LookupSyncedContextWindow(%q) = %d, want %d", tc.model, got, tc.want)
		}
	}
	// Degenerate ids never resolve a row (a leading "/" is not stripped as a
	// vendor prefix; a trailing one leaves an empty segment): the synced
	// lookup reports unknown so callers fall through.
	for _, m := range []string{"", " ", "/", "//", "trailing/", "@", "x@"} {
		if got := LookupSyncedContextWindow(m); got != 0 {
			t.Errorf("LookupSyncedContextWindow(%q) = %d, want 0", m, got)
		}
	}
}
