package agent

import (
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

type retireFakeProvider struct{ provider.Provider }

func (*retireFakeProvider) Name() string { return "retire-fake" }

// RetireProvider keeps a replaced provider for the owner's release and nothing
// else: nil, the current provider and a duplicate are ignored.
// TakeRetiredProviders hands the kept providers over once, oldest first (F2
// #6274 note 3 - agentruntime.CloseLLMTape is the owner that releases them).
func TestRetireProviderKeepsReplacedProvidersUntilTaken(t *testing.T) {
	p1, p2, p3 := &retireFakeProvider{}, &retireFakeProvider{}, &retireFakeProvider{}
	a := NewAgent(p1, tool.NewRegistry(), "", 1)
	a.RetireProvider(nil)
	a.RetireProvider(p1) // the current provider is not superseded
	if got := a.TakeRetiredProviders(); len(got) != 0 {
		t.Fatalf("nothing is retired before a replacement, got %v", got)
	}
	a.SetProvider(p2)
	a.RetireProvider(p1)
	a.RetireProvider(p1) // a duplicate is kept once
	a.RetireProvider(p2) // current again: not superseded
	a.SetProvider(p3)
	a.RetireProvider(p2)
	got := a.TakeRetiredProviders()
	if len(got) != 2 || got[0] != p1 || got[1] != p2 {
		t.Fatalf("retired = %v, want the replaced providers oldest first [p1 p2]", got)
	}
	if again := a.TakeRetiredProviders(); len(again) != 0 {
		t.Fatalf("a second take must hand over nothing, got %v", again)
	}
	if a.Provider() != p3 {
		t.Fatalf("retiring must not touch the current provider, got %v", a.Provider())
	}
}
