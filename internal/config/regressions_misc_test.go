// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package config

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/auth"
)

// ---- from zz_2284c_test.go ----

func Test2284C_ExplicitZeroSurvivesReload(t *testing.T) {
	ws := t.TempDir()
	t.Setenv("HOME", ws)
	t.Setenv("USERPROFILE", ws)
	instDir := InstanceDir(ws)
	if instDir == "" {
		t.Fatal("no instance dir")
	}
	if err := os.MkdirAll(instDir, 0o700); err != nil {
		t.Fatal(err)
	}
	instPath := InstanceConfigPath(ws)

	if err := os.WriteFile(instPath, []byte("max_iterations: 80\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _ := LoadWithInstance(filepath.Join(ws, ".ggcode", "ggcode.yaml"), ws)
	if cfg == nil || cfg.MaxIterations != 80 {
		t.Fatalf("step1: explicit 80 must apply, got %+v", cfg)
	}

	if err := os.WriteFile(instPath, []byte("max_iterations: 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg2, _ := LoadWithInstance(filepath.Join(ws, ".ggcode", "ggcode.yaml"), ws)
	if cfg2 == nil {
		t.Fatal("step2: load failed")
	}
	if cfg2.MaxIterations != 0 {
		t.Fatalf("step2: explicit 0 must survive (the #2284-C resurrection), got %d", cfg2.MaxIterations)
	}

	if err := os.WriteFile(instPath, []byte("language: zh-CN\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg3, _ := LoadWithInstance(filepath.Join(ws, ".ggcode", "ggcode.yaml"), ws)
	if cfg3 == nil {
		t.Fatal("step3: load failed")
	}
	if cfg3.MaxIterations != DefaultConfig().MaxIterations {
		t.Fatalf("step3: absent key falls back to the default, got %d want %d", cfg3.MaxIterations, DefaultConfig().MaxIterations)
	}
	if cfg3.Language != "zh-CN" {
		t.Fatalf("step3: unrelated explicit key still applies, got %q", cfg3.Language)
	}
}

// ---- from zz_issue1505_test.go ----

func TestRefreshClaudeOAuthTokenReusesFreshTokenOnDisk(t *testing.T) {
	store := auth.NewStore(filepath.Join(t.TempDir(), "provider_auth.json"))
	fresh := &auth.Info{
		ProviderID:   auth.ProviderAnthropic,
		Type:         "oauth",
		AccessToken:  "fresh-at",
		RefreshToken: "rotated-rt",
		ExpiresAt:    time.Now().Add(time.Hour),
	}
	if err := store.Save(fresh); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	got, err := refreshClaudeOAuthToken(store)
	if err != nil {
		t.Fatalf("refreshClaudeOAuthToken() error = %v", err)
	}
	if got != "fresh-at" {
		t.Fatalf("token = %q, want %q (fresh on-disk token must short-circuit)", got, "fresh-at")
	}
}

func TestRefreshClaudeOAuthTokenMissingCredentials(t *testing.T) {
	store := auth.NewStore(filepath.Join(t.TempDir(), "provider_auth.json"))
	_, err := refreshClaudeOAuthToken(store)
	if err == nil {
		t.Fatal("expected error for missing credentials")
	}
	if !strings.Contains(err.Error(), "/login") {
		t.Fatalf("error should point at /login, got: %v", err)
	}
}

func TestRefreshClaudeOAuthTokenExpiredNoRefreshToken(t *testing.T) {
	store := auth.NewStore(filepath.Join(t.TempDir(), "provider_auth.json"))
	expired := &auth.Info{
		ProviderID:  auth.ProviderAnthropic,
		Type:        "oauth",
		AccessToken: "stale-at",
		ExpiresAt:   time.Now().Add(-time.Hour),
	}
	if err := store.Save(expired); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	_, err := refreshClaudeOAuthToken(store)
	if err == nil {
		t.Fatal("expected error for expired token without refresh token")
	}
	if !strings.Contains(err.Error(), "/login") {
		t.Fatalf("error should point at /login, got: %v", err)
	}
}

// ---- from zz_issue2054_test.go ----

func TestGoolmTagUsage(t *testing.T) {
	cases := []struct {
		name     string
		makefile string
		want     bool
	}{
		{"value names goolm", "TAGS := goolm\n", true},
		{"conditional goolm", "TAGS ?= goolm\n", true},
		{"append goolm", "TAGS += goolm\n", true},
		{"plain equals", "TAGS = goolm\n", true},
		{"posix assignment", "TAGS ::= goolm\n", true},

		{"reference line-leading", "build:\n\t-tags $(TAGS) go build .\n", true},
		{"reference equals form", "check:\n\tgo vet -tags=$(TAGS) ./...\n", true},

		{"release image labels", "TAGS := v1.2.3 production\n", false},
		{"docker tags value", "TAGS ?= docker\n", false},
		{"suffixed variable name", "TAGS_APPEND := goolm-ish\n", false},
		{"prefixed variable name", "DOCKER_TAGS := goolm\n", false},
		{"comment mention", "# TAGS := goolm\n", false},
		{"unrelated", "build:\n\tgo build ./...\n", false},
	}
	for _, c := range cases {
		if got := goolmTagUsage(c.makefile); got != c.want {
			t.Errorf("%s: goolmTagUsage(%q) = %v, want %v", c.name, c.makefile, got, c.want)
		}
	}
}

// ---- from zz_issue2391_test.go ----

func TestPatchMCPServerTypeSwitchClearsWS(t *testing.T) {
	base := MCPServerConfig{
		Name:    "s",
		Type:    "stdio",
		Command: "npx",
		Args:    []string{"-y", "some-server"},
	}
	patched := patchMCPServerConfig(base, MCPServerConfig{Type: "ws", URL: "ws://h/ws"})
	if patched.Command != "" || patched.Args != nil {
		t.Fatalf("stdio→ws kept stdio fields: command=%q args=%v", patched.Command, patched.Args)
	}
	if patched.URL != "ws://h/ws" {
		t.Fatalf("URL not patched: %q", patched.URL)
	}

	for _, ty := range []string{"http", "sse"} {
		p := patchMCPServerConfig(base, MCPServerConfig{Type: ty, URL: "https://h"})
		if p.Command != "" || p.Args != nil {
			t.Fatalf("stdio→%s kept stdio fields", ty)
		}
	}

	same := patchMCPServerConfig(base, MCPServerConfig{Type: "stdio", Command: "other"})
	if same.Command != "other" || len(same.Args) != 2 {
		t.Fatalf("same-type patch clobbered fields: %+v", same)
	}
}

// ---- from zz_issue2911_test.go ----

func TestIssue2911UpsertSemantics(t *testing.T) {
	cfg := &Config{}
	if cfg.UpsertVendorEndpoint("", "ep") {
		t.Fatal("empty vendor must be a no-op")
	}
	if !cfg.UpsertVendorEndpoint("v", "ep") {
		t.Fatal("first upsert must report changed")
	}
	if cfg.UpsertVendorEndpoint("v", "ep") {
		t.Fatal("idempotent upsert must not report changed")
	}
	if !cfg.UpsertVendorEndpoint("v", "ep2") {
		t.Fatal("new endpoint on existing vendor must report changed")
	}
	vc, ok := cfg.Vendors["v"]
	if !ok || len(vc.Endpoints) != 2 {
		t.Fatalf("expected 2 endpoints, got %+v", cfg.Vendors["v"])
	}
	var nilCfg *Config
	if nilCfg.UpsertVendorEndpoint("v", "ep") {
		t.Fatal("nil config must be a safe no-op")
	}
}

func TestIssue2911ConcurrentVendorsWriters(t *testing.T) {
	cfg := &Config{Vendors: map[string]VendorConfig{
		"existing": {Endpoints: map[string]EndpointConfig{"api": {}}},
	}}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				cfg.UpsertVendorEndpoint("new-vendor", "ep")
			}
		}()
		go func() {
			defer wg.Done()

			for j := 0; j < 50; j++ {
				if err := cfg.SetVendorAPIKey("existing", "${TEST_KEY_2911}"); err != nil {
					t.Errorf("SetVendorAPIKey: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()
	vc, ok := cfg.Vendors["new-vendor"]
	if !ok {
		t.Fatal("new-vendor missing after concurrent upserts")
	}
	if _, ok := vc.Endpoints["ep"]; !ok {
		t.Fatal("endpoint ep missing after concurrent upserts")
	}
}

// ---- from zz_issue3524_test.go ----

func rawWithServers(servers ...map[string]interface{}) map[string]interface{} {
	list := make([]interface{}, len(servers))
	for i, s := range servers {
		list[i] = s
	}
	return map[string]interface{}{"mcp_servers": list}
}

func srvEnv(name string, env map[string]interface{}) map[string]interface{} {
	m := map[string]interface{}{"env": env}
	if name != "" {
		m["name"] = name
	}
	return m
}

func TestIssue3524_AnonymousServerMigrates(t *testing.T) {

	raw := rawWithServers(srvEnv("", map[string]interface{}{"TOKEN": "sk-plain-123456"}))
	f := APIKeyFinding{Section: "mcp_env", KeyPath: "mcp_servers[mcp_0].env.TOKEN", EnvVar: "MCP_0_TOKEN"}
	entries := map[string]string{}
	migrateMCPFinding(raw, f, entries)

	env, _ := raw["mcp_servers"].([]interface{})[0].(map[string]interface{})["env"].(map[string]interface{})
	got, _ := env["TOKEN"].(string)
	if !strings.HasPrefix(got, "${MCP_0_TOKEN}") {
		t.Fatalf("anonymous server env must migrate to a reference, got %q", got)
	}
	if entries["MCP_0_TOKEN"] != "sk-plain-123456" {
		t.Fatalf("secret must be captured in envEntries, got %v", entries)
	}
}

func TestIssue3524_DuplicateNamesBothMigrate(t *testing.T) {
	raw := rawWithServers(
		srvEnv("dup", map[string]interface{}{"TOKEN": "sk-first-aaa111"}),
		srvEnv("dup", map[string]interface{}{"TOKEN": "sk-second-bbb222"}),
	)
	f := APIKeyFinding{Section: "mcp_env", KeyPath: "mcp_servers[dup].env.TOKEN", EnvVar: "MCP_DUP_TOKEN"}
	entries := map[string]string{}
	migrateMCPFinding(raw, f, entries)

	for i := 0; i < 2; i++ {
		env, _ := raw["mcp_servers"].([]interface{})[i].(map[string]interface{})["env"].(map[string]interface{})
		got, _ := env["TOKEN"].(string)
		if !strings.HasPrefix(got, "${MCP_DUP_TOKEN}") {
			t.Fatalf("server %d with duplicate name must also migrate, got %q", i, got)
		}
	}
}

func TestIssue3524_NamedServerStillMigrates(t *testing.T) {
	raw := rawWithServers(srvEnv("real", map[string]interface{}{"TOKEN": "sk-named-ccc333"}))
	f := APIKeyFinding{Section: "mcp_env", KeyPath: "mcp_servers[real].env.TOKEN", EnvVar: "MCP_REAL_TOKEN"}
	entries := map[string]string{}
	migrateMCPFinding(raw, f, entries)
	env, _ := raw["mcp_servers"].([]interface{})[0].(map[string]interface{})["env"].(map[string]interface{})
	got, _ := env["TOKEN"].(string)
	if got != "${MCP_REAL_TOKEN}" {
		t.Fatalf("named server migration regressed: %q", got)
	}
}

// ---- from zz_issue4633_test.go ----

func TestIssue4633_MigrationCarriesAllEndpoints(t *testing.T) {
	cfg := &Config{
		Vendors: map[string]VendorConfig{
			"ai-gateway": {Endpoints: map[string]EndpointConfig{}},
			"openrouter": {
				APIKey: "VENDOR-LEVEL-KEY",
				Endpoints: map[string]EndpointConfig{
					"a-first": {APIKey: "SECRET-A", BaseURL: "https://a.example"},
					"b-mid":   {APIKey: "SECRET-B", BaseURL: "https://b.example"},
					"c-last":  {APIKey: "SECRET-C", BaseURL: "https://c.example"},
				},
			},
		},
	}
	mergeDefaultEndpoints(cfg, DefaultConfig())

	if _, ok := cfg.Vendors["openrouter"]; ok {
		t.Fatal("legacy vendor must be migrated away")
	}
	ag := cfg.Vendors["ai-gateway"]

	if got := ag.Endpoints["openrouter"].APIKey; got != "VENDOR-LEVEL-KEY" {
		t.Fatalf("primary endpoint key = %q, want VENDOR-LEVEL-KEY (#959 placement)", got)
	}

	for name, want := range map[string]string{
		"openrouter-a-first": "SECRET-A",
		"openrouter-b-mid":   "SECRET-B",
		"openrouter-c-last":  "SECRET-C",
	} {
		ep, ok := ag.Endpoints[name]
		if !ok {
			t.Fatalf("namespaced endpoint %s missing - credential irreversibly dropped (#4633)", name)
		}
		if ep.APIKey != want {
			t.Fatalf("endpoint %s key = %q, want %q", name, ep.APIKey, want)
		}
	}
}

func TestIssue4633_ExistingTargetStillCarriesLegacy(t *testing.T) {
	cfg := &Config{
		Vendors: map[string]VendorConfig{
			"ai-gateway": {Endpoints: map[string]EndpointConfig{
				"openrouter": {APIKey: "GATEWAY-KEY"},
			}},
			"openrouter": {
				Endpoints: map[string]EndpointConfig{
					"custom-ep": {APIKey: "LEGACY-EP-KEY"},
				},
			},
		},
	}
	mergeDefaultEndpoints(cfg, DefaultConfig())

	ag := cfg.Vendors["ai-gateway"]
	ep, ok := ag.Endpoints["openrouter-custom-ep"]
	if !ok {
		t.Fatal("legacy custom endpoint dropped when target name existed (#4633 case B)")
	}
	if ep.APIKey != "LEGACY-EP-KEY" {
		t.Fatalf("legacy endpoint key = %q, want LEGACY-EP-KEY", ep.APIKey)
	}
	if got := ag.Endpoints["openrouter"].APIKey; got != "GATEWAY-KEY" {
		t.Fatalf("existing gateway key must never be overwritten, got %q", got)
	}
}

// ---- from zz_issue5050_test.go ----

// #5050: the hint regex consumed each match's trailing boundary char, so a
// later, larger k/m token in the same model name lost its leading boundary
// and never matched - the take-max silently degraded to the smaller hint
// (8k-128k -> 8000, a 16x underestimate).
func TestIssue5050LaterLargerTokenWins(t *testing.T) {
	cases := []struct {
		model string
		want  int
	}{
		{"testmodel-8k-128k", 128000},
		{"glm-4-9k-200k", 200000},
		// Later SMALLER token still loses to the earlier larger one.
		{"big-1m-small-8k", 1000000},
		// Single tokens unchanged.
		{"plain-32k", 32000},
		{"huge-2m", 2000000},
		// No hint -> 0 (legacy fallback path).
		{"totally-unrelated-model", 0},
		// Adjacent tokens separated only by the boundary char still both match.
		{"8k,128k", 128000},
	}
	for _, tc := range cases {
		if got := parseContextWindowHint(tc.model); got != tc.want {
			t.Fatalf("parseContextWindowHint(%q) = %d, want %d", tc.model, got, tc.want)
		}
	}
}

// ---- from zz_issue5087_test.go ----

// #5087: PR #5050's fix (merged via racing #5052) changed the hint parser in
// TWO places - the live parser (internal/config/context_window.go) AND the
// staticCode() generator template (scripts/sync-model-caps.go). The racing
// superseded branch (#5053) carried a sync guard, but its constants anchor its
// OWN implementation shape (simplified pattern + leading-check), which does not
// match the merged #5052 shape (original pattern kept + FindStringSubmatchIndex
// manual scan + resume at end of group 3). This guard pins the MERGED shape in
// both copies so neither a hand-edit divergence nor the next
// `go run scripts/sync-model-caps.go` can silently reintroduce the
// boundary-consuming parser.
func TestIssue5087GeneratorSyncGuard(t *testing.T) {
	const (
		// The manual-scan API both copies must use (non-overlapping-safe).
		manualScan = "FindStringSubmatchIndex"
		// Resume point: end of group 3 (the k/m suffix) - the trailing
		// boundary char is left for the next token's leading boundary.
		resumeInvariant = "i += loc[7]"
		// The consuming call form that must NOT appear. Note: without the
		// trailing '(' this would false-positive on FindAllStringSubmatchIndex.
		consumingCall = "FindAllStringSubmatch("
		// Issue marker comment carried by both copies.
		marker = "#5050"
	)
	for _, path := range []string{
		"context_window.go",
		"../../scripts/sync-model-caps.go",
	} {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("#5087 read %s: %v", path, err)
		}
		code := string(src)
		if !strings.Contains(code, manualScan) {
			t.Errorf("#5087 %s lacks the %s manual-scan API", path, manualScan)
		}
		if !strings.Contains(code, resumeInvariant) {
			t.Errorf("#5087 %s lacks the group-3 resume invariant %q", path, resumeInvariant)
		}
		if strings.Contains(code, consumingCall) {
			t.Errorf("#5087 %s still contains the boundary-consuming call %q", path, consumingCall)
		}
		if !strings.Contains(code, marker) {
			t.Errorf("#5087 %s lacks the %s marker comment", path, marker)
		}
	}
}

// Richer edge-case rows lost with #5053: mixed k->m where the LARGER token
// comes later (4k-1m) - the worst-case underestimate face of the original bug.
func TestIssue5087MixedUnitTokens(t *testing.T) {
	cases := []struct {
		model string
		want  int
	}{
		{"test-4k-1m", 1000000},
		{"test-1m-4k", 1000000}, // later SMALLER loses to earlier larger
		{"8k-128k", 128000},
		{"4k,1m,2m", 2000000},
	}
	for _, tc := range cases {
		if got := parseContextWindowHint(tc.model); got != tc.want {
			t.Errorf("parseContextWindowHint(%q) = %d, want %d", tc.model, got, tc.want)
		}
	}
}

// Remaining #5053 edge-case rows the first pass dropped (QA review of PR #5089
// flagged them as hardening-left-on-the-table): greedy digit-run and the
// b-suffix false-positive shape, plus separator variants.
func TestIssue5087EdgeRows(t *testing.T) {
	cases := []struct {
		model string
		want  int
	}{
		{"test-16384k-x", 16384000}, // greedy digit-run: trailing -x must not eat the hint
		{"v2-30b-128k", 128000},     // 30b is NOT a window hint (no k/m); 128k wins
		{"qwen3-32b-1m", 1000000},   // sibling b-suffix shape: 32b ignored, 1m wins
		{"model-4k_1m", 1000000},    // underscore separator
		{"model 8k 128k", 128000},   // space separator
		{"model.4k.1m", 1000000},    // dot separator
	}
	for _, tc := range cases {
		if got := parseContextWindowHint(tc.model); got != tc.want {
			t.Errorf("parseContextWindowHint(%q) = %d, want %d", tc.model, got, tc.want)
		}
	}
}

// ---- from zz_issue5418_test.go ----

// TestIssue5418CommandAndTimeoutPrefix pins the #5418 residual fixes: the
// `command` wrapper joins the skip-list, and `timeout` consumes its duration
// argument (bare and suffixed forms) so the unit heads with the real gh
// invocation. Flag-led timeout and sudo-with-argument stay conservative
// (known-limit class shared with agent-side #5342, pinned here to prevent
// re-discovery).
func TestIssue5418CommandAndTimeoutPrefix(t *testing.T) {
	def := DefaultMergeGateCommands
	cases := []struct {
		cmd     string
		wantPR  int
		wantHit bool
	}{
		// #5418 QA probe table residuals -> gated
		{"command gh pr merge 5356", 5356, true},
		{"timeout 30 gh pr merge 5356", 5356, true},
		// duration suffixes (QA hardening note 1: 30s/2m/1h must not re-open the hole)
		{"timeout 30s gh pr merge 5356", 5356, true},
		{"timeout 2m gh pr merge 5356", 5356, true},
		{"timeout 1h gh pr close 42", 42, true},
		{"timeout 1.5s gh pr merge 5356", 5356, true},
		// wrappers compose
		{"sudo timeout 30 gh pr merge 5356", 5356, true},
		{"command sudo gh pr merge 5356", 5356, true},
		{"env T=1 timeout 30 gh pr merge 5356", 5356, true},
		// conservative side: flag-led timeout stops the strip (known-limit)
		{"timeout -k 5 30 gh pr merge 5356", 0, false},
		{"timeout --foreground 30 gh pr merge 5356", 0, false},
		// conservative side: command -v strips only the wrapper, stops at -v
		{"command -v gh pr merge 5356", 0, false},
		// conservative side: sudo-with-argument keeps -u (agent-side #5342 class)
		{"sudo -u x gh pr merge 5356", 0, false},
		// non-merge commands under every new shape stay ungated
		{"command go test ./...", 0, false},
		{"timeout 30 go test ./...", 0, false},
		{"timeout 30s make lint", 0, false},
		{"command echo gh pr merge 5356", 0, false},
	}
	for _, tc := range cases {
		pr, hit := MatchMergeGateCommand(tc.cmd, def)
		if hit != tc.wantHit || (hit && pr != tc.wantPR) {
			t.Errorf("MatchMergeGateCommand(%q) = %d,%v want %d,%v", tc.cmd, pr, hit, tc.wantPR, tc.wantHit)
		}
	}
}

// ---- from zz_issue5527_test.go ----

// TestIssue5527DryRunRoundsPins covers the #5527 opt-in dry-run flags on the
// memory.curator config surface: parse, accessor defaults, negative clamp,
// and the default-off (nil) byte-identical contract.
func TestIssue5527DryRunRoundsPins(t *testing.T) {
	withTestHome(t)
	path := filepath.Join(t.TempDir(), "ggcode.yaml")
	yaml := `memory:
  curator:
    sweep: true
    dry_run_rounds: 3
    dry_run: true
`
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got := cfg.MemoryCuratorSweepDryRunRounds(); got != 3 {
		t.Errorf("dry_run_rounds accessor = %d, want 3", got)
	}
	if !cfg.MemoryCuratorSweepForceDryRun() {
		t.Error("dry_run accessor = false, want true")
	}
	if !cfg.MemoryCuratorSweepEnabled() {
		t.Error("sweep accessor = false, want true")
	}
}

// TestIssue5527DryRunDefaultsOff pins the default (flag absent) contract:
// both dry-run surfaces read as off — the autonomy path stays
// byte-identical (same class as #5511's MaxNoDiffRounds default).
func TestIssue5527DryRunDefaultsOff(t *testing.T) {
	withTestHome(t)
	path := filepath.Join(t.TempDir(), "ggcode.yaml")
	if err := os.WriteFile(path, []byte("language: en\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got := cfg.MemoryCuratorSweepDryRunRounds(); got != 0 {
		t.Errorf("absent dry_run_rounds must read 0, got %d", got)
	}
	if cfg.MemoryCuratorSweepForceDryRun() {
		t.Error("absent dry_run must read false")
	}
}

// TestIssue5527NegativeRoundsClamped pins that a negative N is clamped to 0
// (off) rather than enabling anything.
func TestIssue5527NegativeRoundsClamped(t *testing.T) {
	withTestHome(t)
	path := filepath.Join(t.TempDir(), "ggcode.yaml")
	yaml := "memory:\n  curator:\n    dry_run_rounds: -2\n"
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got := cfg.MemoryCuratorSweepDryRunRounds(); got != 0 {
		t.Errorf("negative dry_run_rounds must clamp to 0, got %d", got)
	}
}

// ---- from zz_issue609_test.go ----

func TestIssue609InstanceSubconfigsDoNotLeakToGlobal(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	cfgPath := filepath.Join(cfgDir, "ggcode.yaml")
	globalYAML := `
vendor: testv
endpoint: main
model: m1
vendors:
  testv:
    api_key: globalkey609
    endpoints:
      main:
        protocol: openai
        base_url: https://global.example.com/v1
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
subagents:
  max_concurrent: 7
swarm:
  inbox_size: 64
a2a:
  port: 4545
`
	instPath := filepath.Join(instDir, "ggcode.yaml")
	if err := os.WriteFile(instPath, []byte(instYAML), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadWithInstance(cfgPath, ws)
	if err != nil {
		t.Fatalf("LoadWithInstance: %v", err)
	}

	if cfg.SubAgents.MaxConcurrent != 7 {
		t.Fatalf("subagents.max_concurrent should be merged in memory, got %d", cfg.SubAgents.MaxConcurrent)
	}
	if cfg.Swarm.InboxSize != 64 {
		t.Fatalf("swarm.inbox_size should be merged in memory, got %d", cfg.Swarm.InboxSize)
	}
	if cfg.A2A.Port != 4545 {
		t.Fatalf("a2a.port should be merged in memory, got %d", cfg.A2A.Port)
	}

	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	global, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("reading global config: %v", err)
	}
	for _, leaked := range []string{"max_concurrent", "inbox_size", "4545"} {
		if strings.Contains(string(global), leaked) {
			t.Errorf("instance key %q leaked into global ggcode.yaml (#609). file:\n%s", leaked, global)
		}
	}

	inst, err := os.ReadFile(instPath)
	if err != nil {
		t.Fatalf("reading instance config: %v", err)
	}
	for _, want := range []string{"max_concurrent", "inbox_size", "4545"} {
		if !strings.Contains(string(inst), want) {
			t.Errorf("instance key %q should remain in the instance file. file:\n%s", want, inst)
		}
	}
}

func TestIssue609InstanceFieldsRegistered(t *testing.T) {
	global := &Config{}
	instance := &Config{
		A2A:       A2AConfig{MaxTasks: 11},
		SubAgents: SubAgentConfig{MaxConcurrent: 7},
		Swarm:     SwarmConfig{InboxSize: 64},
	}
	MergeInstance(global, instance)

	fields := global.InstanceFields()
	have := map[string]bool{}
	for _, f := range fields {
		have[f] = true
	}
	for _, key := range []string{"a2a", "subagents", "swarm"} {
		if !have[key] {
			t.Errorf("instanceFields missing %q after MergeInstance; got %v", key, fields)
		}
	}
}

// ---- from zz_r267_budget_validate_test.go ----

func TestValidateSubAgentBudgetsRejectNegative(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*Config)
		want string
	}{
		{
			name: "max_total negative",
			mut:  func(c *Config) { c.SubAgents.MaxTotal = -1 },
			want: "subagents.max_total must not be negative",
		},
		{
			name: "max_concurrent negative",
			mut:  func(c *Config) { c.SubAgents.MaxConcurrent = -1 },
			want: "subagents.max_concurrent must not be negative",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := DefaultConfig()
			tc.mut(c)
			err := c.Validate()
			if err == nil {
				t.Fatalf("Validate() = nil, want error containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() error = %q, want it to contain %q", err.Error(), tc.want)
			}
		})
	}
}

func TestValidateSubAgentBudgetZeroUnlimited(t *testing.T) {
	c := DefaultConfig()
	if c.SubAgents.MaxTotal != 0 {
		t.Fatalf("default MaxTotal = %d, want 0 (unlimited)", c.SubAgents.MaxTotal)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("Validate() with default MaxTotal should pass, got %v", err)
	}
}

// ---- from zz_r415_session_time_budget_test.go ----

func r415TimeBudgetConfig(budget time.Duration) *Config {
	cfg := DefaultConfig()
	cfg.Vendor = "openai"
	cfg.Endpoint = "api"
	cfg.Model = "gpt-4o-mini"
	cfg.Vendors["openai"].Endpoints["api"] = EndpointConfig{
		DisplayName:   "OpenAI API",
		Protocol:      "openai",
		BaseURL:       "https://api.openai.com/v1",
		DefaultModel:  "gpt-4o-mini",
		SelectedModel: "gpt-4o-mini",
		ContextWindow: 64000,
		MaxTokens:     4096,
	}
	cfg.SessionTimeBudget = budget
	return cfg
}

func TestR415_SessionTimeBudgetValidation(t *testing.T) {
	for _, budget := range []time.Duration{0, 10 * time.Minute} {
		if err := r415TimeBudgetConfig(budget).Validate(); err != nil {
			t.Fatalf("Validate() = %v, want nil for budget %v", err, budget)
		}
	}
	err := r415TimeBudgetConfig(-time.Minute).Validate()
	if err == nil || !strings.Contains(err.Error(), "session_time_budget") {
		t.Fatalf("negative budget: err = %v, want session_time_budget error", err)
	}
}
