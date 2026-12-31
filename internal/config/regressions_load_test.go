// load regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// ---- from external_files_issue981_test.go ----

func TestMigrateSectionToExternalHoldsLock(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "config.yaml")
	writeTestFile(t, mainPath, "im:\n  output_mode: quiet\nmodel: glm-4.6\n")

	unlock := lockConfigFile(mainPath)

	done := make(chan struct{})
	go func() {
		migrateSectionToExternal(mainPath, dir, "im")
		close(done)
	}()

	select {
	case <-done:
		unlock()
		t.Fatal("migrateSectionToExternal completed while the config lock was held; it does not acquire lockConfigFile")
	case <-time.After(300 * time.Millisecond):

	}

	unlock()

	select {
	case <-done:

	case <-time.After(5 * time.Second):
		t.Fatal("migrateSectionToExternal did not complete after the lock was released")
	}
}

func TestMigrateSectionToExternalFreshReadPreservesConcurrentWrites(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "config.yaml")
	writeTestFile(t, mainPath, "im:\n  output_mode: quiet\nmodel: glm-4.6\n")

	unlock := lockConfigFile(mainPath)

	concurrentData := "im:\n  output_mode: quiet\nmodel: glm-4.6\nvendor: zai\n"
	if err := os.WriteFile(mainPath, []byte(concurrentData), 0o600); err != nil {
		unlock()
		t.Fatalf("writing concurrent update: %v", err)
	}

	done := make(chan struct{})
	go func() {
		migrateSectionToExternal(mainPath, dir, "im")
		close(done)
	}()

	select {
	case <-done:
		unlock()
		t.Fatal("migration ran without waiting for the lock")
	case <-time.After(300 * time.Millisecond):
	}

	unlock()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("migration did not complete after lock release")
	}

	data, err := os.ReadFile(mainPath)
	if err != nil {
		t.Fatalf("reading main config: %v", err)
	}
	assertYAMLHasKey(t, data, "model", "pre-existing field must survive migration cleanup")
	assertYAMLHasKey(t, data, "vendor", "concurrently added field must survive migration rewrite (read-merge-delete-write)")
	assertYAMLNotHasKey(t, data, "im", "migrated section must be removed from main config")

	imData, err := os.ReadFile(filepath.Join(dir, "im.yaml"))
	if err != nil {
		t.Fatalf("im.yaml was not created: %v", err)
	}
	if len(imData) == 0 {
		t.Fatal("im.yaml is empty")
	}
}

func TestMigrateSectionToExternalPreservesOtherFields(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "config.yaml")
	writeTestFile(t, mainPath, "model: glm-4.6\noutput_style: detailed\nim:\n  output_mode: quiet\n")

	migrateSectionToExternal(mainPath, dir, "im")

	data, err := os.ReadFile(mainPath)
	if err != nil {
		t.Fatalf("reading main config: %v", err)
	}
	assertYAMLHasKey(t, data, "model", "")
	assertYAMLHasKey(t, data, "output_style", "")
	assertYAMLNotHasKey(t, data, "im", "")
}

func TestLoadExternalSectionsEmptyIMFilePreservesIM(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "config.yaml")
	writeTestFile(t, mainPath, "model: glm-4.6\nim:\n  enabled: true\n  output_mode: quiet\n")

	cfg := &Config{}
	cfg.Model = "glm-4.6"
	cfg.IM = IMConfig{
		Enabled:    true,
		OutputMode: "quiet",
		Adapters: map[string]IMAdapterConfig{
			"telegram": {Enabled: true, Platform: "telegram", Command: "/usr/bin/td"},
		},
	}

	writeTestFile(t, filepath.Join(dir, "im.yaml"), "")

	loadExternalSections(cfg, mainPath)

	if !cfg.IM.Enabled {
		t.Error("IM.Enabled was wiped by an empty im.yaml")
	}
	if cfg.IM.OutputMode != "quiet" {
		t.Errorf("IM.OutputMode = %q, want %q", cfg.IM.OutputMode, "quiet")
	}
	if a, ok := cfg.IM.Adapters["telegram"]; !ok || a.Command != "/usr/bin/td" {
		t.Errorf("IM.Adapters[telegram] lost: %+v (ok=%v)", a, ok)
	}

	writeTestFile(t, filepath.Join(dir, "im.yaml"), "# intentionally empty\n")
	cfg2 := &Config{}
	cfg2.IM = cfg.IM
	loadExternalSections(cfg2, mainPath)
	if !cfg2.IM.Enabled {
		t.Error("IM.Enabled was wiped by a comment-only im.yaml")
	}
}

