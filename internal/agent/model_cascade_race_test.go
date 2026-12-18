package agent

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

type raceCountingTool struct{ n int }

func (*raceCountingTool) Name() string                { return "race_count" }
func (*raceCountingTool) Description() string         { return "count" }
func (*raceCountingTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (t *raceCountingTool) Execute(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	t.n++
	return tool.Result{Content: "ok"}, nil
}

// cascadeAuxProvider is a distinct provider value that delegates to the same
// scripted mock as the main provider: the cascade swaps to it without any
// network I/O, and the scripted turns play out identically on both sides.
type cascadeAuxProvider struct{ inner provider.Provider }

func (p cascadeAuxProvider) Name() string { return "cascade-aux" }
func (p cascadeAuxProvider) Chat(ctx context.Context, msgs []provider.Message, tools []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return p.inner.Chat(ctx, msgs, tools)
}
func (p cascadeAuxProvider) ChatStream(ctx context.Context, msgs []provider.Message, tools []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	return p.inner.ChatStream(ctx, msgs, tools)
}
func (p cascadeAuxProvider) CountTokens(ctx context.Context, msgs []provider.Message) (int, error) {
	return p.inner.CountTokens(ctx, msgs)
}

func newCascadeRaceAgent(t *testing.T) (*Agent, *mockProvider, cascadeAuxProvider) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	main := &mockProvider{}
	a := NewAgent(main, tool.NewRegistry(), "", 10)
	resolved := &config.ResolvedEndpoint{
		VendorID: "openai-compat", EndpointID: "e1", Model: "main-model",
		Protocol: "openai", BaseURL: "http://127.0.0.1:1", APIKey: "k",
	}
	a.SetAuxModel(resolved, "cheap-model")
	aux := cascadeAuxProvider{inner: main}
	// pre-arm the streak and inject the aux provider so neither goroutine
	// below touches cascade / aux routing state or the network
	a.cascade.consecLowBatches = cascadeMinLowBatches
	a.auxProvider = aux
	return a, main, aux
}

// applyModelCascade / restoreModelCascade swap a.provider while the stream
// path reads it; both sides must go through a.mu (run with -race).
func TestModelCascade_SwapRacesWithStreamRead(t *testing.T) {
	a, main, aux := newCascadeRaceAgent(t)
	msgs := []provider.Message{{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hi"}}}}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_, _, _, _, _, _, _ = a.streamChatResponse(context.Background(), msgs, nil, func(provider.StreamEvent) {})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			a.applyModelCascade()
			a.restoreModelCascade()
		}
	}()
	wg.Wait()
	a.restoreModelCascade()
	if a.Provider() != provider.Provider(main) {
		t.Fatal("provider must be restored to main after the churn")
	}
	if provider.Provider(aux) == provider.Provider(main) {
		t.Fatal("precondition: aux must be a distinct provider value")
	}
	if !a.applyModelCascade() {
		t.Fatal("precondition: the armed streak must swap to the aux provider")
	}
	a.restoreModelCascade()
}

// The run's own cascade swap must not race the async readers of a.provider.
func TestModelCascade_RunSwapRacesWithAsyncReaders(t *testing.T) {
	a, main, _ := newCascadeRaceAgent(t)
	counter := &raceCountingTool{}
	_ = a.tools.Register(counter)
	turn := func(id string) *provider.ChatResponse {
		return &provider.ChatResponse{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{
			provider.ToolUseBlock(id, "race_count", []byte(`{}`)),
		}}, Usage: provider.TokenUsage{InputTokens: 1, OutputTokens: 1}}
	}
	done := &provider.ChatResponse{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("done")}}, Usage: provider.TokenUsage{InputTokens: 1, OutputTokens: 1}}
	main.chatResponses = []*provider.ChatResponse{turn("c1"), turn("c2"), turn("c3"), done}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer close(stop)
		if err := a.RunStream(context.Background(), "hi", func(provider.StreamEvent) {}); err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			// async-style readers that snapshot the provider (no network I/O)
			_ = a.Provider()
			_ = a.auxProviderFor()
			_ = a.SummarizationProvider()
		}
	}()
	wg.Wait()
	if counter.n != 3 {
		t.Fatalf("tool executions = %d, want 3", counter.n)
	}
	a.restoreModelCascade()
	if a.Provider() != provider.Provider(main) {
		t.Fatal("provider must be restored to main after the run")
	}
}
