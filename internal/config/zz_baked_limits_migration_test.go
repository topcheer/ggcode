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
    display_name: Z.ai (mine) # differs from the built-in display name, so the vendor is always persisted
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

// resetLimitMigrationNoticesForTest clears the loader's notice state so a
// test asserts on exactly what its own loads recorded (-count runs included).
func resetLimitMigrationNoticesForTest() {
	limitMigrationNotices.Lock()
	limitMigrationNotices.notes, limitMigrationNotices.seen = nil, nil
	limitMigrationNotices.Unlock()
}

// loadFixture parses a vendors.yaml snippet the way the loader does and
// returns the parsed vendors next to their merged form.
func loadFixture(t *testing.T, yamlText string) (map[string]VendorConfig, map[string]VendorConfig) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vendors.yaml")
	if err := os.WriteFile(path, []byte(yamlText), 0o600); err != nil {
		t.Fatal(err)
	}
	v := loadVendorsFile(path)
	if v == nil {
		t.Fatal("loadVendorsFile returned nil")
	}
	return v, mergeVendors(DefaultConfig().Vendors, v, true)
}

// The baked values a pre-#6290 build persisted are dropped on load, so an
// existing install gets the per-model table: glm-5.3-flash resolves to its
// own 1M / 131072 instead of staying at glm-4.5-air's 128K. Load itself
// rewrites vendors.yaml without the stale keys and marks the file, so the
// migration is one-shot: a reload is silent.
func TestLoadDropsBakedLimitsOfPrecedenceFixEra(t *testing.T) {
	withTestHome(t)
	resetLimitMigrationNoticesForTest()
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
	if r.ContextWindow != 1000000 || r.MaxTokens != 131072 {
		t.Fatalf("glm-5.3-flash on cn-api-openai resolved to %d / %d, want 1000000 / 131072 (per-model table)", r.ContextWindow, r.MaxTokens)
	}
	if r.APIKey != "sk-test-key" {
		t.Errorf("the migration must touch limits only; resolved api_key = %q, want the vendor key from vendors.yaml", r.APIKey)
	}

	// One-shot: the file Load rewrote carries no stale key, the marker
	// matches it, and the reload drops nothing - so it is silent.
	vendorsPath := filepath.Join(filepath.Dir(main), "vendors.yaml")
	raw, err := os.ReadFile(vendorsPath)
	if err != nil {
		t.Fatalf("read vendors.yaml after load: %v", err)
	}
	for _, baked := range []string{"context_window: 131072", "max_tokens: 98304", "context_window: 200000"} {
		if strings.Contains(string(raw), baked) {
			t.Errorf("baked limit %q still in vendors.yaml after the migrating load", baked)
		}
	}
	if !strings.Contains(string(raw), "cn-api-openai") {
		t.Errorf("the vendor itself (api key) must still be written:\n%s", raw)
	}
	if !vendorsLimitsMigrated(vendorsPath, raw) {
		t.Errorf("the marker must match the vendors.yaml the migrating load wrote")
	}
	notes := LimitMigrationNotices()
	if len(notes) != 1 || !strings.Contains(notes[0], "baked into 2 built-in endpoint(s)") || !strings.Contains(notes[0], "zai/cn-api-openai (131072 / 98304 -> 0 / 0)") {
		t.Fatalf("migration notice = %q, want one naming both zai endpoints with old -> new values", notes)
	}
	if _, err := LoadWithInstance(main, ws); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if notes := LimitMigrationNotices(); len(notes) != 0 {
		t.Fatalf("a reload of a migrated file must be silent; got %q", notes)
	}
}

