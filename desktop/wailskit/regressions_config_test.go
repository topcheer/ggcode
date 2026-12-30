// config regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package wailskit

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_f4_n3_handover_test.go ----

// F4 #6286 note (3): OnConfigProviderChanged set the resolved provider with a
// bare agent.SetProvider - the one switch path outside ApplyProviderToAgent's
// read-SetProvider-retire hand-over (providerHandoverMu). Racing an apply on
// the same agent it superseded a provider nobody had read as current, so that
// tape was never retired and its record handle stayed open until process exit;
// and it left the desktop's config-change switch without the tape, limits and
// vision flags every other path applies. It now goes through
// ApplyProviderToAgent like the bridge's other switch sites. Two proofs: a
// solo switch must land a taped provider (the hand-over wrapped it) and
// release the superseded one; a switch racing applies must leave every known
// handle closed after CloseLLMTape. Mutation: back to the bare SetProvider ->
// the solo switch lands an untaped provider -> RED; and the bare set never
// retires whatever was current, so the racing round reports "handle(s) still
// open" -> RED.
const f4N3YAML = `vendor: alpha
endpoint: main
model: modelB
vendors:
  alpha:
    api_key: test-key
    endpoints:
      main:
        protocol: anthropic
        base_url: https://a.example.com
        defaultModel: modelB
`

// f4N3Bridge installs the YAML as the global config (OnConfigProviderChanged
// re-syncs b.cfg from it first) and returns a bridge bound to the agent, the
// way the desktop holds it. No session, no store, no event sink: the switch
// only needs the agent.
func f4N3Bridge(t *testing.T, ag *agent.Agent) *ChatBridge {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ggcode.yaml")
	if err := os.WriteFile(path, []byte(f4N3YAML), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	prev := GetGlobalConfig()
	t.Cleanup(func() { SetConfig(prev) })
	SetConfig(cfg)
	return &ChatBridge{cfg: cfg, agent: ag}
}

func f4N3RecordMode(t *testing.T) {
	t.Helper()
	t.Setenv("GGCODE_LLM_TAPE", "record:"+filepath.Join(t.TempDir(), "t.jsonl"))
	t.Setenv("GGCODE_LLM_FAULT", "")
	t.Setenv("HOME", t.TempDir())
}

func TestOnConfigProviderChangedGoesThroughTheProviderHandover(t *testing.T) {
	f4N3RecordMode(t)
	base := config.ResolvedEndpoint{Protocol: "anthropic", Model: "m1"}
	prov := &tapeFakeProvider{}
	ag := agent.NewAgent(prov, tool.NewRegistry(), "", 10)
	agentruntime.ApplyProviderToAgent(ag, prov, &base)
	initial, ok := ag.Provider().(*provider.TapeProvider)
	if !ok {
		t.Fatalf("record mode must wrap the provider, got %T", ag.Provider())
	}
	b := f4N3Bridge(t, ag)
	b.OnConfigProviderChanged()
	current, ok := ag.Provider().(*provider.TapeProvider)
	if !ok {
		t.Fatalf("OnConfigProviderChanged must land the switch through the hand-over, which wraps the record tape; the agent's provider is %T", ag.Provider())
	}
	if current == initial {
		t.Fatal("the switch must install a new provider")
	}
	agentruntime.CloseLLMTape(ag)
	if !initial.Closed() || !current.Closed() {
		t.Fatalf("after the switch CloseLLMTape must release both the superseded and the current tape (initial closed=%v, current closed=%v)", initial.Closed(), current.Closed())
	}
}

func TestOnConfigProviderChangedRacingAppliesRetiresEverySupersededTape(t *testing.T) {
	f4N3RecordMode(t)
	base := config.ResolvedEndpoint{Protocol: "anthropic", Model: "m1"}
	const rounds, workers, switches = 10, 8, 8
	for round := 0; round < rounds; round++ {
		prov := &tapeFakeProvider{}
		ag := agent.NewAgent(prov, tool.NewRegistry(), "", 10)
		agentruntime.ApplyProviderToAgent(ag, prov, &base)
		initial, ok := ag.Provider().(*provider.TapeProvider)
		if !ok {
			t.Fatalf("record mode must wrap the provider, got %T", ag.Provider())
		}
		// Each worker wraps the tape itself so it can report the handle it
		// owns (the agentruntime pin's technique).
		var tapes []*provider.TapeProvider
		var applied []provider.Provider
		for i := 0; i < workers; i++ {
			wrapped := provider.WrapLLMTapeFromEnv(prov)
			tp, ok := wrapped.(*provider.TapeProvider)
			if !ok {
				t.Fatalf("record mode must wrap the worker's provider, got %T", wrapped)
			}
			tapes = append(tapes, tp)
			applied = append(applied, wrapped)
		}
		b := f4N3Bridge(t, ag)
		start := make(chan struct{})
		var wg sync.WaitGroup
		// The desktop's config-change switches, from one goroutine (the UI
		// thread's): OnConfigProviderChanged reads b.cfg unlocked, as in
		// production, where only that thread calls it.
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := 0; i < switches; i++ {
				b.OnConfigProviderChanged()
			}
		}()
		for _, wrapped := range applied {
			wg.Add(1)
			go func(p provider.Provider) {
				defer wg.Done()
				<-start
				agentruntime.ApplyProviderToAgent(ag, p, &base)
			}(wrapped)
		}
		close(start)
		wg.Wait()
		agentruntime.CloseLLMTape(ag)
		open := 0
		for _, tp := range append([]*provider.TapeProvider{initial}, tapes...) {
			if !tp.Closed() {
				open++
			}
		}
		if open != 0 {
			t.Fatalf("round %d: %d of %d record handles still open after CloseLLMTape: a switch outside the hand-over superseded a tape nobody retired", round, open, workers+1)
		}
	}
}

