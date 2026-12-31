// vendor regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package config

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/auth"
)

// ---- from zz_deveco_vendor_test.go ----

// DevEco Code's built-in model channel ships as a vendor that needs no API key.
func TestDevEcoVendorIsBuiltin(t *testing.T) {
	cfg := DefaultConfig()
	vc, ok := cfg.Vendors["deveco"]
	if !ok {
		t.Fatal("vendor deveco is not registered")
	}
	if vc.DisplayName != "DevEco Code" {
		t.Fatalf("display name = %q, want DevEco Code", vc.DisplayName)
	}
	ep, ok := vc.Endpoints["cn"]
	if !ok {
		t.Fatal("endpoint cn is not registered")
	}
	if ep.AuthType != "oauth" {
		t.Fatalf("auth type = %q, want oauth (the channel has no API key)", ep.AuthType)
	}
	if ep.Protocol != "openai" {
		t.Fatalf("protocol = %q, want openai", ep.Protocol)
	}
	if want := "https://cn.devecostudio.huawei.com/sse/codeGenie/maas/v2"; ep.BaseURL != want {
		t.Fatalf("base URL = %q, want %q", ep.BaseURL, want)
	}
	if len(ep.Models) < 2 || ep.Models[0] != "DeepSeek-V4.1-Flash-1017" || ep.Models[1] != "GLM-5.3" {
		t.Fatalf("models = %v, want the DeepSeek default first and GLM-5.3 second", ep.Models)
	}
	if ep.DefaultModel != "DeepSeek-V4.1-Flash-1017" || ep.SelectedModel != ep.DefaultModel {
		t.Fatalf("default/selected model = %q/%q", ep.DefaultModel, ep.SelectedModel)
	}
}

// Limits come from DevEco's model catalog, not from name-based guessing.
func TestDevEcoVendorResolvesCatalogLimits(t *testing.T) {
	want := map[string][2]int{
		"DeepSeek-V4.1-Flash-1017": {1048576, 131072},
		"GLM-5.3":                  {170000, 32000},
	}
	for model, limits := range want {
		cfg := DefaultConfig()
		vc := cfg.Vendors["deveco"]
		ep := vc.Endpoints["cn"]
		// A static key keeps the test off the network; see TestDevEcoVendorWithoutALogin.
		ep.APIKey = "static-token"
		vc.Endpoints["cn"] = ep
		cfg.Vendors["deveco"] = vc

		resolved, err := cfg.ResolveEndpointSelection("deveco", "cn", model)
		if err != nil {
			t.Fatalf("resolve %s: %v", model, err)
		}
		if resolved.APIKey != "static-token" {
			t.Fatalf("%s: APIKey = %q, want the static key left alone", model, resolved.APIKey)
		}
		if resolved.AuthType != "oauth" || resolved.Protocol != "openai" {
			t.Fatalf("%s: auth/protocol = %q/%q", model, resolved.AuthType, resolved.Protocol)
		}
		if resolved.ContextWindow != limits[0] || resolved.MaxTokens != limits[1] {
			t.Fatalf("%s: context/max = %d/%d, want %d/%d", model, resolved.ContextWindow, resolved.MaxTokens, limits[0], limits[1])
		}
	}
}

func TestDevEcoVendorWithoutALoginNamesTheFix(t *testing.T) {
	t.Setenv("DEVECO_CONFIG_DIR", t.TempDir())
	_, err := DefaultConfig().ResolveEndpointSelection("deveco", "cn", "")
	if err == nil || !strings.Contains(err.Error(), "deveco auth login") {
		t.Fatalf("error = %v, want it to name `deveco auth login`", err)
	}
}

func TestDevEcoVendorHasChineseDisplayNames(t *testing.T) {
	if builtinVendorDisplayZh["deveco"] == "" || builtinEndpointDisplayZh["deveco/cn"] == "" {
		t.Fatal("the deveco vendor and endpoint need Chinese display names")
	}
	if !strings.Contains(builtinVendorDisplayZh["deveco"], "DevEco Code") {
		t.Fatal("the Chinese vendor name should keep the DevEco Code brand")
	}
}

// ---- from zz_fix3986_gateway_redirect_test.go ----