// Only the baked value is dropped. Anything else on a built-in endpoint is
// the user's explicit limit and keeps its precedence, field by field; the
// same load names what stayed.
func TestLoadKeepsExplicitEndpointLimits(t *testing.T) {
	withTestHome(t)
	resetLimitMigrationNoticesForTest()
	vendors := `zai:
    display_name: Z.ai (mine)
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
	notes := LimitMigrationNotices()
	if len(notes) != 1 || !strings.Contains(notes[0], "1 built-in endpoint(s) still carry explicit limits (zai/cn-api-openai: 150000 / 0)") {
		t.Fatalf("notice = %q, want the dropped max_tokens plus the staying explicit context window", notes)
	}
}

// The comparison is per endpoint default model: a value that happens to
// equal ANOTHER endpoint's bake is not this endpoint's bake.
func TestBakedLimitDropIsPerEndpointDefaultModel(t *testing.T) {
	ext, _ := loadFixture(t, `zai:
    endpoints:
        cn-api-openai:
            protocol: openai
            default_model: glm-4.5-air
            context_window: 200000
            max_tokens: 131072
`)
	// 200000 is the Coding Plan endpoint's bake (glm-5-turbo), not the
	// Standard API endpoint's (glm-4.5-air -> 131072): it is the user's here.
	got := mergeEndpointConfig(DefaultConfig().Vendors["zai"].Endpoints["cn-api-openai"], ext["zai"].Endpoints["cn-api-openai"], true)
	if got.ContextWindow != 200000 || got.MaxTokens != 131072 {
		t.Errorf("got %d / %d, want 200000 / 131072 kept (not this endpoint's bake)", got.ContextWindow, got.MaxTokens)
	}
}

// A hand-edited default_model does not hide a bake: the value is dropped when
// it equals the inference of EITHER the default model on disk or the built-in
// one (review of #6296, finding b).
func TestBakeMatchedAgainstEitherDefaultModel(t *testing.T) {
	ext, _ := loadFixture(t, `zai:
    endpoints:
        cn-coding-openai:
            protocol: openai
            default_model: glm-5.3-flash
            context_window: 200000
            max_tokens: 131072
`)
	// 200000 / 131072 is glm-5-turbo's bake (the built-in default of this
	// endpoint), although the file now names glm-5.3-flash as the default.
	got := mergeEndpointConfig(DefaultConfig().Vendors["zai"].Endpoints["cn-coding-openai"], ext["zai"].Endpoints["cn-coding-openai"], true)
	if got.ContextWindow != 0 || got.MaxTokens != 0 {
		t.Errorf("got %d / %d, want 0 / 0 (the built-in default model's bake is dropped too)", got.ContextWindow, got.MaxTokens)
	}
	if got.DefaultModel != "glm-5.3-flash" {
		t.Errorf("the hand-edited default_model itself must stay; got %q", got.DefaultModel)
	}
}

// The generic bake PAIR (128000 / 16384 - what an endpoint without a default
// model baked, and what an older table reported for many models) is dropped
// on a built-in endpoint even when it has a default model whose current row
// differs; a pair that only partly matches is the user's and is named.
func TestLoadDropsGenericBakePairOnEndpointsWithADefaultModel(t *testing.T) {
	withTestHome(t)
	resetLimitMigrationNoticesForTest()
	vendors := `zai:
    display_name: Z.ai (mine)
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

	// One line for the load: what it dropped, and what still carries an
	// explicit limit. stderr on every such load, the startup notice once
	// per distinct text; the reload drops nothing and is silent.
	notes := LimitMigrationNotices()
	if len(notes) != 1 || !strings.Contains(notes[0], "zai/cn-coding-openai (128000 / 16384 -> 0 / 0)") || !strings.Contains(notes[0], "still carry explicit limits (zai/global-coding-openai: 128000 / 96000)") || !strings.Contains(notes[0], "set them to 0 in /connect") {
		t.Fatalf("migration notice = %q, want the dropped pair plus the staying explicit pair with the /connect hint", notes)
	}
	if _, err := LoadWithInstance(main, ws); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if notes := LimitMigrationNotices(); len(notes) != 0 {
		t.Fatalf("a reload of a migrated file must be silent; got %q", notes)
	}
}

