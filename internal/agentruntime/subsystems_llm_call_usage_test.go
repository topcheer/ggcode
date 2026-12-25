package agentruntime

import (
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/tool"
)

// TestNewSubAgentManagerWiresLLMCallUsage: the single-shot llm_call tool this
// constructor registers calls the provider directly - the agent loop's usage
// accounting never sees those calls - so OnUsage is the only path a
// translate / polish / SVG round's tokens take to the session sink (the ACP
// rt.onUsage and desktop recordDelegatedUsage sinks arrive here as onUsage;
// #6292 review note f). A registration that drops the callback is invisible
// to every other test - the tool runs fine, only /cost undercounts - so it is
// pinned: the registered tool and the scoped-registry Clone carry the sink,
// and a nil sink registers a nil callback.
func TestNewSubAgentManagerWiresLLMCallUsage(t *testing.T) {
	var got []provider.TokenUsage
	onUsage := func(u provider.TokenUsage) { got = append(got, u) }
	factory := func(provider.Provider, interface{}, string, int) subagent.AgentRunner { return nil }

	registry := tool.NewRegistry()
	NewSubAgentManager(config.SubAgentConfig{}, registry, wiringStubProvider{}, nil, nil, t.TempDir(), onUsage, nil, factory, nil)
	raw, ok := registry.Get("llm_call")
	if !ok {
		t.Fatal("llm_call is not registered")
	}
	lt, ok := raw.(tool.LLMCallTool)
	if !ok {
		t.Fatalf("llm_call registered as %T, want tool.LLMCallTool", raw)
	}
	if lt.OnUsage == nil {
		t.Fatal("llm_call registered without OnUsage: its direct provider calls never reach the sink")
	}
	lt.OnUsage(provider.TokenUsage{InputTokens: 5, OutputTokens: 1})

	// LLMCallTool is a value type (no Clone method of its own): the scoped
	// registries sub-agents and worktrees run with come from Registry.Clone,
	// which must hand the sink on with the value.
	cloned, ok := registry.Clone().Get("llm_call")
	if !ok {
		t.Fatal("llm_call missing from the cloned registry")
	}
	clt, ok := cloned.(tool.LLMCallTool)
	if !ok || clt.OnUsage == nil {
		t.Fatalf("Registry.Clone dropped llm_call's OnUsage (registered as %T): a nested llm_call would be uncounted", cloned)
	}
	clt.OnUsage(provider.TokenUsage{InputTokens: 7})
	if len(got) != 2 || got[0].InputTokens != 5 || got[1].InputTokens != 7 {
		t.Errorf("sink received %+v, want input 5 then 7", got)
	}

	plain := tool.NewRegistry()
	NewSubAgentManager(config.SubAgentConfig{}, plain, wiringStubProvider{}, nil, nil, t.TempDir(), nil, nil, factory, nil)
	raw, ok = plain.Get("llm_call")
	if !ok {
		t.Fatal("llm_call is not registered without a usage sink")
	}
	if lt, ok := raw.(tool.LLMCallTool); !ok || lt.OnUsage != nil {
		t.Errorf("a nil onUsage must register a nil OnUsage (nothing to call), got %+v", raw)
	}
}