func TestFix3986MigrationRedirectsActiveVendor(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Vendors["openrouter"] = VendorConfig{
		Endpoints: map[string]EndpointConfig{
			"main": {Protocol: "openai", BaseURL: "https://openrouter.ai/api/v1", DefaultModel: "m"},
		},
	}
	cfg.Vendor = "openrouter"
	cfg.Endpoint = "main"
	cfg.Model = "some-model"

	mergeDefaultEndpoints(cfg, DefaultConfig())

	if cfg.Vendor != "ai-gateway" {
		t.Fatalf("active vendor must be redirected to ai-gateway, got %q", cfg.Vendor)
	}
	if cfg.Endpoint == "main" {
		t.Fatalf("dangling legacy endpoint name must be replaced, got %q", cfg.Endpoint)
	}

	gw := cfg.Vendors["ai-gateway"]
	eps := make([]string, 0, len(gw.Endpoints))
	for k := range gw.Endpoints {
		eps = append(eps, k)
	}
	sort.Strings(eps)
	if len(eps) > 0 && cfg.Endpoint != eps[0] {
		t.Fatalf("endpoint fallback must be the lowest ai-gateway endpoint %q, got %q", eps[0], cfg.Endpoint)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate must pass after redirect: %v", err)
	}
	if _, still := cfg.Vendors["openrouter"]; still {
		t.Fatal("legacy openrouter vendor must be deleted")
	}
}

func TestFix3986NonLegacyActiveVendorUntouched(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Vendors["openrouter"] = VendorConfig{
		Endpoints: map[string]EndpointConfig{
			"main": {Protocol: "openai", BaseURL: "https://openrouter.ai/api/v1", DefaultModel: "m"},
		},
	}
	cfg.Vendor = "zai"
	cfg.Endpoint = "cn-coding-openai"
	cfg.Model = "glm-5"

	mergeDefaultEndpoints(cfg, DefaultConfig())

	if cfg.Vendor != "zai" || cfg.Endpoint != "cn-coding-openai" {
		t.Fatalf("non-legacy active selection must be untouched, got %q/%q", cfg.Vendor, cfg.Endpoint)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate must still pass: %v", err)
	}
}

// ---- from zz_issue2289_test.go ----

func TestIssue2289VendorInPlaceEditSurvivesReload(t *testing.T) {
	global := &Config{Vendors: map[string]VendorConfig{
		"foo": {Endpoints: map[string]EndpointConfig{"main": {BaseURL: "https://m1"}}},
	}}

	instance := &Config{Vendors: map[string]VendorConfig{
		"foo": {Endpoints: map[string]EndpointConfig{"main": {BaseURL: "https://m1", ContextWindow: 200000}}},
	}}

	MergeInstance(global, instance)

	if got := global.Vendors["foo"].Endpoints["main"].ContextWindow; got != 200000 {
		t.Errorf("in-place instance edit must win on reload, got context_window=%d", got)
	}
	found := false
	for _, f := range global.InstanceFields() {
		if f == "vendors" {
			found = true
		}
	}
	if !found {
		t.Error("adopted vendor must be flagged instance-sourced (write-back gate)")
	}
}

func TestIssue2289UnchangedVendorNotFlagged(t *testing.T) {
	v := VendorConfig{Endpoints: map[string]EndpointConfig{"main": {BaseURL: "https://m1"}}}
	global := &Config{Vendors: map[string]VendorConfig{"foo": v}}
	instance := &Config{Vendors: map[string]VendorConfig{"foo": v}}

	MergeInstance(global, instance)

	for _, f := range global.InstanceFields() {
		if f == "vendors" {
			t.Error("identical vendor must not be flagged instance-sourced")
		}
	}
}

// ---- from zz_issue4411_test.go ----

func TestIssue4411VendorPartialDeleteMarker(t *testing.T) {

	existing := map[string]interface{}{
		"vendors": map[string]interface{}{
			"A": map[string]interface{}{"api_base": "https://a.example"},
			"B": map[string]interface{}{"api_base": "https://b.example"},
		},
	}
	delta := map[string]interface{}{
		"vendors": map[string]interface{}{
			"B": map[string]interface{}{"api_base": "https://b.example"},
		},
	}
	applyInstanceResets(existing, delta, map[string]bool{"vendors": true})

	vd, ok := delta["vendors"].(map[string]interface{})
	if !ok {
		t.Fatalf("vendors section delta missing: %#v", delta["vendors"])
	}
	if got, exists := vd["A"]; !exists || got != nil {
		t.Fatalf("deleted vendor A must carry nil marker, got %#v (exists=%v)", got, exists)
	}
	if got, exists := vd["B"]; !exists || got == nil {
		t.Fatalf("kept vendor B must stay untouched, got %#v (exists=%v)", got, exists)
	}
}

