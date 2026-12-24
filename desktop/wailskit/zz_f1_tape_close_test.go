package wailskit

import (
	"path/filepath"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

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
