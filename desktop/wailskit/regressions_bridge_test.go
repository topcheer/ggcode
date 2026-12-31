// bridge regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package wailskit

import (
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_f1_tape_close_test.go ----

// tapeFakeProvider is the inner provider the env feature wraps (the
// agentruntime test's fake): never called, only typed.
type tapeFakeProvider struct {
	provider.Provider
}

func (f *tapeFakeProvider) Name() string { return "fake-tape" }

// ChatBridge.Close releases the LLM tape's record handle (F1, the #6260
// follow-up). The bridge is the desktop's owner of the agent that
// ApplyProviderToAgent wrapped a GGCODE_LLM_TAPE=record tape around, and no
// owner called TapeProvider.Close, so the record file stayed open - locked on
// Windows - for the life of the process. The proof is platform-independent
// (TapeProvider.Closed: an open file can be unlinked on POSIX anyway, so
// os.Remove would show nothing there). Mutation: the CloseLLMTape call dropped
// from Close -> "Close must release the record handle" RED.
func TestChatBridgeCloseReleasesTheLLMTape(t *testing.T) {
	t.Setenv("GGCODE_LLM_TAPE", "record:"+filepath.Join(t.TempDir(), "t.jsonl"))
	t.Setenv("GGCODE_LLM_FAULT", "")
	t.Setenv("HOME", t.TempDir())
	prov := &tapeFakeProvider{}
	ag := agent.NewAgent(prov, tool.NewRegistry(), "", 10)
	agentruntime.ApplyProviderToAgent(ag, prov, &config.ResolvedEndpoint{Protocol: "anthropic", Model: "m1"})
	tp, ok := ag.Provider().(*provider.TapeProvider)
	if !ok {
		t.Fatalf("record mode must wrap the provider, got %T", ag.Provider())
	}
	if tp.Closed() {
		t.Fatal("precondition: the record handle is open before the bridge closes")
	}
	b := &ChatBridge{agent: ag}
	b.Close()
	if !tp.Closed() {
		t.Fatal("Close must release the record handle")
	}
	// A bridge without the feature (no tape around the provider) closes as
	// before, and so does one with no agent at all.
	t.Setenv("GGCODE_LLM_TAPE", "")
	plain := agent.NewAgent(prov, tool.NewRegistry(), "", 10)
	agentruntime.ApplyProviderToAgent(plain, prov, &config.ResolvedEndpoint{Protocol: "anthropic", Model: "m1"})
	(&ChatBridge{agent: plain}).Close()
	(&ChatBridge{}).Close()
}

// ---- from zz_issue1182_test.go ----

func TestEmitDoesNotHoldBridgeMutexDuringTunnelPush(t *testing.T) {
	release := make(chan struct{})
	b := &ChatBridge{}
	b.tunnelPush = func(_ provider.StreamEvent) {
		<-release
	}

	done := make(chan struct{})
	go func() {
		b.emit(provider.StreamEvent{Type: provider.StreamEventToolCallChunk})
		close(done)
	}()

	acquired := make(chan struct{})
	go func() {
		b.mu.Lock()
		b.mu.Unlock()
		close(acquired)
	}()
	select {
	case <-acquired:

	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("b.mu not acquirable while tunnel push blocked: emit still holds the lock (#1182 AB-BA)")
	}

	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("emit did not complete after push released")
	}
}

func TestEmitTunnelPushFallsBackToHost(t *testing.T) {
	b := &ChatBridge{}
	done := make(chan struct{})
	go func() {
		b.emit(provider.StreamEvent{Type: provider.StreamEventToolCallChunk})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("emit blocked on host tunnel push")
	}
}

// ---- from zz_mcp_bridge_race_test.go ----

// TestActiveChatBridgeRaceRepro pins the active-bridge lock: SetChatBridge races
// the MCP reconnect/reauth entry points, which read the bridge through
// GetChatBridge. Neither the nil bridge nor a bridge without an mcpManager can
// reconnect anything, so every call must report false; the race detector is
// the other half of the assertion.
func TestActiveChatBridgeRaceRepro(t *testing.T) {
	var wg sync.WaitGroup
	var reconnected, reauthed atomic.Int64

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 3000; i++ {
			SetChatBridge(&ChatBridge{})
			SetChatBridge(nil)
		}
	}()

	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 3000; j++ {
				if ReconnectMCPServer("x") {
					reconnected.Add(1)
				}
				if ForceReauthMCPServer("x") {
					reauthed.Add(1)
				}
			}
		}()
	}

	wg.Wait()
	SetChatBridge(nil)

	if n := reconnected.Load(); n != 0 {
		t.Errorf("ReconnectMCPServer reported success %d time(s) against a nil/managerless bridge", n)
	}
	if n := reauthed.Load(); n != 0 {
		t.Errorf("ForceReauthMCPServer reported success %d time(s) against a nil/managerless bridge", n)
	}
}
