package agentruntime

import (
	"context"
	"errors"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/tool"
)

// wiringStubProvider satisfies provider.Provider for a constructor that only
// stores it; NewSubAgentManager never calls it.
type wiringStubProvider struct{}

func (wiringStubProvider) Name() string { return "wiring-stub" }
func (wiringStubProvider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return nil, errors.New("wiringStubProvider: Chat is not called at construction")
}
func (wiringStubProvider) ChatStream(context.Context, []provider.Message, []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	return nil, errors.New("wiringStubProvider: ChatStream is not called at construction")
}
func (wiringStubProvider) CountTokens(context.Context, []provider.Message) (int, error) {
	return 0, nil
}

// TestNewSubAgentManagerWiresScreenAgentUsage: the bounded GUI planner loop
// this constructor registers forwards its nested model calls to the session
// usage sink through OnUsage, the same callback spawn_agent / skill /
// use_named_agent forward through (the ACP and desktop paths pass their
// recordDelegatedUsage sink here). A registration that drops the callback is
// invisible to every other test - the tool runs fine, only /cost undercounts
// - so it is pinned: the registered tool and its Clone carry the sink, and a
// nil sink (a caller without usage accounting) registers a nil callback.
func TestNewSubAgentManagerWiresScreenAgentUsage(t *testing.T) {
	var got []provider.TokenUsage
	onUsage := func(u provider.TokenUsage) { got = append(got, u) }
	factory := func(provider.Provider, interface{}, string, int) subagent.AgentRunner { return nil }

	registry := tool.NewRegistry()
	NewSubAgentManager(config.SubAgentConfig{}, registry, wiringStubProvider{}, nil, nil, t.TempDir(), onUsage, nil, factory, nil)
	raw, ok := registry.Get("screen_agent")
	if !ok {
		t.Fatal("screen_agent is not registered")
	}
	sa, ok := raw.(tool.ScreenAgentTool)
	if !ok {
		t.Fatalf("screen_agent registered as %T, want tool.ScreenAgentTool", raw)
	}
	if sa.OnUsage == nil {
		t.Fatal("screen_agent registered without OnUsage: its nested planner / verifier / fast-model usage never reaches the sink")
	}
	sa.OnUsage(provider.TokenUsage{InputTokens: 5, OutputTokens: 1})
	clone, ok := sa.Clone().(*tool.ScreenAgentTool)
	if !ok {
		t.Fatalf("Clone returned %T, want *tool.ScreenAgentTool", sa.Clone())
	}
	if clone.OnUsage == nil {
		t.Fatal("Clone dropped OnUsage: a scoped registry hands out clones, and their inner calls would be uncounted")
	}
	clone.OnUsage(provider.TokenUsage{InputTokens: 7})
	if len(got) != 2 || got[0].InputTokens != 5 || got[1].InputTokens != 7 {
		t.Errorf("sink received %+v, want input 5 then 7", got)
	}

	plain := tool.NewRegistry()
	NewSubAgentManager(config.SubAgentConfig{}, plain, wiringStubProvider{}, nil, nil, t.TempDir(), nil, nil, factory, nil)
	raw, ok = plain.Get("screen_agent")
	if !ok {
		t.Fatal("screen_agent is not registered without a usage sink")
	}
	if sa, ok := raw.(tool.ScreenAgentTool); !ok || sa.OnUsage != nil {
		t.Errorf("a nil onUsage must register a nil OnUsage (nothing to call), got %+v", raw)
	}
}
