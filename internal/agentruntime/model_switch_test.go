package agentruntime

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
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

// A record tape an earlier apply wrapped is superseded by a later one but must
// not outlive the agent's teardown (F2 #6274 note 3): ApplyProviderToAgent
// wraps a fresh tape on every apply in record mode, and the superseded one
// stayed open until process exit (the #6274 review's probe). It is not closed
// at the switch - a sub-agent spawned before the switch still records on the
// provider it was started with (internal/tool/spawn_agent.go captures the
// parent's provider at spawn) - so the agent retires it, and CloseLLMTape
// releases it with the current tape (its contract: the sub-agents are
// cancelled first). Proof is TapeProvider.Closed. Mutation: the retire in
// ApplyProviderToAgent, or the retired loop in CloseLLMTape, dropped ->
// "CloseLLMTape must release the superseded tape too" RED.
func TestCloseLLMTapeReleasesSupersededRecordHandles(t *testing.T) {
	base := config.ResolvedEndpoint{Protocol: "anthropic", Model: "m1"}
	t.Setenv("GGCODE_LLM_TAPE", "record:"+filepath.Join(t.TempDir(), "t.jsonl"))
	openHandles := func(tapes ...*provider.TapeProvider) int {
		n := 0
		for _, tp := range tapes {
			if !tp.Closed() {
				n++
			}
		}
		return n
	}

	t.Run("bare tapes", func(t *testing.T) {
		prov := &fakeApplyProvider{}
		a := agent.NewAgent(prov, tool.NewRegistry(), "", 10)
		ApplyProviderToAgent(a, prov, &base)
		first, ok := a.Provider().(*provider.TapeProvider)
		if !ok {
			t.Fatalf("record mode must wrap the provider, got %T", a.Provider())
		}
		// A second apply in record mode wraps a fresh tape around a fresh
		// chain; the first is superseded.
		ApplyProviderToAgent(a, prov, &base)
		second, ok := a.Provider().(*provider.TapeProvider)
		if !ok || second == first {
			t.Fatalf("the second apply must wrap a fresh tape, got %T", a.Provider())
		}
		// Re-applying the agent's current provider retires nothing of its own.
		ApplyProviderToAgent(a, a.Provider(), &base)
		if openHandles(first, second) != 2 {
			t.Fatal("precondition: both record handles are open while the agent runs")
		}
		CloseLLMTape(a)
		if n := openHandles(first, second); n != 0 {
			t.Fatalf("CloseLLMTape must release the superseded tape too: %d handle(s) still open", n)
		}
		CloseLLMTape(a) // idempotent
	})

	t.Run("under the fault layer", func(t *testing.T) {
		t.Setenv("GGCODE_LLM_FAULT", "crash@1")
		prov := &fakeApplyProvider{}
		b := agent.NewAgent(prov, tool.NewRegistry(), "", 10)
		ApplyProviderToAgent(b, prov, &base)
		first := llmTapeOf(b.Provider())
		ApplyProviderToAgent(b, prov, &base)
		second := llmTapeOf(b.Provider())
		if first == nil || second == nil || first == second {
			t.Fatalf("precondition: two distinct tapes under the fault layer, got %v / %v", first, second)
		}
		CloseLLMTape(b)
		if n := openHandles(first, second); n != 0 {
			t.Fatalf("the fault-wrapped superseded tape must be released too: %d handle(s) still open", n)
		}
	})
}

// Concurrent ApplyProviderToAgent calls on one agent must still retire every
// superseded tape (F3 #6280 note 4). The read-SetProvider-retire hand-over was
// three steps two applies could interleave: both read the same current
// provider, both set their own, and the provider the first one set was then
// superseded by the second without anyone having read it as "current" - never
// retired, its record handle open for the life of the process. The hand-over
// lock makes every apply read what the previous one set. Proof is
// TapeProvider.Closed after CloseLLMTape: every tape but the current one is
// retired, so every handle must be released. Each worker wraps the tape itself
// (what ApplyProviderToAgent would wrap around the inner provider) so it can
// report the handle it owns. Mutation: the hand-over lock dropped -> a round
// leaves a tape neither current nor retired -> "handle(s) still open" RED -
// intermittent by nature, which is why the test runs rounds behind a start
// barrier (the observed rate is in the commit body).
func TestConcurrentApplyProviderToAgentRetiresEverySupersededTape(t *testing.T) {
	t.Setenv("GGCODE_LLM_TAPE", "record:"+filepath.Join(t.TempDir(), "t.jsonl"))
	t.Setenv("GGCODE_LLM_FAULT", "")
	base := config.ResolvedEndpoint{Protocol: "anthropic", Model: "m1"}
	const rounds, workers = 25, 16
	for round := 0; round < rounds; round++ {
		prov := &fakeApplyProvider{}
		a := agent.NewAgent(prov, tool.NewRegistry(), "", 10)
		ApplyProviderToAgent(a, prov, &base)
		initial, ok := a.Provider().(*provider.TapeProvider)
		if !ok {
			t.Fatalf("record mode must wrap the provider, got %T", a.Provider())
		}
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
		start := make(chan struct{})
		var wg sync.WaitGroup
		for _, wrapped := range applied {
			wg.Add(1)
			go func(p provider.Provider) {
				defer wg.Done()
				<-start
				ApplyProviderToAgent(a, p, &base)
			}(wrapped)
		}
		close(start)
		wg.Wait()
		CloseLLMTape(a)
		open := 0
		for _, tp := range append([]*provider.TapeProvider{initial}, tapes...) {
			if !tp.Closed() {
				open++
			}
		}
		if open != 0 {
			t.Fatalf("round %d: %d of %d record handles still open after CloseLLMTape: a superseded tape was neither current nor retired", round, open, workers+1)
		}
	}
}