func TestIssue4411VendorAllDeletedCreatesSection(t *testing.T) {

	existing := map[string]interface{}{
		"vendors": map[string]interface{}{
			"A": map[string]interface{}{"api_base": "https://a.example"},
			"B": map[string]interface{}{"api_base": "https://b.example"},
		},
	}
	delta := map[string]interface{}{}
	applyInstanceResets(existing, delta, map[string]bool{"vendors": true})

	vd, ok := delta["vendors"].(map[string]interface{})
	if !ok {
		t.Fatalf("section delta must be created for wholesale deletion, got %#v", delta["vendors"])
	}
	for _, k := range []string{"A", "B"} {
		if got, exists := vd[k]; !exists || got != nil {
			t.Fatalf("vendor %s must carry nil marker, got %#v (exists=%v)", k, got, exists)
		}
	}
}

func TestIssue4411VendorGateRespected(t *testing.T) {

	existing := map[string]interface{}{
		"vendors": map[string]interface{}{
			"A": map[string]interface{}{"api_base": "https://a.example"},
		},
	}
	delta := map[string]interface{}{}
	applyInstanceResets(existing, delta, map[string]bool{"language": true})

	if _, touched := delta["vendors"]; touched {
		t.Fatalf("vendors must not be touched without the governance gate: %#v", delta["vendors"])
	}
}

func TestIssue4411VendorDeletionReachesDeepMerge(t *testing.T) {

	existing := map[string]interface{}{
		"vendors": map[string]interface{}{
			"A": map[string]interface{}{"api_base": "https://a.example"},
			"B": map[string]interface{}{"api_base": "https://b.example"},
		},
	}
	delta := map[string]interface{}{}
	applyInstanceResets(existing, delta, map[string]bool{"vendors": true})
	deepMergeYAMLMaps(existing, delta)

	merged, ok := existing["vendors"].(map[string]interface{})
	if !ok {
		t.Fatalf("vendors section must exist in merged result: %#v", existing["vendors"])
	}
	if len(merged) != 0 {
		t.Fatalf("all vendors were deleted; merged section must be empty, got %#v", merged)
	}
}

func TestIssue4411A2ANestedResetMarker(t *testing.T) {

	existing := map[string]interface{}{
		"a2a": map[string]interface{}{
			"port": 9999,
		},
	}
	delta := map[string]interface{}{
		"a2a": map[string]interface{}{"host": "0.0.0.0"},
	}
	applyInstanceResets(existing, delta, map[string]bool{"a2a": true})

	ad, ok := delta["a2a"].(map[string]interface{})
	if !ok {
		t.Fatalf("a2a section delta missing: %#v", delta["a2a"])
	}
	if got, exists := ad["port"]; !exists || got != nil {
		t.Fatalf("reset a2a.port must carry nil marker, got %#v (exists=%v)", got, exists)
	}
	if got, exists := ad["host"]; !exists || got == nil {
		t.Fatalf("explicit a2a.host override must stay, got %#v (exists=%v)", got, exists)
	}
}

func TestIssue4411A2AWholeSectionReset(t *testing.T) {

	existing := map[string]interface{}{
		"a2a": map[string]interface{}{"port": 9999, "host": "stale"},
	}
	delta := map[string]interface{}{}
	applyInstanceResets(existing, delta, map[string]bool{"a2a": true})

	ad, ok := delta["a2a"].(map[string]interface{})
	if !ok {
		t.Fatalf("a2a section delta must be created, got %#v", delta["a2a"])
	}
	for _, k := range []string{"port", "host"} {
		if got, exists := ad[k]; !exists || got != nil {
			t.Fatalf("a2a.%s must carry nil marker, got %#v (exists=%v)", k, got, exists)
		}
	}
}

// ---- from zz_issue731_test.go ----

