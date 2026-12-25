package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// seedBakedLimitsWorkspace writes a global config the way a build BEFORE the
// per-model precedence fix (#6290) left it behind: Save() wrote the vendor
// in full to vendors.yaml as soon as it differed from its default (here: an
// API key was set in /connect), including the endpoint-level limits that
// build had BAKED from the endpoint's default model (glm-4.5-air ->
// 131072 / 98304 on the Standard API endpoint, glm-5-turbo -> 200000 / 131072
// on the Coding Plan endpoint).
func seedBakedLimitsWorkspace(t *testing.T, vendorsYAML string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	ws := t.TempDir()
	main := filepath.Join(dir, "ggcode.yaml")
	mainYAML := "vendor: zai\nendpoint: cn-api-openai\nmodel: glm-5.3-flash\n"
	if err := os.WriteFile(main, []byte(mainYAML), 0o600); err != nil {
		t.Fatalf("write main config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "vendors.yaml"), []byte(vendorsYAML), 0o600); err != nil {
		t.Fatalf("write vendors.yaml: %v", err)
	}
	return main, ws
}

const preFixZaiVendorsYAML = `zai:
    display_name: Z.ai
    api_key: sk-test-key
    endpoints:
        cn-api-openai:
            protocol: openai
            base_url: https://open.bigmodel.cn/api/paas/v4
            default_model: glm-4.5-air
            context_window: 131072
            max_tokens: 98304
        cn-coding-openai:
            protocol: openai
            base_url: https://open.bigmodel.cn/api/coding/paas/v4
            default_model: glm-5-turbo
            context_window: 200000
            max_tokens: 131072
`

// The baked values a pre-#6290 build persisted are dropped on load, so an
// existing install gets the per-model table: glm-5.3-flash resolves to its
// own 1M / 131072 instead of staying at glm-4.5-air's 128K.
func TestLoadDropsBakedLimitsOfPrecedenceFixEra(t *testing.T) {
	withTestHome(t)
	main, ws := seedBakedLimitsWorkspace(t, preFixZaiVendorsYAML)

	cfg, err := LoadWithInstance(main, ws)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	for _, epName := range []string{"cn-api-openai", "cn-coding-openai"} {
		ep := cfg.Vendors["zai"].Endpoints[epName]
		if ep.ContextWindow != 0 || ep.MaxTokens != 0 {
			t.Errorf("%s: baked limits survived the load (context %d, max %d); want 0 / 0 = automatic", epName, ep.ContextWindow, ep.MaxTokens)
		}
	}
	r, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if r.APIKey != "sk-test-key" {
		t.Errorf("the migration must touch limits only; resolved api_key = %q, want the vendor key from vendors.yaml", r.APIKey)
	}
	if r.ContextWindow != 1000000 || r.MaxTokens != 131072 {
		t.Fatalf("glm-5.3-flash on cn-api-openai resolved to %d / %d, want 1000000 / 131072 (per-model table)", r.ContextWindow, r.MaxTokens)
	}

	// The migration is one-shot: the next save writes the endpoint without
	// the baked keys (0 is omitted), so the stale values leave the file.
	if err := cfg.SetSaveScope("global"); err != nil {
		t.Fatalf("SetSaveScope: %v", err)
	}
	if err := cfg.SaveScoped("global"); err != nil {
		t.Fatalf("SaveScoped: %v", err)
	}
	vendorsPath := filepath.Join(filepath.Dir(main), "vendors.yaml")
	if !fileExists(vendorsPath) {
		return // the vendor now equals its default (the key lives in the key store): nothing to write
	}
	raw, err := os.ReadFile(vendorsPath)
	if err != nil {
		t.Fatalf("read vendors.yaml after save: %v", err)
	}
	for _, baked := range []string{"context_window: 131072", "max_tokens: 98304", "context_window: 200000"} {
		if strings.Contains(string(raw), baked) {
			t.Fatalf("baked limit %q re-written to vendors.yaml after save", baked)
		}
	}
}

// Only the baked value is dropped. Anything else on a built-in endpoint is
// the user's explicit limit and keeps its precedence, field by field.
func TestLoadKeepsExplicitEndpointLimits(t *testing.T) {
	withTestHome(t)
	vendors := `zai:
    api_key: sk-test-key
    endpoints:
        cn-api-openai:
            protocol: openai
            base_url: https://open.bigmodel.cn/api/paas/v4
            default_model: glm-4.5-air
            context_window: 150000
            max_tokens: 98304
`
	main, ws := seedBakedLimitsWorkspace(t, vendors)
	cfg, err := LoadWithInstance(main, ws)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	ep := cfg.Vendors["zai"].Endpoints["cn-api-openai"]
	if ep.ContextWindow != 150000 {
		t.Errorf("explicit context_window: got %d, want 150000 (only the baked 131072 is dropped)", ep.ContextWindow)
	}
	if ep.MaxTokens != 0 {
		t.Errorf("baked max_tokens: got %d, want 0 (98304 is glm-4.5-air's bake for this endpoint)", ep.MaxTokens)
	}
	r, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if r.ContextWindow != 150000 {
		t.Errorf("explicit endpoint limit must still win: resolved context %d, want 150000", r.ContextWindow)
	}
}

// A value that happens to equal ANOTHER endpoint's bake is not this
// endpoint's bake: the comparison is per endpoint default model.
func TestBakedLimitDropIsPerEndpointDefaultModel(t *testing.T) {
	withTestHome(t)
	// 200000 is the Coding Plan endpoint's bake (glm-5-turbo), not the
	// Standard API endpoint's (glm-4.5-air -> 131072): it is the user's here.
	vendors := `zai:
    api_key: sk-test-key
    endpoints:
        cn-api-openai:
            protocol: openai
            base_url: https://open.bigmodel.cn/api/paas/v4
            default_model: glm-4.5-air
            context_window: 200000
            max_tokens: 131072
`
	main, ws := seedBakedLimitsWorkspace(t, vendors)
	cfg, err := LoadWithInstance(main, ws)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	ep := cfg.Vendors["zai"].Endpoints["cn-api-openai"]
	if ep.ContextWindow != 200000 || ep.MaxTokens != 131072 {
		t.Errorf("got %d / %d, want 200000 / 131072 kept (not this endpoint's bake)", ep.ContextWindow, ep.MaxTokens)
	}
}

// Custom endpoints (not in the defaults) never pass through the merge and
// keep whatever they carry - including 128000 / 16384, which is also what
// the generic bake produced for an endpoint without a default model.
func TestLoadKeepsCustomEndpointLimits(t *testing.T) {
	withTestHome(t)
	dir := t.TempDir()
	ws := t.TempDir()
	main := filepath.Join(dir, "ggcode.yaml")
	if err := os.WriteFile(main, []byte("vendor: mygw\nendpoint: main\nmodel: some-model\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	vendors := `mygw:
    display_name: My Gateway
    endpoints:
        main:
            protocol: openai
            base_url: https://gw.example.com/v1
            context_window: 128000
            max_tokens: 16384
`
	if err := os.WriteFile(filepath.Join(dir, "vendors.yaml"), []byte(vendors), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadWithInstance(main, ws)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	ep := cfg.Vendors["mygw"].Endpoints["main"]
	if ep.ContextWindow != 128000 || ep.MaxTokens != 16384 {
		t.Errorf("custom endpoint limits: got %d / %d, want 128000 / 16384 kept", ep.ContextWindow, ep.MaxTokens)
	}
}

// Endpoints whose defaults pin a real ceiling (DevEco's published catalog)
// are outside the migration: base is non-zero, so nothing is computed and
// the explicit override keeps the pre-existing semantics.
func TestMergeEndpointConfigNeverTouchesPinnedDefaults(t *testing.T) {
	pinned := EndpointConfig{Protocol: "openai", DefaultModel: "DeepSeek-V4.1-Flash-1017", ContextWindow: 1048576, MaxTokens: 131072}
	ext := EndpointConfig{ContextWindow: 1048576, MaxTokens: 131072}
	got := mergeEndpointConfig(pinned, ext)
	if got.ContextWindow != 1048576 || got.MaxTokens != 131072 {
		t.Errorf("pinned default: got %d / %d, want 1048576 / 131072", got.ContextWindow, got.MaxTokens)
	}
	ext.ContextWindow, ext.MaxTokens = 999999, 9999
	got = mergeEndpointConfig(pinned, ext)
	if got.ContextWindow != 999999 || got.MaxTokens != 9999 {
		t.Errorf("explicit override on a pinned default: got %d / %d, want 999999 / 9999", got.ContextWindow, got.MaxTokens)
	}
}

// resetExplicitLimitNoticesForTest clears the loader's notice state so a test
// asserts on exactly what its own loads recorded (-count runs included).
func resetExplicitLimitNoticesForTest() {
	explicitLimitNotices.Lock()
	explicitLimitNotices.notes, explicitLimitNotices.seen = nil, nil
	explicitLimitNotices.Unlock()
}

// The generic bake PAIR (128000 / 16384 - what an endpoint without a default
// model baked, and what an older table reported for many models) is dropped
// on a built-in endpoint even when it has a default model whose current row
// differs; a pair that only partly matches is the user's.
func TestLoadDropsGenericBakePairOnEndpointsWithADefaultModel(t *testing.T) {
	withTestHome(t)
	resetExplicitLimitNoticesForTest()
	vendors := `zai:
    api_key: sk-test-key
    endpoints:
        cn-coding-openai:
            protocol: openai
            base_url: https://open.bigmodel.cn/api/coding/paas/v4
            default_model: glm-5-turbo
            context_window: 128000
            max_tokens: 16384
        global-coding-openai:
            protocol: openai
            base_url: https://api.z.ai/api/coding/paas/v4
            default_model: glm-5-turbo
            context_window: 128000
            max_tokens: 96000
`
	main, ws := seedBakedLimitsWorkspace(t, vendors)
	cfg, err := LoadWithInstance(main, ws)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if ep := cfg.Vendors["zai"].Endpoints["cn-coding-openai"]; ep.ContextWindow != 0 || ep.MaxTokens != 0 {
		t.Errorf("generic pair: got %d / %d, want 0 / 0 (dropped)", ep.ContextWindow, ep.MaxTokens)
	}
	if ep := cfg.Vendors["zai"].Endpoints["global-coding-openai"]; ep.ContextWindow != 128000 || ep.MaxTokens != 96000 {
		t.Errorf("part-matching pair: got %d / %d, want 128000 / 96000 kept as the user's", ep.ContextWindow, ep.MaxTokens)
	}

	// What stays is named once for the front end (stderr on every Load, the
	// startup notice once per distinct text).
	notes := ExplicitLimitNotices()
	if len(notes) != 1 || !strings.Contains(notes[0], "zai/global-coding-openai: 128000 / 96000") || !strings.Contains(notes[0], "set them to 0 in /connect") {
		t.Fatalf("explicit-limits notice = %q, want one naming zai/global-coding-openai with the /connect hint", notes)
	}
	if _, err := LoadWithInstance(main, ws); err != nil {
		t.Fatalf("second load: %v", err)
	}
	if notes := ExplicitLimitNotices(); len(notes) != 0 {
		t.Fatalf("the same limits must not be recorded twice; got %q", notes)
	}
}

// Nothing to name: automatic and custom endpoints never produce a notice.
func TestNoExplicitLimitNoticeWithoutExplicitLimits(t *testing.T) {
	withTestHome(t)
	resetExplicitLimitNoticesForTest()
	main, ws := seedBakedLimitsWorkspace(t, preFixZaiVendorsYAML)
	if _, err := LoadWithInstance(main, ws); err != nil {
		t.Fatalf("load: %v", err)
	}
	if notes := ExplicitLimitNotices(); len(notes) != 0 {
		t.Fatalf("fully migrated config produced notices %q", notes)
	}
}