func TestMergeIMConfigFieldPrecedence(t *testing.T) {
	requireLocal := true
	base := IMConfig{
		Enabled:             true,
		ActiveSessionPolicy: "reject",
		RequireLocalSession: &requireLocal,
		OutputMode:          "verbose",
		Streaming:           IMStreamingConfig{Enabled: true, Transport: "sse", EditIntervalSec: 2},
		STT:                 IMSTTConfig{Provider: "openai", Model: "whisper"},
		Adapters: map[string]IMAdapterConfig{
			"telegram": {Enabled: true, Platform: "telegram", Command: "/base/cmd", Args: []string{"--base"}, AllowFrom: []string{"u1"}},
		},
	}

	ext := IMConfig{
		OutputMode: "quiet",
		Streaming:  IMStreamingConfig{Transport: "http"},
		STT:        IMSTTConfig{Model: "gemini"},
		Adapters: map[string]IMAdapterConfig{
			"telegram": {Command: "/ext/cmd"},
			"discord":  {Enabled: true, Platform: "discord"},
		},
	}

	got := mergeIMExternal(base, ext)

	if !got.Enabled {
		t.Error("zero-value ext.Enabled must keep base.Enabled=true")
	}
	if got.ActiveSessionPolicy != "reject" {
		t.Errorf("ActiveSessionPolicy = %q, want kept %q", got.ActiveSessionPolicy, "reject")
	}
	if got.RequireLocalSession == nil || !*got.RequireLocalSession {
		t.Error("RequireLocalSession pointer must be kept")
	}
	if got.OutputMode != "quiet" {
		t.Errorf("OutputMode = %q, want ext %q", got.OutputMode, "quiet")
	}
	if !got.Streaming.Enabled || got.Streaming.EditIntervalSec != 2 {
		t.Error("streaming base fields must be kept")
	}
	if got.Streaming.Transport != "http" {
		t.Errorf("Streaming.Transport = %q, want ext %q", got.Streaming.Transport, "http")
	}
	if got.STT.Provider != "openai" || got.STT.Model != "gemini" {
		t.Errorf("STT merge wrong: %+v", got.STT)
	}
	tg := got.Adapters["telegram"]
	if !tg.Enabled || tg.Platform != "telegram" {
		t.Errorf("telegram adapter base fields lost: %+v", tg)
	}
	if tg.Command != "/ext/cmd" {
		t.Errorf("telegram Command = %q, want ext %q", tg.Command, "/ext/cmd")
	}
	if len(tg.Args) != 1 || tg.Args[0] != "--base" {
		t.Errorf("telegram Args lost: %v", tg.Args)
	}
	dc := got.Adapters["discord"]
	if !dc.Enabled || dc.Platform != "discord" {
		t.Errorf("new discord adapter missing: %+v", dc)
	}
}

func TestMergeIMConfigZeroExternalKeepsBase(t *testing.T) {
	base := IMConfig{
		Enabled:    true,
		OutputMode: "summary",
		Adapters:   map[string]IMAdapterConfig{"slack": {Enabled: true}},
	}
	got := mergeIMExternal(base, IMConfig{})
	if !reflect.DeepEqual(got, base) {
		t.Errorf("zero external changed base: %+v", got)
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("writing %s: %v", path, err)
	}
}

func assertYAMLHasKey(t *testing.T, data []byte, key, msg string) {
	t.Helper()
	raw := map[string]interface{}{}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		t.Fatalf("parsing yaml: %v", err)
	}
	if _, ok := raw[key]; !ok {
		if msg == "" {
			t.Errorf("key %q missing from yaml", key)
		} else {
			t.Errorf("key %q missing from yaml: %s", key, msg)
		}
	}
}

func assertYAMLNotHasKey(t *testing.T, data []byte, key, msg string) {
	t.Helper()
	raw := map[string]interface{}{}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		t.Fatalf("parsing yaml: %v", err)
	}
	if _, ok := raw[key]; ok {
		if msg == "" {
			t.Errorf("key %q unexpectedly present in yaml", key)
		} else {
			t.Errorf("key %q unexpectedly present in yaml: %s", key, msg)
		}
	}
}

// ---- from zz_baked_limits_migration_test.go ----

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

// ---- from zz_f6_bake_paths_test.go ----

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

// ---- from zz_issue4267_test.go ----

func loadWithDefaultMode(t *testing.T, mode string) (*Config, error) {
	t.Helper()
	withTestHome(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "ggcode.yaml")
	content := `
vendor: zai
endpoint: cn-coding-openai
model: test
default_mode: ` + mode + `
vendors:
  zai:
    api_key: key
    endpoints:
      cn-coding-openai:
        protocol: openai
        base_url: https://example.com
`
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return Load(path)
}

func TestLoad_DefaultModePlanNormalizes_Issue4267(t *testing.T) {
	cfg, err := loadWithDefaultMode(t, "plan")
	if err != nil {
		t.Fatalf("Load with legacy default_mode: plan must not fail: %v", err)
	}
	if cfg.DefaultMode != "supervised" {
		t.Fatalf("DefaultMode = %q, want normalized %q", cfg.DefaultMode, "supervised")
	}
}

