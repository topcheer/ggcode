package wailskit

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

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
