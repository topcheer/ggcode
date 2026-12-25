package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Both locations at once - a vendors.yaml AND a vendors: section still in
// ggcode.yaml - is what an upgrade from a pre-split build produces once a
// later start has written the file. The section is the legacy location: the
// file's values sit on top, but a bake in the section used to ride under them
// into the file for good (the main unmarshal put it where the migration gate
// sees a non-zero default). Now the section is fed through the same merge
// first: its bake drops and is noticed on this load, together with the
// file's.
func TestBothVendorsFileAndMainSectionBakesDropOnTheSameLoad(t *testing.T) {
	withTestHome(t)
	resetLimitMigrationNoticesForTest()
	dir := t.TempDir()
	ws := t.TempDir()
	main := filepath.Join(dir, "ggcode.yaml")
	mainYAML := `vendor: zai
endpoint: cn-api-openai
model: glm-5.3-flash
vendors:
    zai:
        display_name: Z.ai (mine)
        api_key: sk-test-key
        endpoints:
            cn-api-openai:
                protocol: openai
                base_url: https://open.bigmodel.cn/api/paas/v4
                display_name: CN Standard (custom)
                default_model: glm-4.5-air
                context_window: 131072
                max_tokens: 98304
`
	if err := os.WriteFile(main, []byte(mainYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	// The file carries the other endpoint's bake and nothing for the first.
	vendorsYAML := `zai:
    display_name: Z.ai (mine)
    endpoints:
        cn-coding-openai:
            protocol: openai
            base_url: https://open.bigmodel.cn/api/coding/paas/v4
            default_model: glm-5-turbo
            context_window: 200000
            max_tokens: 131072
`
	vendorsPath := filepath.Join(dir, "vendors.yaml")
	if err := os.WriteFile(vendorsPath, []byte(vendorsYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadWithInstance(main, ws)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	for _, epName := range []string{"cn-api-openai", "cn-coding-openai"} {
		ep := cfg.Vendors["zai"].Endpoints[epName]
		if ep.ContextWindow != 0 || ep.MaxTokens != 0 {
			t.Errorf("%s: got %d / %d, want 0 / 0 (bakes from both locations dropped)", epName, ep.ContextWindow, ep.MaxTokens)
		}
	}
	if ep := cfg.Vendors["zai"].Endpoints["cn-api-openai"]; ep.APIKey != "sk-test-key" && cfg.Vendors["zai"].APIKey != "sk-test-key" {
		t.Errorf("the section's api key must survive: vendor key %q endpoint key %q", cfg.Vendors["zai"].APIKey, ep.APIKey)
	}
	r, err := cfg.ResolveActiveEndpoint()
	if err != nil || r.ContextWindow != 1000000 || r.APIKey != "sk-test-key" {
		t.Fatalf("glm-5.3-flash resolved to %d (key %q, err %v), want 1000000 with the key", r.ContextWindow, r.APIKey, err)
	}
	// Only the bake is dropped: the section's other customisations survive
	// the move (the end-of-load save deletes the section from ggcode.yaml,
	// so anything not merged here would be lost for good).
	if ep := cfg.Vendors["zai"].Endpoints["cn-api-openai"]; ep.DisplayName != "CN Standard (custom)" || ep.DefaultModel != "glm-4.5-air" {
		t.Errorf("the section's customisations must survive: display_name %q default_model %q", ep.DisplayName, ep.DefaultModel)
	}
	notes := LimitMigrationNotices()
	if len(notes) != 1 || !strings.Contains(notes[0], "baked into 2 built-in endpoint(s)") || !strings.Contains(notes[0], "zai/cn-api-openai (131072 / 98304 -> 0 / 0)") || !strings.Contains(notes[0], "zai/cn-coding-openai (200000 / 131072 -> 0 / 0)") {
		t.Fatalf("notice = %q, want ONE notice naming the bake from each location", notes)
	}
	raw, err := os.ReadFile(vendorsPath)
	if err != nil {
		t.Fatalf("vendors.yaml after load: %v", err)
	}
	for _, baked := range []string{"context_window: 131072", "context_window: 200000"} {
		if strings.Contains(string(raw), baked) {
			t.Errorf("bake %q reached vendors.yaml:\n%s", baked, raw)
		}
	}
	if !vendorsLimitsMigrated(vendorsPath, raw) {
		t.Errorf("marker must match the vendors.yaml the load wrote")
	}
	mainRaw, _ := os.ReadFile(main)
	t.Logf("main config after load 1 still has a vendors section: %v", strings.Contains(string(mainRaw), "vendors:"))

	// Steady state: whatever the main config still holds, the reload keeps
	// the migrated limits and says nothing new.
	if _, err := LoadWithInstance(main, ws); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if notes := LimitMigrationNotices(); len(notes) != 0 {
		t.Fatalf("the reload of a migrated pair must be silent; got %q", notes)
	}
	raw2, _ := os.ReadFile(vendorsPath)
	if strings.Contains(string(raw2), "context_window: 131072") {
		t.Errorf("the reload let the section's bake back into vendors.yaml:\n%s", raw2)
	}
	if !strings.Contains(string(raw2), "CN Standard (custom)") {
		t.Errorf("the section's customisations must be written to vendors.yaml:\n%s", raw2)
	}
}

// Per-model limits on an endpoint whose defaults publish a table (DevEco's
// catalog) merge per model: a user row overrides the built-in row for the
// same model, other built-in rows stay, and an empty table is a no-op.
func TestModelLimitsMergePerModel(t *testing.T) {
	var vendor, endpoint string
	for vName, vc := range DefaultConfig().Vendors {
		for eName, ep := range vc.Endpoints {
			if len(ep.ModelLimits) > 0 {
				vendor, endpoint = vName, eName
			}
		}
	}
	if vendor == "" {
		t.Fatal("no built-in endpoint publishes model_limits; the DevEco fixture moved")
	}
	base := DefaultConfig().Vendors[vendor].Endpoints[endpoint]
	t.Logf("fixture: %s/%s publishes %v", vendor, endpoint, base.ModelLimits)
	builtInModel := ""
	for m := range base.ModelLimits {
		builtInModel = m
	}

	// A user table that does not mention the built-in model keeps that row.
	got := mergeEndpointConfig(base, EndpointConfig{ModelLimits: map[string]ModelLimitConfig{
		"some-other-model": {ContextWindow: 999999, MaxTokens: 4096},
	}}, false)
	if got.ModelLimits["some-other-model"].ContextWindow != 999999 {
		t.Errorf("the user's own row must be present: %v", got.ModelLimits)
	}
	if got.ModelLimits[builtInModel] != base.ModelLimits[builtInModel] {
		t.Errorf("a user table must not drop the built-in row for %s: got %+v, want %+v", builtInModel, got.ModelLimits[builtInModel], base.ModelLimits[builtInModel])
	}
	if len(got.ModelLimits) != 2 {
		t.Errorf("got %d rows, want 2 (built-in kept + user added)", len(got.ModelLimits))
	}
	// A user row for the built-in model replaces that row.
	over := mergeEndpointConfig(base, EndpointConfig{ModelLimits: map[string]ModelLimitConfig{
		builtInModel: {ContextWindow: 111111},
	}}, false)
	if over.ModelLimits[builtInModel].ContextWindow != 111111 || over.ModelLimits[builtInModel].MaxTokens != 0 {
		t.Errorf("user row for the built-in model must replace that row: got %+v", over.ModelLimits[builtInModel])
	}
	if len(over.ModelLimits) != 1 {
		t.Errorf("got %d rows, want 1", len(over.ModelLimits))
	}

	empty := mergeEndpointConfig(base, EndpointConfig{ModelLimits: map[string]ModelLimitConfig{}}, false)
	if len(empty.ModelLimits) != len(base.ModelLimits) || empty.ModelLimits[builtInModel].ContextWindow != base.ModelLimits[builtInModel].ContextWindow {
		t.Errorf("`model_limits: {}` must be a no-op; got %v", empty.ModelLimits)
	}
}
