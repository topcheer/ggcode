package agentruntime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/cost"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/tool"
)

// The ACP front-end resolves a selection per session (session/set_config_option
// "model"). Resolution must be a pure read: one session's model choice may not
// become the process-wide active selection that the other sessions start from.
func TestResolveSelectionDoesNotChangeTheActiveSelection(t *testing.T) {
	cfg := &config.Config{
		Vendor:   "v1",
		Endpoint: "e1",
		Model:    "m1",
		Vendors: map[string]config.VendorConfig{
			"v1": {Endpoints: map[string]config.EndpointConfig{
				"e1": {APIKey: "k1", BaseURL: "https://one.test", Protocol: "openai", SelectedModel: "s1"},
			}},
			"v2": {Endpoints: map[string]config.EndpointConfig{
				"e2": {APIKey: "k2", BaseURL: "https://two.test", Protocol: "openai", SelectedModel: "s2", Models: []string{"s2", "m-x"}},
			}},
		},
	}

	resolved, prov, err := ResolveSelection(cfg, "v2", "e2", "m-x")
	if err != nil {
		t.Fatalf("ResolveSelection: %v", err)
	}
	if resolved.VendorID != "v2" || resolved.EndpointID != "e2" || resolved.Model != "m-x" {
		t.Fatalf("resolved %s/%s/%s, want v2/e2/m-x", resolved.VendorID, resolved.EndpointID, resolved.Model)
	}
	if prov == nil {
		t.Fatal("no provider for a fully configured selection")
	}
	if cfg.Vendor != "v1" || cfg.Endpoint != "e1" || cfg.Model != "m1" {
		t.Fatalf("active selection moved to %s/%s/%s, want v1/e1/m1", cfg.Vendor, cfg.Endpoint, cfg.Model)
	}
	if sel := cfg.Vendors["v2"].Endpoints["e2"].SelectedModel; sel != "s2" {
		t.Fatalf("endpoint SelectedModel changed to %q, want s2", sel)
	}

	// An endpoint without credentials is refused, as for the active selection.
	if _, _, err := ResolveSelection(cfg, "v2", "missing", "m-x"); err == nil {
		t.Fatal("an unknown endpoint resolved without error")
	}
	if _, _, err := ResolveSelection(cfg, "nobody", "e2", "m-x"); err == nil {
		t.Fatal("an unknown vendor resolved without error")
	}
}

func TestResolveSelectionPutsTheFallbackChainBehindTheModel(t *testing.T) {
	cfg := &config.Config{
		Vendor:   "v1",
		Endpoint: "e1",
		Model:    "m1",
		Fallbacks: []config.FallbackConfig{
			{Enabled: true, Vendor: "v2", Endpoint: "e2", Model: "m2"},
		},
		Vendors: map[string]config.VendorConfig{
			"v1": {Endpoints: map[string]config.EndpointConfig{
				"e1": {APIKey: "k1", BaseURL: "https://one.test", Protocol: "openai", SelectedModel: "m1"},
			}},
			"v2": {Endpoints: map[string]config.EndpointConfig{
				"e2": {APIKey: "k2", BaseURL: "https://two.test", Protocol: "openai", SelectedModel: "m2"},
			}},
		},
	}
	_, prov, err := ResolveSelection(cfg, "v2", "e2", "m2")
	if err != nil {
		t.Fatalf("ResolveSelection: %v", err)
	}
	if _, ok := prov.(*provider.FallbackProvider); !ok {
		t.Fatalf("provider is %T, want the fallback chain the active selection gets", prov)
	}
}

func TestResolveCurrentSelectionIsTheConfiguredSelection(t *testing.T) {
	cfg := &config.Config{
		Vendor:   "v1",
		Endpoint: "e1",
		Vendors: map[string]config.VendorConfig{
			"v1": {Endpoints: map[string]config.EndpointConfig{
				"e1": {APIKey: "k1", BaseURL: "https://one.test", Protocol: "openai", SelectedModel: "picked"},
			}},
		},
	}
	resolved, _, err := ResolveCurrentSelection(cfg)
	if err != nil {
		t.Fatalf("ResolveCurrentSelection: %v", err)
	}
	// cfg.Model is empty: the endpoint's selected model applies.
	if resolved.Model != "picked" {
		t.Fatalf("resolved model %q, want the endpoint's selected model", resolved.Model)
	}
}

func TestGitStatusSummarySaysNothingOutsideARepository(t *testing.T) {
	// The head takes any non-empty status for "this is a repository": a
	// directory without version control must not produce one.
	if got := GitStatusSummary(t.TempDir()); got != "" {
		t.Fatalf("GitStatusSummary outside a repository = %q, want \"\"", got)
	}
}

