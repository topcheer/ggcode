package tool

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

// chatUsageProvider answers each Chat call with the next scripted response -
// text plus that call's token usage, the shape every real provider returns on
// the non-streaming path. ChatStream is refused on purpose: llm_call never
// streams, and a test that reached ChatStream would be exercising a path the
// tool does not have.
type chatUsageProvider struct {
	replies []provider.ChatResponse
	chatErr error
	nilResp bool // return (nil, nil): no provider does today, the nil guard must still hold
	chats   int
}

func (p *chatUsageProvider) Name() string { return "chat-usage" }

func (p *chatUsageProvider) ChatStream(context.Context, []provider.Message, []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	return nil, errors.New("chatUsageProvider: ChatStream is not wired, llm_call calls Chat")
}

func (p *chatUsageProvider) CountTokens(context.Context, []provider.Message) (int, error) {
	return 0, nil
}

func (p *chatUsageProvider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	p.chats++
	if p.chatErr != nil {
		return nil, p.chatErr
	}
	if p.nilResp {
		return nil, nil
	}
	resp := p.replies[0]
	p.replies = p.replies[1:]
	return &resp, nil
}

func chatReply(text string, usage provider.TokenUsage) provider.ChatResponse {
	return provider.ChatResponse{
		Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock(text)}},
		Usage:   usage,
	}
}

// TestLLMCallForwardsChatUsage pins the forwarding itself: a Chat response's
// usage reaches OnUsage exactly once, with every field, per provider call - a
// schema re-ask is a second call and reports its own usage; an error, a nil
// response or a nil callback forward nothing and never panic. Before the
// callback existed callWithSchemaRetry read the text and dropped resp.Usage,
// so a translate / polish / SVG round was free in /cost and the session
// totals (#6292 review note f).
func TestLLMCallForwardsChatUsage(t *testing.T) {
	full := provider.TokenUsage{InputTokens: 31, OutputTokens: 7, CacheRead: 5, CacheWrite: 2, PromptTokensTotal: 36}
	retry := provider.TokenUsage{InputTokens: 44, OutputTokens: 9}
	schema := json.RawMessage(`{"type":"object","required":["title"]}`)
	for _, c := range []struct {
		name        string
		replies     []provider.ChatResponse
		chatErr     error
		nilResp     bool
		input       string
		nilCallback bool
		want        []provider.TokenUsage
		wantChats   int
		wantIsErr   bool
	}{
		{
			name:      "one call forwards its usage once with all fields",
			replies:   []provider.ChatResponse{chatReply("ok", full)},
			input:     `{"prompt":"translate"}`,
			want:      []provider.TokenUsage{full},
			wantChats: 1,
		},
		{
			name: "schema re-ask forwards every attempt",
			replies: []provider.ChatResponse{
				chatReply("nope", full),
				chatReply(`{"title":"x"}`, retry),
			},
			input:     `{"prompt":"extract","schema":` + string(schema) + `}`,
			want:      []provider.TokenUsage{full, retry},
			wantChats: 2,
		},
		{
			name:      "provider error forwards nothing",
			chatErr:   errors.New("boom"),
			input:     `{"prompt":"x"}`,
			want:      nil,
			wantChats: 1,
			wantIsErr: true,
		},
		{
			name:      "nil response forwards nothing",
			nilResp:   true,
			input:     `{"prompt":"x"}`,
			want:      nil,
			wantChats: 1,
		},
		{
			name:        "nil callback neither forwards nor panics",
			replies:     []provider.ChatResponse{chatReply("ok", full)},
			input:       `{"prompt":"translate"}`,
			nilCallback: true,
			want:        nil,
			wantChats:   1,
		},
	} {
		p := &chatUsageProvider{replies: c.replies, chatErr: c.chatErr, nilResp: c.nilResp}
		col := &usageCollector{}
		lt := LLMCallTool{Provider: p}
		if !c.nilCallback {
			lt.OnUsage = col.cb
		}
		res, err := lt.Execute(context.Background(), json.RawMessage(c.input))
		if err != nil {
			t.Errorf("%s: system error: %v", c.name, err)
			continue
		}
		if res.IsError != c.wantIsErr {
			t.Errorf("%s: isError = %v, want %v (content %q)", c.name, res.IsError, c.wantIsErr, res.Content)
		}
		if p.chats != c.wantChats {
			t.Errorf("%s: provider Chat calls = %d, want %d", c.name, p.chats, c.wantChats)
		}
		if !reflect.DeepEqual(col.got, c.want) {
			t.Errorf("%s: sink got %v, want %v", c.name, col.got, c.want)
		}
	}
}

// TestLLMCallUsageCarriedByRegistryCopies: LLMCallTool is a value type, not a
// Cloner, so it relies on the registry's copy paths - Clone shares the value,
// WithWorkingDir reflect-copies the struct - to carry OnUsage into the scoped
// registries sub-agents and worktrees run with. A copy that dropped the field
// would leave a nested llm_call uncounted while the root one is counted.
func TestLLMCallUsageCarriedByRegistryCopies(t *testing.T) {
	col := &usageCollector{}
	reg := NewRegistry()
	if err := reg.Register(LLMCallTool{OnUsage: col.cb, WorkingDir: "x"}); err != nil {
		t.Fatalf("register llm_call: %v", err)
	}

	cloned, ok := reg.Clone().Get("llm_call")
	if !ok {
		t.Fatal("llm_call missing from the cloned registry")
	}
	lt, ok := cloned.(LLMCallTool)
	if !ok || lt.OnUsage == nil {
		t.Fatalf("Registry.Clone dropped llm_call's OnUsage: %+v", cloned)
	}
	lt.OnUsage(provider.TokenUsage{InputTokens: 1})

	withDir := reg.WithWorkingDir("llm_call", t.TempDir())
	scoped, ok := withDir.(LLMCallTool)
	if !ok || scoped.OnUsage == nil {
		t.Fatalf("WithWorkingDir dropped llm_call's OnUsage: %+v", withDir)
	}
	scoped.OnUsage(provider.TokenUsage{InputTokens: 2})

	if len(col.got) != 2 || col.got[0].InputTokens != 1 || col.got[1].InputTokens != 2 {
		t.Errorf("sink received %v, want input 1 then 2 from the two registry copies", col.got)
	}
}
