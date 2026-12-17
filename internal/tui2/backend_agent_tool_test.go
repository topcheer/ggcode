package tui2

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/opentui"
)

type scriptedProvider struct {
	mu      sync.Mutex
	streams [][]provider.StreamEvent
	calls   int
}

func (p *scriptedProvider) Name() string { return "scripted" }
func (p *scriptedProvider) Chat(ctx context.Context, messages []provider.Message, tools []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return &provider.ChatResponse{Message: provider.Message{Role: "assistant"}}, nil
}
func (p *scriptedProvider) ChatStream(ctx context.Context, messages []provider.Message, tools []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	p.mu.Lock()
	idx := p.calls
	p.calls++
	var events []provider.StreamEvent
	if idx < len(p.streams) {
		events = p.streams[idx]
	} else {
		events = []provider.StreamEvent{{Type: provider.StreamEventDone}}
	}
	p.mu.Unlock()
	ch := make(chan provider.StreamEvent, len(events))
	for _, ev := range events {
		ch <- ev
	}
	close(ch)
	return ch, nil
}
func (p *scriptedProvider) CountTokens(ctx context.Context, messages []provider.Message) (int, error) {
	return 0, nil
}

type echoTool struct{}

func (echoTool) Name() string        { return "echo" }
func (echoTool) Description() string { return "Echo a message" }
func (echoTool) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`)
}
func (echoTool) Execute(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	var args struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(input, &args)
	return tool.Result{Content: "echo: " + args.Text}, nil
}

func TestAgentBackendRendersRealToolCallEvents(t *testing.T) {
	sp := &scriptedProvider{streams: [][]provider.StreamEvent{
		{
			{Type: provider.StreamEventText, Text: "Let me run echo."},
			{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "tc-1", Name: "echo", Arguments: json.RawMessage(`{"text":"hi"}`)}},
			{Type: provider.StreamEventDone},
		},
		{
			{Type: provider.StreamEventText, Text: "Echo returned hi."},
			{Type: provider.StreamEventDone},
		},
	}}
	registry := tool.NewRegistry()
	if err := registry.Register(echoTool{}); err != nil {
		t.Fatal(err)
	}
	ag := agent.NewAgent(sp, registry, "", 5)
	pol := permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.ParsePermissionMode("bypass"))
	ag.SetPermissionPolicy(pol)
	backend := NewAgentBackend(ag, pol)

	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	New(Options{App: app, SessionName: "tooltest", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "please echo hi")
	waitText(t, app, sim, "echo hi")
	waitText(t, app, sim, "Echo returned hi.")
	_ = time.Second
}