func TestWithoutSessionIndexHostTurnsTheElectionOff(t *testing.T) {
	opts := coreOptions{sessionIndexHost: true}
	WithoutSessionIndexHost()(&opts)
	if opts.sessionIndexHost {
		t.Fatal("WithoutSessionIndexHost left the host election on")
	}

	t.Setenv("HOME", t.TempDir())
	wd := t.TempDir()
	cfg := config.DefaultConfig()
	core, err := BuildInteractiveRuntimeCore(cfg, wd, BuildInteractivePermissionPolicy(cfg, wd, false), WithoutSessionIndexHost())
	if err != nil {
		t.Fatalf("BuildInteractiveRuntimeCore: %v", err)
	}
	if core.Registry == nil || core.CommandManager == nil {
		t.Fatal("the option must not change what the core builds")
	}
	// Not Close(): that is the process-final path (lsp.ShutdownAll is a
	// one-shot) and must not run inside a test binary - a later run of
	// TestReleaseForRebuildStopsCoreServicesAndKeepsLSP in the same process
	// (-count=N) would otherwise find the LSP sessions shut down.
	core.ReleaseForRebuild()
}

// A prompt hint that sends the model to a tool is only written when the
// session's registry has that tool: a front-end without sub-agent tools must
// not advertise them.
func TestPromptHintsNameOnlyRegisteredTools(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	wd := t.TempDir()
	cfg := config.DefaultConfig()
	store := subagent.NewTemplateStore(wd)
	if err := store.Save(subagent.NamedAgentTemplate{Name: "scout", Description: "reads the repo", SystemPrompt: "x"}); err != nil {
		t.Fatalf("save template: %v", err)
	}

	build := func(registry *tool.Registry) string {
		t.Helper()
		return BuildInteractiveSystemPrompt(cfg, wd, permission.SupervisedMode, registry, nil, nil, nil, "", "")
	}

	bare := tool.NewRegistry()
	if got := build(bare); strings.Contains(got, "## Named Subagents") {
		t.Fatal("a registry without use_namedagent still advertises named subagents")
	}
	if got := build(bare); strings.Contains(got, "## Persistent Teams") {
		t.Fatal("a registry without team_restore still advertises persistent teams")
	}

	full := tool.NewRegistry()
	if err := full.Register(hintProbeTool{name: "use_namedagent"}); err != nil {
		t.Fatal(err)
	}
	if got := build(full); !strings.Contains(got, "## Named Subagents") || !strings.Contains(got, "scout") {
		t.Fatal("the named-subagent hint is missing where use_namedagent is registered")
	}

	// Nothing is known about the tools of a caller that passes no registry:
	// its hints stay.
	if got := build(nil); !strings.Contains(got, "## Named Subagents") {
		t.Fatal("the hint was dropped for a caller without a registry")
	}
}

type hintProbeTool struct{ name string }

func (t hintProbeTool) Name() string                { return t.name }
func (t hintProbeTool) Description() string         { return t.name }
func (t hintProbeTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (t hintProbeTool) Execute(context.Context, json.RawMessage) (tool.Result, error) {
	return tool.Result{}, nil
}

func TestUsageCostUSDNeedsAMeteredRate(t *testing.T) {
	usage := provider.TokenUsage{InputTokens: 1_000_000, OutputTokens: 200_000, CacheRead: 500_000}

	// Unknown model on a plain endpoint: nothing to add up.
	if usd, ok := UsageCostUSD("nobody", "relay", "model-x", usage); ok || usd != 0 {
		t.Fatalf("unknown model priced at %v (known=%v)", usd, ok)
	}
	// A coding plan is a subscription: per-token cost is not a thing there.
	if usd, ok := UsageCostUSD("zhipu", "glm-coding-plan", "glm-5", usage); ok || usd != 0 {
		t.Fatalf("subscription priced at %v (known=%v)", usd, ok)
	}
}

func TestModelRateCostUSDMeteredFormula(t *testing.T) {
	rate := cost.ModelRate{
		Type:           cost.PricingPerToken,
		InputPerM:      2,
		OutputPerM:     8,
		CacheReadPerM:  0.2,
		CacheWritePerM: 1,
	}
	// 1M input, 0.2M output, 0.5M cache read, 0.1M cache write.
	usd, ok := rate.CostUSD(1_000_000, 200_000, 500_000, 100_000)
	if !ok {
		t.Fatal("a metered rate was not priced")
	}
	if want := 2.0 + 1.6 + 0.1 + 0.1; usd != want {
		t.Fatalf("cost %v, want %v", usd, want)
	}
	if _, ok := (cost.ModelRate{Type: cost.PricingSubscription}).CostUSD(1, 1, 0, 0); ok {
		t.Fatal("a subscription has a per-token price")
	}
}