func TestIssue731PartialOverlapVendorWriteback(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	cfgPath := filepath.Join(cfgDir, "ggcode.yaml")
	globalYAML := `
vendor: a
endpoint: main
model: m1
vendors:
  a:
    api_key: globalkey731
    endpoints:
      main:
        protocol: openai
        base_url: https://a.example.com/v1
`
	if err := os.WriteFile(cfgPath, []byte(globalYAML), 0600); err != nil {
		t.Fatal(err)
	}

	ws := t.TempDir()
	instDir := InstanceDir(ws)
	if instDir == "" {
		t.Fatal("InstanceDir returned empty")
	}
	if err := os.MkdirAll(instDir, 0700); err != nil {
		t.Fatal(err)
	}
	instYAML := `
vendors:
  b:
    endpoints:
      main:
        protocol: openai
        base_url: https://b.example.com/v1
`
	instPath := filepath.Join(instDir, "ggcode.yaml")
	if err := os.WriteFile(instPath, []byte(instYAML), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadWithInstance(cfgPath, ws)
	if err != nil {
		t.Fatalf("LoadWithInstance: %v", err)
	}

	found := false
	for _, k := range cfg.InstanceFields() {
		if k == "vendors" {
			found = true
		}
	}
	if !found {
		t.Fatalf("partial vendor overlap must register 'vendors' in InstanceFields() (#731); got %v", cfg.InstanceFields())
	}

	if cfg.Vendors == nil {
		cfg.Vendors = map[string]VendorConfig{}
	}
	cfg.Vendors["c"] = VendorConfig{Endpoints: map[string]EndpointConfig{
		"main": {Protocol: "openai", BaseURL: "https://c.example.com/v1"},
	}}

	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := cfg.SaveInstanceScoped(cfg.InstanceWorkspace()); err != nil {
		t.Fatalf("SaveInstanceScoped: %v", err)
	}
	cfg.SyncVendorToGlobalSnapshot("c")

	inst, err := os.ReadFile(instPath)
	if err != nil {
		t.Fatalf("reading instance config: %v", err)
	}
	for _, want := range []string{"b:", "c:", "https://c.example.com/v1"} {
		if !strings.Contains(string(inst), want) {
			t.Errorf("instance key %q should be persisted to instance.yaml (#731). file:\n%s", want, inst)
		}
	}

	vp := VendorsPath(cfgDir)
	if data, err := os.ReadFile(vp); err == nil {
		if strings.Contains(string(data), "https://b.example.com") {
			t.Errorf("instance vendor B leaked into global vendors.yaml (#731). file:\n%s", data)
		}
	}

	cfg2, err := LoadWithInstance(cfgPath, ws)
	if err != nil {
		t.Fatalf("reload LoadWithInstance: %v", err)
	}
	for _, name := range []string{"a", "b", "c"} {
		if _, ok := cfg2.Vendors[name]; !ok {
			t.Errorf("after reload, vendor %q must still be visible (#731 data loss); have %v", name, cfg2.Vendors)
		}
	}
}

func TestIssue731MergeInstanceVendorsFlagMatrix(t *testing.T) {
	vend := func(url string) VendorConfig {
		return VendorConfig{Endpoints: map[string]EndpointConfig{
			"main": {Protocol: "openai", BaseURL: url},
		}}
	}
	cases := []struct {
		name       string
		global     map[string]VendorConfig
		instance   map[string]VendorConfig
		wantFlag   bool
		wantMerged []string
	}{
		{
			name:       "partial overlap",
			global:     map[string]VendorConfig{"a": vend("https://a.example.com")},
			instance:   map[string]VendorConfig{"b": vend("https://b.example.com")},
			wantFlag:   true,
			wantMerged: []string{"a", "b"},
		},
		{

			name:       "same key different value now overrides",
			global:     map[string]VendorConfig{"a": vend("https://a.example.com")},
			instance:   map[string]VendorConfig{"a": vend("https://other.example.com")},
			wantFlag:   true,
			wantMerged: []string{"a"},
		},
		{
			name:       "fully instance global nil",
			global:     nil,
			instance:   map[string]VendorConfig{"b": vend("https://b.example.com")},
			wantFlag:   true,
			wantMerged: []string{"b"},
		},
		{
			name:       "both nil",
			global:     nil,
			instance:   nil,
			wantFlag:   false,
			wantMerged: []string{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			global := &Config{Vendors: tc.global}
			MergeInstance(global, &Config{Vendors: tc.instance})
			if got := global.instanceFields["vendors"]; got != tc.wantFlag {
				t.Errorf("instanceFields['vendors'] = %v, want %v", got, tc.wantFlag)
			}
			if len(global.Vendors) != len(tc.wantMerged) {
				t.Fatalf("merged vendor count = %d (%v), want %d", len(global.Vendors), global.Vendors, len(tc.wantMerged))
			}
			for _, name := range tc.wantMerged {
				if _, ok := global.Vendors[name]; !ok {
					t.Errorf("merged vendors missing %q; have %v", name, global.Vendors)
				}
			}
		})
	}
}

// ---- from zz_issue734_test.go ----

func TestIssue734VendorNotInGlobalSnapshotTable(t *testing.T) {
	vend := func(url string) VendorConfig {
		return VendorConfig{Endpoints: map[string]EndpointConfig{
			"main": {Protocol: "openai", BaseURL: url},
		}}
	}
	snap := &Config{Vendors: map[string]VendorConfig{"a": vend("https://a.example.com")}}
	cur := &Config{Vendors: map[string]VendorConfig{
		"a": vend("https://a.example.com"),
		"c": vend("https://c.example.com"),
	}, globalSnap: snap}

	cases := []struct {
		name string
		cfg  *Config
		vend string
		want bool
	}{
		{"in snapshot -> false", cur, "a", false},
		{"runtime-added -> true", cur, "c", true},
		{"absent everywhere -> false", cur, "zz", false},
		{"empty vendor -> false", cur, "", false},
		{"no snapshot -> false", &Config{Vendors: cur.Vendors}, "c", false},
		{"nil config -> false", nil, "a", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.cfg.VendorNotInGlobalSnapshot(tc.vend); got != tc.want {
				t.Errorf("VendorNotInGlobalSnapshot(%q) = %v, want %v", tc.vend, got, tc.want)
			}
		})
	}
}

