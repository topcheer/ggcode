package tool

import (
	"context"
	"fmt"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
)

type fakeNamedAgentProvider struct{}

func (fakeNamedAgentProvider) Name() string { return "fake" }
func (fakeNamedAgentProvider) Chat(ctx context.Context, msgs []provider.Message, tools []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return nil, fmt.Errorf("not implemented")
}
func (fakeNamedAgentProvider) ChatStream(ctx context.Context, msgs []provider.Message, tools []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	return nil, fmt.Errorf("not implemented")
}
func (fakeNamedAgentProvider) CountTokens(ctx context.Context, msgs []provider.Message) (int, error) {
	return 0, nil
}

type clonableFakeProvider struct{ fakeNamedAgentProvider }

func newNamedAgentTestEnv(t *testing.T, prov provider.Provider, available []string) (*subagent.Manager, UseNamedAgentTool) {
	t.Helper()
	ws := t.TempDir()
	store := subagent.NewTemplateStore(ws)
	mgr := subagent.NewManager(config.SubAgentConfig{})
	tool := UseNamedAgentTool{
		Store:           store,
		Manager:         mgr,
		Provider:        prov,
		Tools:           NewRegistry(),
		AvailableModels: func() []string { return available },
	}
	return mgr, tool
}