func TestLoad_DefaultModePlanCaseInsensitive_Issue4267(t *testing.T) {
	cfg, err := loadWithDefaultMode(t, "PLAN")
	if err != nil {
		t.Fatalf("Load with legacy default_mode: PLAN must not fail: %v", err)
	}
	if cfg.DefaultMode != "supervised" {
		t.Fatalf("DefaultMode = %q, want normalized %q", cfg.DefaultMode, "supervised")
	}
}

// ---- from zz_issue4858_config_test.go ----

func TestLoad_MCPSkipOSVCheck(t *testing.T) {
	withTestHome(t)
	path := filepath.Join(t.TempDir(), "ggcode.yaml")
	yaml := `mcp_servers:
  - name: mirror-server
    command: npx
    args: ["-y", "@internal/mirror-mcp"]
    skip_osv_check: true
  - name: public-server
    command: npx
    args: ["-y", "@modelcontextprotocol/server-git"]
`
	if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(cfg.MCPServers) != 2 {
		t.Fatalf("expected 2 servers, got %d", len(cfg.MCPServers))
	}
	if !cfg.MCPServers[0].SkipOSVCheck {
		t.Error("mirror-server: skip_osv_check: true must parse to SkipOSVCheck=true")
	}
	if cfg.MCPServers[1].SkipOSVCheck {
		t.Error("public-server: omitted skip_osv_check must default to false (gate active)")
	}
}

// ---- from zz_issue736_test.go ----

func issue736WriteConfig(t *testing.T, dir, platform string) string {
	t.Helper()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	yamlText := `
vendor: testv
endpoint: main
model: m1
vendors:
  testv:
    api_key: key736
    endpoints:
      main:
        protocol: openai
        base_url: https://test736.example.com/v1
im:
  adapters:
    tg:
      enabled: true
      platform: ` + platform + `
      bot_token: "123456:ABC-DEF"
`
	if err := os.WriteFile(cfgPath, []byte(yamlText), 0600); err != nil {
		t.Fatal(err)
	}
	return cfgPath
}

func TestIssue736_LoadNormalizesLegacyPlatformCasing(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	cfgPath := issue736WriteConfig(t, cfgDir, "Telegram")

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	got, ok := cfg.IM.Adapters["tg"]
	if !ok {
		t.Fatal("adapter tg not loaded")
	}
	if got.Platform != "telegram" {
		t.Fatalf("#736: Platform after Load = %q, want canonical %q", got.Platform, "telegram")
	}
}

func TestIssue736_SavePersistsCanonicalPlatform(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	cfgPath := issue736WriteConfig(t, cfgDir, "Discord")

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	cfg2, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("re-Load: %v", err)
	}
	got, ok := cfg2.IM.Adapters["tg"]
	if !ok {
		t.Fatal("adapter tg not loaded after Save")
	}
	if got.Platform != "discord" {
		t.Fatalf("#736: Platform after Save+re-Load = %q, want canonical %q (bad data must self-heal)", got.Platform, "discord")
	}
}

func TestIssue736_UnknownPlatformLeftUntouched(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	cfgPath := issue736WriteConfig(t, cfgDir, "telegarm")

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	got, ok := cfg.IM.Adapters["tg"]
	if !ok {
		t.Fatal("adapter tg not loaded")
	}
	if got.Platform != "telegarm" {
		t.Fatalf("unknown platform rewritten to %q, want untouched %q", got.Platform, "telegarm")
	}
}

func TestIssue736_NormalizeIMAdapterPlatforms(t *testing.T) {
	cfg := DefaultConfig()
	cfg.IM.Adapters = map[string]IMAdapterConfig{
		"a": {Enabled: true, Platform: "  Telegram  "},
		"b": {Enabled: true, Platform: "WeCom"},
		"c": {Enabled: true, Platform: "slack"},
		"d": {Enabled: true, Platform: ""},
	}
	cfg.normalizeIMAdapterPlatforms()
	if cfg.IM.Adapters["a"].Platform != "telegram" {
		t.Fatalf("a: %q, want telegram", cfg.IM.Adapters["a"].Platform)
	}
	if cfg.IM.Adapters["b"].Platform != "wecom" {
		t.Fatalf("b: %q, want wecom", cfg.IM.Adapters["b"].Platform)
	}
	if cfg.IM.Adapters["c"].Platform != "slack" {
		t.Fatalf("c: %q, want slack (already canonical, unchanged)", cfg.IM.Adapters["c"].Platform)
	}
	if cfg.IM.Adapters["d"].Platform != "" {
		t.Fatalf("d: %q, want empty (skipped)", cfg.IM.Adapters["d"].Platform)
	}
}