func TestIssue734InstanceWithoutVendorsWriteback(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	cfgPath := filepath.Join(cfgDir, "ggcode.yaml")
	globalYAML := `
vendor: a
endpoint: main
model: m1
vendors:
  a:
    api_key: globalkey734
    endpoints:
      main:
        protocol: openai
        base_url: https://a.example.com/v1
`
	if err := os.WriteFile(cfgPath, []byte(globalYAML), 0600); err != nil {
		t.Fatal(err)
	}

	ws := t.TempDir()
	instDir := InstanceDir(ws)
	if instDir == "" {
		t.Fatal("InstanceDir returned empty")
	}
	if err := os.MkdirAll(instDir, 0700); err != nil {
		t.Fatal(err)
	}

	instPath := filepath.Join(instDir, "ggcode.yaml")
	if err := os.WriteFile(instPath, []byte("language: zh\ndefault_mode: auto\n"), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadWithInstance(cfgPath, ws)
	if err != nil {
		t.Fatalf("LoadWithInstance: %v", err)
	}

	if !cfg.HasInstanceConfigAttached() {
		t.Fatal("instance config must be attached")
	}
	for _, k := range cfg.InstanceFields() {
		if k == "vendors" {
			t.Fatalf("scenario requires vendors flag unset; got %v", cfg.InstanceFields())
		}
	}

	cfg.Vendors["c"] = VendorConfig{Endpoints: map[string]EndpointConfig{
		"main": {Protocol: "openai", BaseURL: "https://c734.example.com/v1"},
	}}
	if !cfg.VendorNotInGlobalSnapshot("c") {
		t.Fatal("runtime-added vendor C must be flagged as not-in-snapshot (the #734 gate); write-back would be skipped and C lost")
	}
	if cfg.VendorNotInGlobalSnapshot("a") {
		t.Fatal("global vendor A must not be flagged (write-back not needed)")
	}

	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if cfg.VendorNotInGlobalSnapshot("c") {
		if err := cfg.SaveInstanceScoped(cfg.InstanceWorkspace()); err != nil {
			t.Fatalf("SaveInstanceScoped: %v", err)
		}
		cfg.SyncVendorToGlobalSnapshot("c")
	}

	inst, err := os.ReadFile(instPath)
	if err != nil {
		t.Fatalf("reading instance config: %v", err)
	}
	for _, want := range []string{"c:", "https://c734.example.com/v1", "language: zh"} {
		if !strings.Contains(string(inst), want) {
			t.Errorf("instance.yaml should contain %q (#734 data loss). file:\n%s", want, inst)
		}
	}

	if data, err := os.ReadFile(VendorsPath(cfgDir)); err == nil {
		if strings.Contains(string(data), "https://c734.example.com") {
			t.Errorf("runtime vendor C leaked into global vendors.yaml on first save (#293). file:\n%s", data)
		}
	} else if !os.IsNotExist(err) {
		t.Fatalf("reading global vendors.yaml: %v", err)
	}

	cfg2, err := LoadWithInstance(cfgPath, ws)
	if err != nil {
		t.Fatalf("reload LoadWithInstance: %v", err)
	}
	for _, name := range []string{"a", "c"} {
		if _, ok := cfg2.Vendors[name]; !ok {
			t.Errorf("after reload, vendor %q must still be visible (#734 data loss); have %v", name, cfg2.Vendors)
		}
	}
}

// ---- from zz_issue959_test.go ----

func TestGatewayVendorMigrationPreservesVendorAPIKey(t *testing.T) {
	withTestHome(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "ggcode.yaml")
	content := `
vendor: ai-gateway
endpoint: openrouter
model: test-model
vendors:
  ai-gateway:
    display_name: AI Gateway
    endpoints:
      novita:
        protocol: openai
        base_url: https://api.novita.ai/openai/v1
  openrouter:
    api_key: sk-or-legacy-123
    endpoints:
      openrouter:
        protocol: openai
        base_url: https://openrouter.ai/api/v1
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, still := cfg.Vendors["openrouter"]; still {
		t.Fatal("expected legacy openrouter vendor to be migrated away")
	}
	gw := cfg.Vendors["ai-gateway"]
	if got := gw.Endpoints["openrouter"].APIKey; got != "sk-or-legacy-123" {
		t.Fatalf("migrated endpoint lost vendor-level API key: got %q", got)
	}

	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("re-Load: %v", err)
	}
	if got := reloaded.Vendors["ai-gateway"].Endpoints["openrouter"].APIKey; got != "sk-or-legacy-123" {
		t.Fatalf("API key not durable across Load+Save+Load: got %q", got)
	}
}

func TestGatewayVendorMigrationNoEndpointsKeepsVendorKey(t *testing.T) {
	withTestHome(t)
	cfg := DefaultConfig()
	cfg.Vendors["openrouter"] = VendorConfig{
		APIKey:    "sk-or-orphan-456",
		Endpoints: nil,
	}

	mergeDefaultEndpoints(cfg, DefaultConfig())

	if _, still := cfg.Vendors["openrouter"]; still {
		t.Fatal("expected legacy openrouter vendor to be migrated away")
	}

	if got := cfg.Vendors["ai-gateway"].Endpoints["openrouter"].APIKey; got != "sk-or-orphan-456" {
		t.Fatalf("orphan vendor key not carried to migrated endpoint: got %q", got)
	}
}

func TestGatewayVendorMigrationDoesNotOverwriteEndpointKey(t *testing.T) {
	cfg := DefaultConfig()
	gw := cfg.Vendors["ai-gateway"]
	gw.Endpoints["openrouter"] = EndpointConfig{
		DisplayName: "OpenRouter",
		Protocol:    "openai",
		BaseURL:     "https://openrouter.ai/api/v1",
		APIKey:      "sk-endpoint-keep",
	}
	cfg.Vendors["ai-gateway"] = gw
	cfg.Vendors["openrouter"] = VendorConfig{
		APIKey: "sk-or-lose",
		Endpoints: map[string]EndpointConfig{
			"openrouter": {Protocol: "openai", BaseURL: "https://openrouter.ai/api/v1"},
		},
	}

	mergeDefaultEndpoints(cfg, DefaultConfig())

	if got := cfg.Vendors["ai-gateway"].Endpoints["openrouter"].APIKey; got != "sk-endpoint-keep" {
		t.Fatalf("existing endpoint key clobbered: got %q", got)
	}
}

func TestShouldBellExplicitFalseDisablesBell(t *testing.T) {
	cases := []struct {
		cfg  NotificationConfig
		want bool
	}{
		{NotificationConfig{}, true},
		{NotificationConfig{Bell: boolPtr(true)}, true},
		{NotificationConfig{Bell: boolPtr(false)}, false},
		{NotificationConfig{Desktop: true}, true},
		{NotificationConfig{Bell: boolPtr(false), Desktop: false}, false},
		{NotificationConfig{Bell: boolPtr(true), Desktop: true}, true},
		{NotificationConfig{Bell: boolPtr(false), Desktop: true}, false},
	}
	for _, tc := range cases {
		if got := tc.cfg.ShouldBell(); got != tc.want {
			t.Errorf("ShouldBell(%+v) = %v, want %v", tc.cfg, got, tc.want)
		}
	}
}

func TestLoadBellExplicitFalseSurvivesSaveRoundtrip(t *testing.T) {
	withTestHome(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "ggcode.yaml")
	content := `
vendor: zai
endpoint: cn-coding-openai
model: test
notifications:
  bell: false
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Notifications.ShouldBell() {
		t.Fatal("explicit bell:false should disable the bell right after Load")
	}
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("re-Load: %v", err)
	}
	if reloaded.Notifications.ShouldBell() {
		t.Fatal("explicit bell:false did not survive Load+Save+Load (merge resurrected it)")
	}
	if reloaded.Notifications.Bell == nil {
		t.Fatal("Bell pointer nil after roundtrip - explicit false was dropped on save")
	}
}

