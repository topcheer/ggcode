// key regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// ---- from issue1015_test.go ----

func TestIssue1015LanChatKeyDecoupledFromA2A(t *testing.T) {

	cfg := Config{}
	if got := cfg.LanChat.EffectiveAPIKey(); got != DefaultA2AAPIKey {
		t.Fatalf("zero-config lanchat key = %q, want community key %q", got, DefaultA2AAPIKey)
	}

	cfg = Config{}
	cfg.A2A.Auth.APIKey = "a2a-task-secret"
	if got := cfg.LanChat.EffectiveAPIKey(); got != DefaultA2AAPIKey {
		t.Fatalf("lanchat key inherited a2a.auth.api_key %q; want community key %q", got, DefaultA2AAPIKey)
	}

	cfg = Config{}
	cfg.LanChat.APIKey = "lan-secret"
	if got := cfg.LanChat.EffectiveAPIKey(); got != "lan-secret" {
		t.Fatalf("lanchat key = %q, want dedicated %q", got, "lan-secret")
	}

	cfg = Config{}
	cfg.A2A.Auth.APIKey = "a2a-task-secret"
	cfg.LanChat.APIKey = "lan-secret"
	if got := cfg.LanChat.EffectiveAPIKey(); got != "lan-secret" {
		t.Fatalf("lanchat key = %q, want %q (must not follow a2a key)", got, "lan-secret")
	}
}

// ---- from zz_issue1515_test.go ----

func writeA2AOverride1515(t *testing.T, content string) string {
	t.Helper()
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, ".ggcode"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, ".ggcode", "a2a.yaml"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return ws
}

func TestIssue1515NestedAuthKeyExpands(t *testing.T) {
	t.Setenv("A2A_KEY_1515", "sk-resolved-1515")
	ws := writeA2AOverride1515(t, "auth:\n  api_key: ${A2A_KEY_1515}\n")
	ov := LoadA2AOverride(ws)
	if ov == nil {
		t.Fatal("override must load")
	}
	if ov.Auth.APIKey != "sk-resolved-1515" {
		t.Fatalf("nested auth.api_key must expand, got %q", ov.Auth.APIKey)
	}
}

func TestIssue1515FlatLegacyKeyExpands(t *testing.T) {
	t.Setenv("A2A_KEY_1515", "sk-flat-1515")
	ws := writeA2AOverride1515(t, "api_key: ${A2A_KEY_1515}\n")
	ov := LoadA2AOverride(ws)
	if ov == nil {
		t.Fatal("override must load")
	}
	if ov.Auth.APIKey != "sk-flat-1515" {
		t.Fatalf("flat legacy api_key must expand after migration, got %q", ov.Auth.APIKey)
	}
}

// ---- from zz_issue2105_test.go ----

