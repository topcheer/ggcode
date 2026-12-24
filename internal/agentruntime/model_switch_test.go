package agentruntime

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

func TestActivateCurrentSelectionRollsBackOnResolveFailure(t *testing.T) {
	cfg := &config.Config{
		Vendor:   "v1",
		Endpoint: "e1",
		Model:    "m1",
		Vendors: map[string]config.VendorConfig{
			"v1": {Endpoints: map[string]config.EndpointConfig{
				"e1": {APIKey: "k1", BaseURL: "https://one.test", SelectedModel: "m1"},
			}},

			"v2": {Endpoints: map[string]config.EndpointConfig{
				"e2": {BaseURL: "https://two.test", SelectedModel: "m2"},
			}},
		},
	}
	if _, _, err := ActivateCurrentSelection(cfg, "v2", "e2", ""); err == nil {
		t.Fatal("switch to keyless endpoint must fail")
	}
	if cfg.Vendor != "v1" || cfg.Endpoint != "e1" || cfg.Model != "m1" {
		t.Fatalf("selection not rolled back: vendor=%q endpoint=%q model=%q, want v1/e1/m1",
			cfg.Vendor, cfg.Endpoint, cfg.Model)
	}
	if sel := cfg.Vendors["v2"].Endpoints["e2"].SelectedModel; sel != "m2" {
		t.Fatalf("endpoint SelectedModel must be restored to its pre-switch value: %q, want m2", sel)
	}
}

type fakeApplyProvider struct {
	provider.Provider
}

func (f *fakeApplyProvider) Name() string { return "fake-apply" }
func (f *fakeApplyProvider) Chat(_ context.Context, _ []provider.Message, _ []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return &provider.ChatResponse{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("ok")}}}, nil
}

func TestApplyProviderToAgentGatesMemoryTool(t *testing.T) {
	prov := &fakeApplyProvider{}
	base := config.ResolvedEndpoint{Protocol: "anthropic", Model: "m1"}

	cases := []struct {
		name     string
		protocol string
		memTool  bool
		wantOn   bool
	}{
		{"anthropic + memory_tool", "anthropic", true, true},
		{"anthropic without memory_tool", "anthropic", false, false},
		{"openai with memory_tool flag set", "openai", true, false},
		{"openai without memory_tool", "openai", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := agent.NewAgent(prov, tool.NewRegistry(), "", 10)
			r := base
			r.Protocol = tc.protocol
			r.MemoryTool = tc.memTool
			ApplyProviderToAgent(a, prov, &r)
			if got := a.MemoryToolEnabled(); got != tc.wantOn {
				t.Fatalf("MemoryToolEnabled()=%v, want %v (protocol=%q memory_tool=%v)",
					got, tc.wantOn, tc.protocol, tc.memTool)
			}
		})
	}
}

func TestResolveCurrentSelectionWrapsPureFallbacksArray(t *testing.T) {
	cfg := &config.Config{
		Vendor:   "v1",
		Endpoint: "e1",
		Model:    "m1",

		Fallbacks: []config.FallbackConfig{
			{Enabled: true, Vendor: "v2", Endpoint: "e2", Model: "m2"},
		},
		Vendors: map[string]config.VendorConfig{
			"v1": {Endpoints: map[string]config.EndpointConfig{
				"e1": {APIKey: "k1", BaseURL: "https://one.test", Protocol: "openai", Models: []string{"m1"}},
			}},
			"v2": {Endpoints: map[string]config.EndpointConfig{
				"e2": {APIKey: "k2", BaseURL: "https://two.test", Protocol: "openai", SelectedModel: "m2", Models: []string{"m2"}},
			}},
		},
	}
	_, prov, err := ResolveCurrentSelection(cfg)
	if err != nil {
		t.Fatalf("resolve failed: %v", err)
	}
	if _, ok := prov.(*provider.FallbackProvider); !ok {
		t.Fatalf("pure-fallbacks-array config must yield a FallbackProvider wrapper, got %T", prov)
	}
}

func TestApplyProviderToAgentWrapsLLMTapeFromEnv(t *testing.T) {
	base := config.ResolvedEndpoint{Protocol: "anthropic", Model: "m1"}

	t.Run("unset env passes through", func(t *testing.T) {
		prov := &fakeApplyProvider{}
		a := agent.NewAgent(prov, tool.NewRegistry(), "", 10)
		ApplyProviderToAgent(a, prov, &base)
		if _, ok := a.Provider().(*provider.TapeProvider); ok {
			t.Fatal("unset GGCODE_LLM_TAPE must not wrap the provider")
		}
	})

	t.Run("record env wraps", func(t *testing.T) {
		t.Setenv("GGCODE_LLM_TAPE", "record:"+filepath.Join(t.TempDir(), "t.jsonl"))
		prov := &fakeApplyProvider{}
		a := agent.NewAgent(prov, tool.NewRegistry(), "", 10)
		ApplyProviderToAgent(a, prov, &base)
		tp, ok := a.Provider().(*provider.TapeProvider)
		if !ok {
			t.Fatalf("record mode must wrap the provider, got %T", a.Provider())
		}
		if tp.Name() != prov.Name() {
			t.Fatalf("wrapper must forward Name(): %q != %q", tp.Name(), prov.Name())
		}
		// Release the record file before t.TempDir's cleanup: Windows cannot
		// unlink a file an open handle still names (the rig's 3/3 failure of
		// this subtest - D9-4).
		t.Cleanup(func() { _ = tp.Close() })
	})
}