// One-shot, not recurring: a user on the NEW build who deliberately sets a
// built-in endpoint to exactly the generic pair keeps it - the save marks the
// file, so the next load migrates nothing (review of #6296, finding a).
func TestExplicitGenericPairSetOnTheNewBuildIsKept(t *testing.T) {
	withTestHome(t)
	resetLimitMigrationNoticesForTest()
	main, ws := seedBakedLimitsWorkspace(t, preFixZaiVendorsYAML)
	cfg, err := LoadWithInstance(main, ws) // migrates + saves + marks
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	resetLimitMigrationNoticesForTest()

	if err := cfg.SetEndpointModelLimits("zai", "cn-api-openai", 128000, 16384); err != nil {
		t.Fatalf("SetEndpointModelLimits: %v", err)
	}
	if err := cfg.SetSaveScope("global"); err != nil {
		t.Fatalf("SetSaveScope: %v", err)
	}
	if err := cfg.SaveScoped("global"); err != nil {
		t.Fatalf("SaveScoped: %v", err)
	}
	reloaded, err := LoadWithInstance(main, ws)
	if err != nil {
		t.Fatalf("reload after the explicit set: %v", err)
	}
	ep := reloaded.Vendors["zai"].Endpoints["cn-api-openai"]
	if ep.ContextWindow != 128000 || ep.MaxTokens != 16384 {
		t.Fatalf("an explicit generic pair set on the new build was dropped on reload: got %d / %d, want 128000 / 16384", ep.ContextWindow, ep.MaxTokens)
	}
	r, err := reloaded.ResolveActiveEndpoint()
	if err != nil || r.ContextWindow != 128000 {
		t.Fatalf("the explicit pair must still cap resolution: r=%d err=%v", r.ContextWindow, err)
	}
	if notes := LimitMigrationNotices(); len(notes) != 0 {
		t.Fatalf("nothing was dropped, so the reload must be silent; got %q", notes)
	}
}