func TestVendorKeyClearPurgesBothEnvNames(t *testing.T) {
	dir := t.TempDir()
	keysEnvPathOverride = filepath.Join(dir, "keys.env")
	defer func() { keysEnvPathOverride = "" }()

	c := testConfig2105(t, "zai")

	if err := c.SetEndpointAPIKey("zai", "default", "sk-OLD", true); err != nil {
		t.Fatalf("SetEndpointAPIKey: %v", err)
	}

	if err := c.SetVendorAPIKey("zai", "sk-NEW"); err != nil {
		t.Fatalf("SetVendorAPIKey: %v", err)
	}

	if err := c.SetVendorAPIKey("zai", ""); err != nil {
		t.Fatalf("SetVendorAPIKey clear: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "keys.env"))
	if err == nil {
		body := string(raw)
		if strings.Contains(body, "sk-OLD") {
			t.Fatalf("cleared vendor key still present in keys.env:\n%s", body)
		}
		if strings.Contains(body, "sk-NEW") {
			t.Fatalf("cleared vendor key still present in keys.env:\n%s", body)
		}
	}
	for _, name := range []string{"ZAI_API_KEY", "ZAI_DEFAULT_API_KEY"} {
		if v, ok := os.LookupEnv(name); ok && v != "" {
			t.Fatalf("%s still set after clear: %q", name, v)
		}
	}
}

func TestVendorKeySetKeepsSiblingInLockstep(t *testing.T) {
	dir := t.TempDir()
	keysEnvPathOverride = filepath.Join(dir, "keys.env")
	defer func() { keysEnvPathOverride = "" }()

	c := testConfig2105(t, "zai")
	if err := c.SetVendorAPIKey("zai", "sk-VIA-VENDOR"); err != nil {
		t.Fatalf("SetVendorAPIKey: %v", err)
	}

	if v := os.Getenv("ZAI_API_KEY"); v != "sk-VIA-VENDOR" {
		t.Fatalf("sibling ZAI_API_KEY not in lockstep: %q", v)
	}
}

func testConfig2105(t *testing.T, vendor string) *Config {
	t.Helper()
	return &Config{Vendors: map[string]VendorConfig{
		vendor: {Endpoints: map[string]EndpointConfig{}},
	}}
}

// ---- from zz_issue2161_test.go ----

func TestRemoveVendorPurgesKey(t *testing.T) {
	dir := t.TempDir()
	keysEnvPathOverride = filepath.Join(dir, "keys.env")
	defer func() { keysEnvPathOverride = "" }()

	c := testConfig2105(t, "zai")
	if err := c.SetVendorAPIKey("zai", "sk-REMOVE-ME"); err != nil {
		t.Fatalf("SetVendorAPIKey: %v", err)
	}
	if err := c.RemoveVendor("zai"); err != nil {
		t.Fatalf("RemoveVendor: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "keys.env"))
	if err == nil && strings.Contains(string(raw), "sk-REMOVE-ME") {
		t.Fatalf("removed vendor's key still in keys.env:\n%s", raw)
	}
	for _, name := range []string{"ZAI_API_KEY", "ZAI_DEFAULT_API_KEY"} {
		if v := os.Getenv(name); v != "" {
			t.Fatalf("%s still set after RemoveVendor: %q", name, v)
		}
	}

	c2 := testConfig2105(t, "zai2")
	if err := c2.SetEndpointAPIKey("zai2", "default", "sk-EP", true); err != nil {
		t.Fatalf("SetEndpointAPIKey: %v", err)
	}
	if err := c2.RemoveVendor("zai2"); err != nil {
		t.Fatalf("RemoveVendor: %v", err)
	}
	raw2, _ := os.ReadFile(filepath.Join(dir, "keys.env"))
	if strings.Contains(string(raw2), "sk-EP") {
		t.Fatalf("vendor-scoped flavor key survived RemoveVendor:\n%s", raw2)
	}
}

// ---- from zz_issue2702_test.go ----

func load2702(t *testing.T, yaml string) *Config {
	t.Helper()
	withTestHome(t)
	ws := filepath.Join(t.TempDir(), "project")
	instDir := InstanceDir(ws)
	if err := os.MkdirAll(instDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(instDir, "ggcode.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := LoadInstanceConfig(ws)
	if cfg == nil {
		t.Fatal("LoadInstanceConfig returned nil")
	}
	return cfg
}

func TestIssue2702_A2AAPIKeyClearSurvivesReload(t *testing.T) {
	instance := load2702(t, "a2a:\n  auth:\n    api_key: \"\"\n")
	global := &Config{A2A: A2AConfig{Auth: A2AAuthConfig{APIKey: "secret"}}}

	MergeInstance(global, instance)

	if global.A2A.Auth.APIKey != "" {
		t.Fatalf("explicit instance api_key clear resurrected global secret on reload: got %q (#2702)", global.A2A.Auth.APIKey)
	}
}

func TestIssue2702_GapFillSemanticsUnchanged(t *testing.T) {
	instance := load2702(t, "language: zh-CN\n")
	global := &Config{A2A: A2AConfig{Port: 9000}}

	MergeInstance(global, instance)

	if global.A2A.Port != 9000 {
		t.Errorf("global a2a.port must stay when instance has no a2a section, got %d", global.A2A.Port)
	}
}

func TestIssue2702_A2AScalarClears(t *testing.T) {
	instance := load2702(t, "a2a:\n  port: 0\n  host: \"\"\n  max_tasks: 0\n")
	global := &Config{A2A: A2AConfig{Port: 4747, Host: "example.com", MaxTasks: 16}}

	MergeInstance(global, instance)

	if global.A2A.Port != 0 || global.A2A.Host != "" || global.A2A.MaxTasks != 0 {
		t.Fatalf("explicit a2a scalar clears lost on reload: port=%d host=%q max=%d (#2702)", global.A2A.Port, global.A2A.Host, global.A2A.MaxTasks)
	}
}

func TestIssue2702_TopLevelExplicitUnchanged(t *testing.T) {
	instance := load2702(t, "max_iterations: 0\n")
	global := &Config{MaxIterations: 80}

	MergeInstance(global, instance)

	if global.MaxIterations != 0 {
		t.Fatalf("top-level explicit max_iterations=0 clear lost: got %d (#2284-C regression)", global.MaxIterations)
	}
}

// ---- from zz_issue4259_test.go ----

func TestA2AEffectiveAPIKey_Issue4259(t *testing.T) {
	cases := []struct {
		name string
		auth A2AAuthConfig
		want string
	}{
		{
			name: "no auth configured falls back to LAN default",
			auth: A2AAuthConfig{},
			want: DefaultA2AAPIKey,
		},
		{
			name: "single api_key is returned as-is",
			auth: A2AAuthConfig{APIKey: "my-strong-secret"},
			want: "my-strong-secret",
		},
		{
			name: "api_keys-only config must NOT leak the default key",
			auth: A2AAuthConfig{APIKeys: []string{"my-strong-secret-9f3a"}},
			want: "",
		},
		{
			name: "oauth2-only config must NOT leak the default key",
			auth: A2AAuthConfig{OAuth2: &A2AOAuth2Config{}},
			want: "",
		},
		{
			name: "oidc-only config must NOT leak the default key",
			auth: A2AAuthConfig{OIDC: &A2AOIDCConfig{}},
			want: "",
		},
		{
			name: "mtls-only config must NOT leak the default key",
			auth: A2AAuthConfig{MTLS: &A2AMTLSConfig{}},
			want: "",
		},
		{
			name: "api_key wins over other mechanisms",
			auth: A2AAuthConfig{APIKey: "primary", APIKeys: []string{"secondary"}},
			want: "primary",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := A2AConfig{Auth: tc.auth}
			if got := cfg.EffectiveAPIKey(); got != tc.want {
				t.Fatalf("EffectiveAPIKey() = %q, want %q", got, tc.want)
			}
		})
	}
}

// ---- from zz_issue4881_test.go ----

func TestLoadPlaintextMigrationKeepsLegacyA2AKey(t *testing.T) {
	withTestHome(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "ggcode.yaml")
	content := `
vendor: openai-compatible
endpoint: local
model: test-model
a2a:
  enabled: true
  api_key: "legacy-a2a-secret-123"
vendors:
  openai-compatible:
    api_key: sk-plainkey-456
    endpoints:
      local:
        protocol: openai
        base_url: https://example.test/v1
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.A2A.Auth.APIKey; got != "legacy-a2a-secret-123" {
		t.Fatalf("#4881 regression: legacy a2a api_key lost across the plaintext-migration reload - A2A server would run with NO auth this session; cfg.A2A.Auth.APIKey = %q, want %q", got, "legacy-a2a-secret-123")
	}

	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if got := reloaded.A2A.Auth.APIKey; got != "legacy-a2a-secret-123" {
		t.Fatalf("second Load lost the legacy a2a key via the other code path: got %q", got)
	}
}

func TestMigrateLegacyA2AKeySurvivesReloadShape(t *testing.T) {
	raw := map[string]interface{}{
		"a2a": map[string]interface{}{
			"enabled": true,
			"api_key": "k",
		},
	}
	migrateLegacyA2AAPIKey(raw)
	a2a, ok := raw["a2a"].(map[string]interface{})
	if !ok {
		t.Fatalf("a2a block missing or wrong type: %T", raw["a2a"])
	}
	if _, still := a2a["api_key"]; still {
		t.Fatal("legacy top-level a2a.api_key must be deleted after migration")
	}
	auth, ok := a2a["auth"].(map[string]interface{})
	if !ok {
		t.Fatal("a2a.auth block missing after migration")
	}
	if auth["api_key"] != "k" {
		t.Fatalf("a2a.auth.api_key = %v, want k", auth["api_key"])
	}
}

// ---- from zz_issue610_test.go ----

func issue610WriteConfig(t *testing.T, dir, extra string) string {
	t.Helper()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	yamlText := `
vendor: testv
endpoint: main
model: m1
vendors:
  testv:
    api_key: key610
    endpoints:
      main:
        protocol: openai
        base_url: https://test610.example.com/v1
` + extra
	if err := os.WriteFile(cfgPath, []byte(yamlText), 0600); err != nil {
		t.Fatal(err)
	}
	return cfgPath
}

func TestIssue610ClearedStringFieldDoesNotResurrect(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	cfgPath := issue610WriteConfig(t, cfgDir, "extra_prompt: old-prompt-610\n")

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ExtraPrompt != "old-prompt-610" {
		t.Fatalf("after first Load, ExtraPrompt = %q, want %q", cfg.ExtraPrompt, "old-prompt-610")
	}

	cfg.ExtraPrompt = ""
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "extra_prompt") {
		t.Fatalf("extra_prompt still present in config after clear+Save:\n%s", raw)
	}

	cfg2, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("re-Load: %v", err)
	}
	if cfg2.ExtraPrompt != "" {
		t.Fatalf("extra_prompt resurrected after clear+Save+Load: %q", cfg2.ExtraPrompt)
	}
}

func TestIssue610ClearIsIdempotentAcrossSaves(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	cfgPath := issue610WriteConfig(t, cfgDir, "extra_prompt: old-prompt-610\n")

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	cfg.ExtraPrompt = ""
	for i := 0; i < 3; i++ {
		if err := cfg.Save(); err != nil {
			t.Fatalf("Save #%d: %v", i+1, err)
		}
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "extra_prompt") {
		t.Fatalf("extra_prompt resurrected by repeated Save:\n%s", raw)
	}
}

func TestIssue610NeverOnDiskKeyNotWritten(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	cfgPath := issue610WriteConfig(t, cfgDir, "")

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ExtraPrompt != "" {
		t.Fatalf("expected empty ExtraPrompt, got %q", cfg.ExtraPrompt)
	}

	other := []byte("\nextra_prompt: written-by-other-process\n")
	if err := appendYAMLToFile(cfgPath, other); err != nil {
		t.Fatal(err)
	}

	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "written-by-other-process") {
		t.Fatalf("Save erased a value written by another process after Load (#284 regression):\n%s", raw)
	}

	cfg2, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("re-Load: %v", err)
	}
	if cfg2.ExtraPrompt != "written-by-other-process" {
		t.Fatalf("re-Load lost other process value: %q", cfg2.ExtraPrompt)
	}
}

func TestIssue610EnvRefNotTombstoned(t *testing.T) {
	existing := map[string]interface{}{
		"extra_prompt": "${GGCODE_ISSUE610_PROMPT}",
		"plain":        "survives",
	}
	snap := map[string]string{
		tombstoneKey([]string{"extra_prompt"}): "${GGCODE_ISSUE610_PROMPT}",
	}
	cleared := [][]string{{"extra_prompt"}}

	applyClearedTombstones(existing, snap, cleared)

	if _, ok := existing["extra_prompt"]; !ok {
		t.Fatal("env-var reference was tombstoned away (#608 regression)")
	}
	if existing["plain"] != "survives" {
		t.Fatalf("unrelated key modified: %v", existing["plain"])
	}
}

func TestIssue610DiskValueChangedAfterLoadPreserved(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	cfgPath := issue610WriteConfig(t, cfgDir, "extra_prompt: old-prompt-610\n")

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	cfg.ExtraPrompt = ""

	if err := replaceYAMLValue(cfgPath, "extra_prompt: old-prompt-610", "extra_prompt: newer-prompt-610"); err != nil {
		t.Fatal(err)
	}

	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "newer-prompt-610") {
		t.Fatalf("Save deleted a concurrently-changed value (#284 regression):\n%s", raw)
	}
}

func TestIssue610NestedStringClear(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	cfgPath := issue610WriteConfig(t, cfgDir, "a2a:\n  auth:\n    mtls:\n      cert_file: /tmp/cert-610.pem\n")

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.A2A.Auth.MTLS == nil || cfg.A2A.Auth.MTLS.CertFile != "/tmp/cert-610.pem" {
		t.Fatalf("a2a.auth.mtls.cert_file not loaded: %+v", cfg.A2A.Auth.MTLS)
	}

	cfg.A2A.Auth.MTLS.CertFile = ""
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "cert_file") {
		t.Fatalf("a2a.auth.mtls.cert_file resurrected after clear+Save:\n%s", raw)
	}

	cfg2, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("re-Load: %v", err)
	}
	if cfg2.A2A.Auth.MTLS != nil && cfg2.A2A.Auth.MTLS.CertFile != "" {
		t.Fatalf("cert_file resurrected on re-Load: %q", cfg2.A2A.Auth.MTLS.CertFile)
	}
}

func appendYAMLToFile(path string, extra []byte) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(extra)
	return err
}

func replaceYAMLValue(path, old, new string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !strings.Contains(string(data), old) {
		return os.ErrNotExist
	}
	replaced := strings.Replace(string(data), old, new, 1)
	return os.WriteFile(path, []byte(replaced), 0600)
}

// ---- from zz_issue665_test.go ----

func TestMergeA2AConfigExplicitFalseReenables(t *testing.T) {
	dir := t.TempDir()
	ggcodeDir := filepath.Join(dir, ".ggcode")
	if err := os.MkdirAll(ggcodeDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ggcodeDir, "a2a.yaml"), []byte("disabled: false\n"), 0644); err != nil {
		t.Fatal(err)
	}

	override := LoadA2AOverride(dir)
	if override == nil {
		t.Fatal("expected non-nil override")
	}
	base := &A2AConfig{Disabled: true}
	MergeA2AConfig(base, override)
	if base.Disabled {
		t.Error("explicit `disabled: false` in workspace a2a.yaml should re-enable globally disabled A2A (#665)")
	}
}

func TestMergeA2AConfigExplicitTrueDisables(t *testing.T) {
	dir := t.TempDir()
	ggcodeDir := filepath.Join(dir, ".ggcode")
	if err := os.MkdirAll(ggcodeDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ggcodeDir, "a2a.yaml"), []byte("disabled: true\n"), 0644); err != nil {
		t.Fatal(err)
	}

	base := &A2AConfig{Disabled: false}
	MergeA2AConfig(base, LoadA2AOverride(dir))
	if !base.Disabled {
		t.Error("explicit `disabled: true` should disable A2A")
	}
}

func TestMergeA2AConfigAbsentKeyPreservesGlobal(t *testing.T) {
	dir := t.TempDir()
	ggcodeDir := filepath.Join(dir, ".ggcode")
	if err := os.MkdirAll(ggcodeDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ggcodeDir, "a2a.yaml"), []byte("port: 9000\n"), 0644); err != nil {
		t.Fatal(err)
	}

	base := &A2AConfig{Disabled: true}
	MergeA2AConfig(base, LoadA2AOverride(dir))
	if !base.Disabled {
		t.Error("absent `disabled` key must preserve the global disabled=true value")
	}
	if base.Port != 9000 {
		t.Errorf("other fields still merge: port got %d, want 9000", base.Port)
	}
}

func TestMergeA2AConfigProgrammaticLegacyOneWay(t *testing.T) {
	base := &A2AConfig{Disabled: false}
	MergeA2AConfig(base, &A2AConfig{Disabled: true})
	if !base.Disabled {
		t.Error("legacy path: programmatic Disabled=true should still disable")
	}

	base2 := &A2AConfig{Disabled: true}
	MergeA2AConfig(base2, &A2AConfig{Disabled: false})
	if !base2.Disabled {
		t.Error("legacy path: programmatic Disabled=false (zero-value, no marker) must remain a no-op")
	}
}

// ---- from zz_teammate_earlycompact_test.go ----

// TestSwarmTeammateEarlyCompactRatioYAMLKey pins the YAML key for the
// teammate early pre-compact ratio knob (swarm.teammate_early_compact_ratio).
func TestSwarmTeammateEarlyCompactRatioYAMLKey(t *testing.T) {
	var c Config
	if err := yaml.Unmarshal([]byte("swarm:\n  teammate_early_compact_ratio: 0.55\n"), &c); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if c.Swarm.TeammateEarlyCompactRatio != 0.55 {
		t.Fatalf("swarm.teammate_early_compact_ratio = %v, want 0.55", c.Swarm.TeammateEarlyCompactRatio)
	}
}

// TestDefaultSwarmTeammateEarlyCompactRatio pins the 0.70 default preset by
// DefaultConfig (the base Load unmarshals over), that an explicit
// swarm.teammate_early_compact_ratio: 0 overrides it (0 = disable), and
// that an unrelated swarm section leaves the default untouched.
func TestDefaultSwarmTeammateEarlyCompactRatio(t *testing.T) {
	if got := DefaultConfig().Swarm.TeammateEarlyCompactRatio; got != 0.70 {
		t.Fatalf("DefaultConfig swarm.teammate_early_compact_ratio = %v, want 0.70", got)
	}

	cfg := DefaultConfig()
	if err := yaml.Unmarshal([]byte("swarm:\n  teammate_early_compact_ratio: 0\n"), cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if cfg.Swarm.TeammateEarlyCompactRatio != 0 {
		t.Fatalf("explicit 0 must override the 0.70 default (disable), got %v", cfg.Swarm.TeammateEarlyCompactRatio)
	}

	cfg2 := DefaultConfig()
	if err := yaml.Unmarshal([]byte("swarm:\n  inbox_size: 16\n"), cfg2); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if cfg2.Swarm.TeammateEarlyCompactRatio != 0.70 {
		t.Fatalf("unset key must keep the 0.70 default, got %v", cfg2.Swarm.TeammateEarlyCompactRatio)
	}
}