func TestLoadSystemPromptRemovalConcurrent(t *testing.T) {
	withTestHome(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "ggcode.yaml")
	content := `
vendor: zai
endpoint: cn-coding-openai
model: test
system_prompt: legacy prompt
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := Load(path); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Load failed: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "system_prompt:") {
			t.Fatalf("system_prompt still present after concurrent migration:\n%s", data)
		}
	}
}

// ---- from zz_model_limits_precedence_test.go ----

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

// ---- from zz_remove_vendor_endpoint_keys_test.go ----

// RemoveVendor used to clear only the vendor-level key ref: endpoint-scoped
// refs (${VENDOR_EP_API_KEY}) stayed in keys.env and in the process env, so a
// deleted vendor left its endpoint secrets behind (#6222 review blocker).
func TestRemoveVendorClearsEndpointScopedKeys(t *testing.T) {
	dir := t.TempDir()
	keysEnvPathOverride = filepath.Join(dir, "keys.env")
	defer func() { keysEnvPathOverride = "" }()

	secrets := []string{"sk-DEFAULT-KEY", "sk-EU-KEY"}
	c := testConfig2105(t, "rmv")
	for _, ep := range []struct{ name, key string }{{"default", secrets[0]}, {"eu", secrets[1]}} {
		if err := c.AddEndpoint("rmv", ep.name, "openai", "https://rmv.example/"+ep.name, ep.key); err != nil {
			t.Fatalf("AddEndpoint %s: %v", ep.name, err)
		}
	}
	before, err := os.ReadFile(filepath.Join(dir, "keys.env"))
	if err != nil {
		t.Fatalf("keys.env before: %v", err)
	}
	for _, key := range secrets {
		if !strings.Contains(string(before), key) {
			t.Fatalf("precondition: keys.env must hold %s:\n%s", key, before)
		}
	}

	if err := c.RemoveVendor("rmv"); err != nil {
		t.Fatalf("RemoveVendor: %v", err)
	}

	after, err := os.ReadFile(filepath.Join(dir, "keys.env"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("keys.env after: %v", err)
	}
	for _, key := range secrets {
		if strings.Contains(string(after), key) {
			t.Fatalf("removed vendor's endpoint key %s still in keys.env:\n%s", key, after)
		}
	}
	for _, kv := range os.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		for _, key := range secrets {
			if strings.Contains(value, key) {
				t.Fatalf("%s still carries the removed vendor's key after RemoveVendor", name)
			}
		}
	}
	if len(c.Vendors) != 0 {
		t.Fatalf("vendor still configured: %v", c.Vendors)
	}
}