// A vendors.yaml rewritten by something that bakes again (a pre-#6290 build,
// or a hand edit) no longer matches the marker and is migrated again.
func TestRewrittenVendorsFileIsMigratedAgain(t *testing.T) {
	withTestHome(t)
	resetLimitMigrationNoticesForTest()
	main, ws := seedBakedLimitsWorkspace(t, preFixZaiVendorsYAML)
	if _, err := LoadWithInstance(main, ws); err != nil {
		t.Fatalf("load: %v", err)
	}
	resetLimitMigrationNoticesForTest()

	// An older build's save: the bake is back.
	if err := os.WriteFile(filepath.Join(filepath.Dir(main), "vendors.yaml"), []byte(preFixZaiVendorsYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadWithInstance(main, ws)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if ep := cfg.Vendors["zai"].Endpoints["cn-api-openai"]; ep.ContextWindow != 0 || ep.MaxTokens != 0 {
		t.Errorf("re-baked limits survived: got %d / %d, want 0 / 0", ep.ContextWindow, ep.MaxTokens)
	}
	if notes := LimitMigrationNotices(); len(notes) != 1 {
		t.Fatalf("a load that drops must say so; got %q", notes)
	}
}

// Custom endpoints (not in the defaults) never pass through the migration
// and keep whatever they carry - including 128000 / 16384, which is also the
// generic bake.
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
// the explicit override keeps the pre-existing semantics. The override here
// EQUALS the default model's bake, so dropping the base-non-zero guard would
// turn this test red (the earlier 999999 / 9999 values never collided).
func TestMergeEndpointConfigNeverTouchesPinnedDefaults(t *testing.T) {
	pinned := EndpointConfig{Protocol: "openai", DefaultModel: "glm-5-turbo", ContextWindow: 1048576, MaxTokens: 65536}
	ext := EndpointConfig{ContextWindow: 200000, MaxTokens: 131072} // glm-5-turbo's bake
	got := mergeEndpointConfig(pinned, ext, true)
	if got.ContextWindow != 200000 || got.MaxTokens != 131072 {
		t.Errorf("bake-equal override on a pinned default: got %d / %d, want 200000 / 131072 kept (explicit override semantics)", got.ContextWindow, got.MaxTokens)
	}
}

// A vendors section still in the MAIN config (builds before the external
// files split, or a restored old ggcode.yaml) moves to vendors.yaml on the
// first start. The moved file must migrate on that same load - the move
// alone must not be stamped as "migrated" while it still carries the bake
// (review of #6296, finding 1) - and the reload is silent.
func TestMainConfigVendorsSectionMigratesOnTheSameLoad(t *testing.T) {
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
                default_model: glm-4.5-air
                context_window: 131072
                max_tokens: 98304
`
	if err := os.WriteFile(main, []byte(mainYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadWithInstance(main, ws)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	ep := cfg.Vendors["zai"].Endpoints["cn-api-openai"]
	if ep.ContextWindow != 0 || ep.MaxTokens != 0 {
		t.Fatalf("first load kept the bake from the main-config vendors section: got %d / %d, want 0 / 0", ep.ContextWindow, ep.MaxTokens)
	}
	if r, err := cfg.ResolveActiveEndpoint(); err != nil || r.ContextWindow != 1000000 || r.APIKey != "sk-test-key" {
		t.Fatalf("glm-5.3-flash resolved to %d (key %q, err %v), want 1000000 with the vendor key intact", r.ContextWindow, r.APIKey, err)
	}
	notes := LimitMigrationNotices()
	if len(notes) != 1 || !strings.Contains(notes[0], "zai/cn-api-openai (131072 / 98304 -> 0 / 0)") {
		t.Fatalf("first load notice = %q, want the bake from the main section named", notes)
	}
	vendorsPath := filepath.Join(dir, "vendors.yaml")
	raw, err := os.ReadFile(vendorsPath)
	if err != nil {
		t.Fatalf("vendors.yaml after the move: %v", err)
	}
	if strings.Contains(string(raw), "context_window: 131072") || !vendorsLimitsMigrated(vendorsPath, raw) {
		t.Fatalf("vendors.yaml after the first load must be free of the bake and carry a matching marker:\n%s", raw)
	}
	mainRaw, _ := os.ReadFile(main)
	if strings.Contains(string(mainRaw), "vendors:") {
		t.Errorf("the vendors section must have moved out of the main config:\n%s", mainRaw)
	}
	if _, err := LoadWithInstance(main, ws); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if notes := LimitMigrationNotices(); len(notes) != 0 {
		t.Fatalf("reload must be silent; got %q", notes)
	}
}

// An override of any other endpoint field on a BUILT-IN endpoint (tool_choice,
// reasoning_effort, a per-model limit) survives in vendors.yaml. Before the
// field carry-over in mergeEndpointConfig these were dropped as soon as the
// section lived in vendors.yaml (the first load from the main config kept
// them only because the main unmarshal bypassed the merge).
func TestVendorsFileKeepsOtherEndpointOverrides(t *testing.T) {
	withTestHome(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "ggcode.yaml")
	if err := os.WriteFile(path, []byte("vendor: zai\nendpoint: cn-coding-openai\nmodel: glm-5-turbo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	vendors := `zai:
    display_name: Z.ai (mine)
    endpoints:
        cn-coding-openai:
            tool_choice: required
            reasoning_effort: high
            max_retries: 7
            model_limits:
                glm-5-turbo:
                    context_window: 123456
`
	if err := os.WriteFile(filepath.Join(dir, "vendors.yaml"), []byte(vendors), 0o600); err != nil {
		t.Fatal(err)
	}
	for load := 1; load <= 2; load++ {
		cfg, err := LoadWithInstance(path, t.TempDir())
		if err != nil {
			t.Fatalf("load %d: %v", load, err)
		}
		ep := cfg.Vendors["zai"].Endpoints["cn-coding-openai"]
		r, _ := cfg.ResolveActiveEndpoint()
		if ep.ToolChoice != "required" || r.ToolChoice != "required" || ep.ReasoningEffort != "high" || ep.MaxRetries != 7 || ep.ModelLimits["glm-5-turbo"].ContextWindow != 123456 {
			t.Fatalf("load %d lost endpoint overrides: tool_choice=%q resolved=%q reasoning=%q retries=%d model_limits=%v", load, ep.ToolChoice, r.ToolChoice, ep.ReasoningEffort, ep.MaxRetries, ep.ModelLimits)
		}
	}
}
