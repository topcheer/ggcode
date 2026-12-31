// sampling_isolation regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agentruntime

import (
	"context"
	"testing"

	"github.com/topcheer/ggcode/internal/mcp"
	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from zz_sampling_isolation_test.go ----

// clonableSamplingProvider is a provider the sampling handler can copy: it
// remembers whether the shared instance was touched and what the copy saw.
type clonableSamplingProvider struct {
	fakeSamplingProvider
	override   *provider.SamplingOverride
	seenAtChat *provider.SamplingOverride
	setCalls   int
	lastClone  *clonableSamplingProvider
}

func (f *clonableSamplingProvider) SetSamplingOverride(o *provider.SamplingOverride) {
	f.override = o
	f.setCalls++
}
func (f *clonableSamplingProvider) SamplingOverride() *provider.SamplingOverride {
	return f.override
}
func (f *clonableSamplingProvider) ModelName() string { return "m" }
func (f *clonableSamplingProvider) CloneWithModel(string) provider.Provider {
	c := &clonableSamplingProvider{fakeSamplingProvider: f.fakeSamplingProvider}
	f.lastClone = c
	return c
}
func (f *clonableSamplingProvider) Chat(ctx context.Context, msgs []provider.Message, tools []provider.ToolDefinition) (*provider.ChatResponse, error) {
	f.seenAtChat = f.override
	resp := f.chat
	return &resp, nil
}

// MCP sampling/createMessage carries the server's max_tokens/stop/temperature.
// The handler stores them as provider state; on the shared provider instance
// (sub-agents and teammates call through the same object) any request built
// during the sampling call went out with those parameters.
func TestMCPSamplingOverrideStaysOnTheCallCopy(t *testing.T) {
	shared := &clonableSamplingProvider{fakeSamplingProvider: fakeSamplingProvider{chat: textResp("ok", 3, "end_turn")}}
	if _, err := mcpSamplingHandlerWith(context.Background(), samplingParams(64), shared); err != nil {
		t.Fatal(err)
	}
	if shared.override != nil || shared.setCalls != 0 {
		t.Fatalf("shared provider was mutated: override=%+v setCalls=%d", shared.override, shared.setCalls)
	}
	copy := shared.lastClone
	if copy == nil {
		t.Fatal("sampling did not use a per-call provider copy")
	}
	if copy.seenAtChat == nil || copy.seenAtChat.MaxTokens != mcp.EffectiveMaxTokens(64) {
		t.Fatalf("per-call copy did not see the sampling override: %+v", copy.seenAtChat)
	}
}