// coreCloseHelperEnv turns the test binary into the child of
// TestInteractiveCoreCloseReleasesTheLLMTape (the os.Args[0] helper-process
// pattern of TestHelperFakeMCPServerProcess): Close ends with lsp.ShutdownAll,
// a process-wide one-shot that must not run inside this test binary
// (interactive_core_release_test.go), so the real Close runs in a child.
const coreCloseHelperEnv = "GGCODE_TEST_CORE_CLOSE_HELPER"

// The CLI front-ends' process-final InteractiveRuntimeCore.Close releases the
// agent's record tapes (F3 #6280 note 5). Until this the only owner that
// released them was the desktop bridge; the pipe, TUI, daemon and ACP defer
// core.Close and never called CloseLLMTape, so in record mode the retired list
// grew by one provider with an open handle per switch for the life of the
// process. The core remembers the agent SetConfigAgent bound; Close releases
// the current tape and the retired one(s) after ReleaseForRebuild stopped the
// MCP manager (the core's own consumer of the provider). Proof is
// TapeProvider.Closed for both the retired and the current tape. Mutation: the
// releaseConfigAgentLLMTape call dropped from Close -> the child fails "Close
// must release the agent's record tapes: 2 of 2 handle(s) still open" ->
// RED here.
func TestInteractiveCoreCloseReleasesTheLLMTape(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperInteractiveCoreCloseLLMTape$", "-test.v")
	cmd.Env = append(os.Environ(), coreCloseHelperEnv+"=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("helper process running core.Close: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "--- PASS: TestHelperInteractiveCoreCloseLLMTape") {
		t.Fatalf("the helper did not run the close (skipped or not selected):\n%s", out)
	}
	// The same release with nothing to release: a core without an agent, and
	// one bound to an agent without a tape, close as before (the tape-less
	// half runs in-process: no LSP session is touched before ShutdownAll).
	t.Setenv("GGCODE_LLM_TAPE", "")
	t.Setenv("GGCODE_LLM_FAULT", "")
	(&InteractiveRuntimeCore{}).releaseConfigAgentLLMTape()
	plain := agent.NewAgent(&fakeApplyProvider{}, tool.NewRegistry(), "", 10)
	core := &InteractiveRuntimeCore{}
	core.SetConfigAgent(plain)
	core.releaseConfigAgentLLMTape()
	core.SetConfigAgent(nil)
	core.releaseConfigAgentLLMTape()
}

// TestHelperInteractiveCoreCloseLLMTape is the child half: it runs the real
// Close on a core bound to an agent with one retired and one current record
// tape, and fails unless both handles are released. A no-op without
// coreCloseHelperEnv, so a plain package run skips it.
func TestHelperInteractiveCoreCloseLLMTape(t *testing.T) {
	if os.Getenv(coreCloseHelperEnv) == "" {
		t.Skip("helper process: runs only as the child of TestInteractiveCoreCloseReleasesTheLLMTape")
	}
	t.Setenv("GGCODE_LLM_FAULT", "")
	t.Setenv("GGCODE_LLM_TAPE", "record:"+filepath.Join(t.TempDir(), "t.jsonl"))
	prov := &fakeApplyProvider{}
	ag := agent.NewAgent(prov, tool.NewRegistry(), "", 10)
	base := config.ResolvedEndpoint{Protocol: "anthropic", Model: "m1"}
	ApplyProviderToAgent(ag, prov, &base)
	retired, ok := ag.Provider().(*provider.TapeProvider)
	if !ok {
		t.Fatalf("record mode must wrap the provider, got %T", ag.Provider())
	}
	ApplyProviderToAgent(ag, prov, &base) // supersedes the first tape: retired on the agent
	current, ok := ag.Provider().(*provider.TapeProvider)
	if !ok || current == retired {
		t.Fatalf("the second apply must wrap a fresh tape, got %T", ag.Provider())
	}
	if retired.Closed() || current.Closed() {
		t.Fatal("precondition: both record handles are open before the core closes")
	}
	core := &InteractiveRuntimeCore{}
	core.SetConfigAgent(ag)
	core.Close()
	if open := 2 - closedHandles(retired, current); open != 0 {
		t.Fatalf("Close must release the agent's record tapes: %d of 2 handle(s) still open (retired closed=%v, current closed=%v)", open, retired.Closed(), current.Closed())
	}
	core.Close() // idempotent: a second close is a no-op on closed tapes
}

func closedHandles(tapes ...*provider.TapeProvider) int {
	n := 0
	for _, tp := range tapes {
		if tp.Closed() {
			n++
		}
	}
	return n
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
