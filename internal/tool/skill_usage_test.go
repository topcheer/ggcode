package tool

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
)

// usageAwareSkillRunner is a forked skill child that reports its one model
// call's usage through the handler subagent.Run installs on it - exactly what
// the real child agent does from its conversation loop (agent.emitUsage -> the
// installed handler). It satisfies the runner's usageHandlerSetter shape, so
// the test drives the production path end to end: SkillTool.Execute ->
// subagent.Run -> SetUsageHandler -> RunnerConfig.OnUsage (which the manager
// wraps to count first, then forwards to the tool's sink).
type usageAwareSkillRunner struct {
	usage   provider.TokenUsage
	handler func(provider.TokenUsage)
}

func (r *usageAwareSkillRunner) SetUsageHandler(fn func(provider.TokenUsage)) { r.handler = fn }

func (r *usageAwareSkillRunner) RunStream(_ context.Context, _ string, onEvent func(provider.StreamEvent), _ ...string) error {
	if r.handler == nil {
		return errors.New("subagent.Run installed no usage handler on the forked skill")
	}
	r.handler(r.usage)
	onEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "forked result"})
	onEvent(provider.StreamEvent{Type: provider.StreamEventDone})
	return nil
}

// newUsageAwareSkillTool is the TestSkillToolExecuteForkedSkill shape (a fork
// skill, an empty registry, a stub child) with the child reporting usage.
func newUsageAwareSkillTool(onUsage func(provider.TokenUsage), usage provider.TokenUsage) SkillTool {
	registry := NewRegistry()
	return SkillTool{
		Skills: stubSkillLookup{
			"deploy": {
				Name:        "deploy",
				Template:    "Deploy with $ARGS",
				Context:     "fork",
				Description: "Deploy the app",
				Enabled:     true,
			},
		},
		Provider: fakeProvider{},
		Tools:    registry,
		OnUsage:  onUsage,
		AgentFactory: func(provider.Provider, interface{}, string, int) subagent.AgentRunner {
			return &usageAwareSkillRunner{usage: usage}
		},
	}
}

// TestSkillToolExecuteForwardsNestedUsage pins the forwarding through the
// tool's real Execute: the forked skill child's model usage reaches OnUsage
// once, with every field. The TUI attaches that sink in
// cmd/ggcode's rebindOpenTUIChildFactories (#6300 finding 1: root.go declared
// a handler it never assigned, so every skill fork was free in /cost), and
// subagent.Run installs the tool's OnUsage on the child (SetUsageHandler
// replaces, never chains), so this forward is the only exit a skill fork's
// tokens have to the ledger; dropping OnUsage from the RunnerConfig must turn
// this RED.
func TestSkillToolExecuteForwardsNestedUsage(t *testing.T) {
	usage := provider.TokenUsage{InputTokens: 17, OutputTokens: 6, CacheRead: 2, CacheWrite: 1, PromptTokensTotal: 19}
	col := &syncUsageCollector{}
	tl := newUsageAwareSkillTool(col.cb, usage)

	res, err := tl.Execute(context.Background(), json.RawMessage(`{"skill":"deploy","args":"prod"}`))
	if err != nil {
		t.Fatalf("Execute error = %v", err)
	}
	if res.IsError || res.Content != "forked result" {
		t.Fatalf("unexpected result %+v", res)
	}

	// One skill run, one model call: one report, every field, exactly once.
	want := []provider.TokenUsage{usage}
	if got := col.snapshot(); !reflect.DeepEqual(got, want) {
		t.Errorf("sink got %v, want %v (the 5-field usage, once per skill run)", got, want)
	}
}

// TestSkillToolExecuteNilUsageSink: a front-end without a usage ledger (pipe,
// daemon) registers a nil OnUsage; the fork still runs to its result and
// never dereferences the nil sink (the manager's counter wrapper is what
// subagent.Run installs in that case).
func TestSkillToolExecuteNilUsageSink(t *testing.T) {
	tl := newUsageAwareSkillTool(nil, provider.TokenUsage{InputTokens: 17, OutputTokens: 6})
	res, err := tl.Execute(context.Background(), json.RawMessage(`{"skill":"deploy","args":"prod"}`))
	if err != nil || res.IsError || res.Content != "forked result" {
		t.Fatalf("nil sink: err=%v result=%+v", err, res)
	}
}