// CloseLLMTape releases the record handle the env feature wrapped around the
// agent's provider (the #6260 follow-up: TapeProvider.Close existed but no
// owner called it). Proof is platform-independent: TapeProvider.Closed.
// Mutation: the Close call dropped -> "CloseLLMTape must release the record
// handle" RED.
func TestCloseLLMTapeReleasesTheRecordHandle(t *testing.T) {
	base := config.ResolvedEndpoint{Protocol: "anthropic", Model: "m1"}
	t.Setenv("GGCODE_LLM_TAPE", "record:"+filepath.Join(t.TempDir(), "t.jsonl"))
	prov := &fakeApplyProvider{}
	a := agent.NewAgent(prov, tool.NewRegistry(), "", 10)
	ApplyProviderToAgent(a, prov, &base)
	tp, ok := a.Provider().(*provider.TapeProvider)
	if !ok {
		t.Fatalf("record mode must wrap the provider, got %T", a.Provider())
	}
	if tp.Closed() {
		t.Fatal("precondition: the record handle is open before the release")
	}
	CloseLLMTape(a)
	if !tp.Closed() {
		t.Fatal("CloseLLMTape must release the record handle")
	}
	CloseLLMTape(a) // idempotent
	CloseLLMTape(nil)
	// The fault layer sits outside the tape: looked through.
	t.Setenv("GGCODE_LLM_FAULT", "crash@1")
	b := agent.NewAgent(prov, tool.NewRegistry(), "", 10)
	ApplyProviderToAgent(b, prov, &base)
	fp, ok := b.Provider().(*provider.FaultProvider)
	if !ok {
		t.Fatalf("GGCODE_LLM_FAULT must wrap the provider, got %T", b.Provider())
	}
	inner, ok := fp.InnerProvider().(*provider.TapeProvider)
	if !ok || inner.Closed() {
		t.Fatalf("the tape inside the fault layer must hold the record handle open, got %T", fp.InnerProvider())
	}
	CloseLLMTape(b)
	if !inner.Closed() {
		t.Fatal("CloseLLMTape must look through the fault layer")
	}
	// Without the feature nothing is wrapped: a no-op, no panic - also for an
	// agent without a provider.
	t.Setenv("GGCODE_LLM_TAPE", "")
	t.Setenv("GGCODE_LLM_FAULT", "")
	c := agent.NewAgent(prov, tool.NewRegistry(), "", 10)
	ApplyProviderToAgent(c, prov, &base)
	CloseLLMTape(c)
	CloseLLMTape(agent.NewAgent(nil, nil, "", 0))
}

func TestApplyProviderToAgentWrapsLLMFaultFromEnv(t *testing.T) {
	base := config.ResolvedEndpoint{Protocol: "anthropic", Model: "m1"}

	t.Run("unset env passes through", func(t *testing.T) {
		prov := &fakeApplyProvider{}
		a := agent.NewAgent(prov, tool.NewRegistry(), "", 10)
		ApplyProviderToAgent(a, prov, &base)
		if _, ok := a.Provider().(*provider.FaultProvider); ok {
			t.Fatal("unset GGCODE_LLM_FAULT must not wrap the provider")
		}
	})

	t.Run("fault env wraps outermost around tape", func(t *testing.T) {
		t.Setenv("GGCODE_LLM_TAPE", "record:"+filepath.Join(t.TempDir(), "t.jsonl"))
		t.Setenv("GGCODE_LLM_FAULT", "crash@1")
		prov := &fakeApplyProvider{}
		a := agent.NewAgent(prov, tool.NewRegistry(), "", 10)
		ApplyProviderToAgent(a, prov, &base)
		fp, ok := a.Provider().(*provider.FaultProvider)
		if !ok {
			t.Fatalf("GGCODE_LLM_FAULT must wrap the provider, got %T", a.Provider())
		}
		if _, ok := fp.InnerProvider().(*provider.TapeProvider); !ok {
			t.Fatalf("fault layer must sit OUTSIDE the tape layer, inner is %T", fp.InnerProvider())
		}
		if fp.Name() != prov.Name() {
			t.Fatalf("wrapper must forward Name(): %q != %q", fp.Name(), prov.Name())
		}
		// The tape layer inside the fault layer holds the record file open
		// (D9-4): release it before t.TempDir's cleanup on Windows.
		t.Cleanup(func() {
			if tape, ok := fp.InnerProvider().(*provider.TapeProvider); ok {
				_ = tape.Close()
			}
		})
	})

	t.Run("hot switch does not double-wrap", func(t *testing.T) {
		t.Setenv("GGCODE_LLM_FAULT", "crash@1")
		prov := &fakeApplyProvider{}
		a := agent.NewAgent(prov, tool.NewRegistry(), "", 10)
		ApplyProviderToAgent(a, prov, &base)
		wrapped := a.Provider()

		ApplyProviderToAgent(a, wrapped, &base)
		fp, ok := a.Provider().(*provider.FaultProvider)
		if !ok {
			t.Fatalf("still a FaultProvider after re-apply, got %T", a.Provider())
		}
		if _, innerFault := fp.InnerProvider().(*provider.FaultProvider); innerFault {
			t.Fatal("re-apply must not stack a second FaultProvider layer")
		}
	})
}
