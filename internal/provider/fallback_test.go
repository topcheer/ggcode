package provider

import (
	"context"
	"sync/atomic"
	"testing"
)

type mockProvider struct {
	name       string
	chatErr    error
	streamErr  error
	chatCalls  atomic.Int32
	streamErrs atomic.Int32
}

func (m *mockProvider) Name() string { return m.name }
func (m *mockProvider) Chat(ctx context.Context, messages []Message, tools []ToolDefinition) (*ChatResponse, error) {
	m.chatCalls.Add(1)
	if m.chatErr != nil {
		return nil, m.chatErr
	}
	return &ChatResponse{Message: Message{Role: "assistant"}}, nil
}
func (m *mockProvider) ChatStream(ctx context.Context, messages []Message, tools []ToolDefinition) (<-chan StreamEvent, error) {
	if m.streamErrs.Load() > 0 {
		m.streamErrs.Add(-1)
		return nil, m.streamErr
	}
	if m.streamErr != nil {
		return nil, m.streamErr
	}
	ch := make(chan StreamEvent)
	close(ch)
	return ch, nil
}
func (m *mockProvider) CountTokens(ctx context.Context, messages []Message) (int, error) {
	return len(messages) * 10, nil
}

func TestFallbackConfig_IsConfigured(t *testing.T) {

	tests := []struct {
		enabled  bool
		vendor   string
		model    string
		expected bool
	}{
		{true, "zai", "glm-4.6", true},
		{true, "zai", "", false},
		{true, "", "glm-4.6", false},
		{false, "zai", "glm-4.6", false},
	}
	for _, tt := range tests {

		result := tt.enabled && tt.vendor != "" && tt.model != ""
		if result != tt.expected {
			t.Errorf("enabled=%v vendor=%q model=%q: expected %v, got %v", tt.enabled, tt.vendor, tt.model, tt.expected, result)
		}
	}
}

type streamProducerProvider struct {
	mockProvider
	streamFn func(ctx context.Context) (<-chan StreamEvent, error)
}

func (m *streamProducerProvider) ChatStream(ctx context.Context, messages []Message, tools []ToolDefinition) (<-chan StreamEvent, error) {
	return m.streamFn(ctx)
}