// ---- from zz_issue3770_test.go ----

func TestIssue3770_BogusPresetLeavesConfigUntouched(t *testing.T) {
	_, _ = setupConfigTestEnv(t, "")

	cfg := GetGlobalConfig()
	cfg.Model = "original-model"
	before := cfg.Model

	err := UpdateConfig(map[string]interface{}{
		"model":             "new-model",
		"impersonatePreset": "bogus-preset-id",
	})
	if err == nil {
		t.Fatal("expected unknown-preset error, got nil")
	}
	if !strings.Contains(err.Error(), "unknown impersonation preset") {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.Model != before {
		t.Fatalf("half-applied update: cfg.Model = %q, want %q", cfg.Model, before)
	}
	if cfg.Impersonation.Preset == "bogus-preset-id" {
		t.Fatalf("bogus preset id leaked into cfg.Impersonation.Preset")
	}
}

func TestIssue3770_ValidPresetStillApplies(t *testing.T) {
	_, _ = setupConfigTestEnv(t, "")

	presets := provider.DefaultImpersonationPresets()
	if len(presets) == 0 {
		t.Skip("no default impersonation presets in this build")
	}
	validID := presets[0].ID

	cfg := GetGlobalConfig()
	if err := UpdateConfig(map[string]interface{}{
		"model":             "new-model",
		"impersonatePreset": validID,
	}); err != nil {
		t.Fatalf("valid preset rejected: %v", err)
	}
	if cfg.Model != "new-model" {
		t.Fatalf("model not applied: %q", cfg.Model)
	}
	if cfg.Impersonation.Preset != validID {
		t.Fatalf("preset not applied: %q", cfg.Impersonation.Preset)
	}
}

// ---- from zz_issue740_test.go ----

func issue740Setup(t *testing.T) (*config.Config, string) {
	t.Helper()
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
language: en
default_mode: supervised
max_iterations: 10
vendors:
  a:
    endpoints:
      main:
        protocol: openai
        base_url: https://a.example.com/v1
`
	if err := os.WriteFile(cfgPath, []byte(globalYAML), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	SetConfig(cfg)
	return cfg, cfgPath
}

func issue740AssertUntouched(t *testing.T, cfg *config.Config, where string) {
	t.Helper()
	if cfg.Vendor != "a" {
		t.Errorf("%s: cfg.Vendor = %q, want unchanged %q (#740 partial mutation)", where, cfg.Vendor, "a")
	}
	if cfg.Endpoint != "main" {
		t.Errorf("%s: cfg.Endpoint = %q, want %q", where, cfg.Endpoint, "main")
	}
	if cfg.Model != "m1" {
		t.Errorf("%s: cfg.Model = %q, want %q", where, cfg.Model, "m1")
	}
	if cfg.Language != "en" {
		t.Errorf("%s: cfg.Language = %q, want %q", where, cfg.Language, "en")
	}
	if cfg.DefaultMode != "supervised" {
		t.Errorf("%s: cfg.DefaultMode = %q, want %q", where, cfg.DefaultMode, "supervised")
	}
	if cfg.MaxIterations != 10 {
		t.Errorf("%s: cfg.MaxIterations = %d, want 10", where, cfg.MaxIterations)
	}
	fc, err := GetFullConfig()
	if err != nil {
		t.Fatalf("%s: GetFullConfig: %v", where, err)
	}
	if fc.Vendor != "a" || fc.Model != "m1" || fc.Language != "en" || fc.DefaultMode != "supervised" || fc.MaxIter != 10 {
		t.Errorf("%s: GetFullConfig reports polluted values (#740): %+v", where, fc)
	}
}

func TestIssue740BatchVendorErrorLeavesConfigUntouched(t *testing.T) {
	cfg, cfgPath := issue740Setup(t)
	before, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	bad := map[string]interface{}{
		"vendor":        "ghost",
		"endpoint":      "main",
		"model":         "evil-model",
		"language":      "zh",
		"defaultMode":   "bypass",
		"maxIterations": float64(999),
		"baseURL":       "https://evil.example.com/v1",
	}
	if err := UpdateConfig(bad); err == nil {
		t.Fatal("UpdateConfig with nonexistent vendor must fail")
	} else if !strings.Contains(err.Error(), "vendor") {
		t.Errorf("unexpected error: %v", err)
	}

	issue740AssertUntouched(t, cfg, "after vendor error")

	after, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("config file changed despite failed update (#740):\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestIssue740BatchEndpointErrorLeavesConfigUntouched(t *testing.T) {
	cfg, cfgPath := issue740Setup(t)
	before, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	bad := map[string]interface{}{
		"endpoint":      "ghost-ep",
		"model":         "evil-model",
		"language":      "zh",
		"maxIterations": float64(999),
		"baseURL":       "https://evil.example.com/v1",
	}
	if err := UpdateConfig(bad); err == nil {
		t.Fatal("UpdateConfig with nonexistent endpoint must fail")
	} else if !strings.Contains(err.Error(), "endpoint") {
		t.Errorf("unexpected error: %v", err)
	}

	issue740AssertUntouched(t, cfg, "after endpoint error")

	after, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("config file changed despite failed update (#740):\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestIssue740BadDurationsLeaveConfigUntouched(t *testing.T) {
	cases := []struct {
		name   string
		values map[string]interface{}
		wantIn string
	}{
		{
			name: "subAgentTimeout",
			values: map[string]interface{}{
				"model":                 "evil-model",
				"language":              "zh",
				"maxIterations":         float64(999),
				"subAgentMaxConcurrent": float64(13),
				"subAgentTimeout":       "45 fortnights",
			},
			wantIn: "subAgentTimeout",
		},
		{
			name: "swarmTimeout",
			values: map[string]interface{}{
				"model":             "evil-model",
				"language":          "zh",
				"maxIterations":     float64(999),
				"swarmMaxTeammates": float64(7),
				"swarmTimeout":      "not-a-duration",
			},
			wantIn: "swarmTimeout",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, cfgPath := issue740Setup(t)
			wantSub := cfg.SubAgents.Timeout
			wantSwarm := cfg.Swarm.TeammateTimeout
			before, err := os.ReadFile(cfgPath)
			if err != nil {
				t.Fatal(err)
			}

			if err := UpdateConfig(tc.values); err == nil {
				t.Fatal("UpdateConfig with invalid duration must fail")
			} else if !strings.Contains(err.Error(), tc.wantIn) {
				t.Errorf("error should mention %s, got: %v", tc.wantIn, err)
			}

			issue740AssertUntouched(t, cfg, "after duration error")
			if cfg.SubAgents.Timeout != wantSub {
				t.Errorf("SubAgents.Timeout = %v, want unchanged %v", cfg.SubAgents.Timeout, wantSub)
			}
			if cfg.Swarm.TeammateTimeout != wantSwarm {
				t.Errorf("Swarm.TeammateTimeout = %v, want unchanged %v", cfg.Swarm.TeammateTimeout, wantSwarm)
			}

			after, err := os.ReadFile(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != string(before) {
				t.Errorf("config file changed despite failed update (#740):\nbefore:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}

func TestIssue740ValidBatchStillAppliesAndSaves(t *testing.T) {
	cfg, cfgPath := issue740Setup(t)

	good := map[string]interface{}{
		"vendor":          "a",
		"endpoint":        "main",
		"model":           "m2",
		"language":        "zh",
		"maxIterations":   float64(20),
		"baseURL":         "https://b740.example.com/v1",
		"subAgentTimeout": "90s",
		"swarmTimeout":    "3m",
	}
	if err := UpdateConfig(good); err != nil {
		t.Fatalf("valid UpdateConfig failed: %v", err)
	}
	if cfg.Model != "m2" || cfg.Language != "zh" || cfg.MaxIterations != 20 {
		t.Errorf("valid batch not applied: model=%q language=%q maxIter=%d", cfg.Model, cfg.Language, cfg.MaxIterations)
	}
	if cfg.SubAgents.Timeout != 90*time.Second {
		t.Errorf("SubAgents.Timeout = %v, want 90s", cfg.SubAgents.Timeout)
	}
	if cfg.Swarm.TeammateTimeout != 3*time.Minute {
		t.Errorf("Swarm.TeammateTimeout = %v, want 3m", cfg.Swarm.TeammateTimeout)
	}
	if ep, ok := cfg.Vendors["a"].Endpoints["main"]; !ok || ep.BaseURL != "https://b740.example.com/v1" {
		t.Errorf("baseURL not applied: %+v", cfg.Vendors["a"].Endpoints["main"])
	}
	onDisk, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"m2", "zh"} {
		if !strings.Contains(string(onDisk), want) {
			t.Errorf("saved config missing %q; file:\n%s", want, onDisk)
		}
	}

	fail := map[string]interface{}{"model": "leaky", "vendor": "ghost", "baseURL": "https://x.example.com"}
	if err := UpdateConfig(fail); err == nil {
		t.Fatal("ghost vendor must fail")
	}
	if cfg.Model != "m2" {
		t.Errorf("failed update leaked model = %q, want m2 (#740)", cfg.Model)
	}
	retry := map[string]interface{}{"model": "m3"}
	if err := UpdateConfig(retry); err != nil {
		t.Fatalf("retry after failed update: %v", err)
	}
	if cfg.Model != "m3" {
		t.Errorf("retry not applied: model=%q, want m3", cfg.Model)
	}
	onDisk, err = os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(onDisk), "leaky") {
		t.Errorf("leaked field from failed update persisted (#740); file:\n%s", onDisk)
	}
}
