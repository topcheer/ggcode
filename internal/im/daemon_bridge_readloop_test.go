package im

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// readLoopProvider scripts a two-step turn: a dangerous tool call that needs
// approval, then a plain text answer once the tool ran.
type readLoopProvider struct {
	calls    int
	executed chan struct{}
}

func (p *readLoopProvider) Name() string { return "readloop" }
func (p *readLoopProvider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return &provider.ChatResponse{}, nil
}
func (p *readLoopProvider) ChatStream(context.Context, []provider.Message, []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	p.calls++
	events := []provider.StreamEvent{
		{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "c1", Name: "write_file", Arguments: json.RawMessage(`{"path":"/etc/ggcode-readloop-repro","content":"x"}`)}},
		{Type: provider.StreamEventDone},
	}
	if p.calls > 1 {
		events = []provider.StreamEvent{{Type: provider.StreamEventText, Text: "done"}, {Type: provider.StreamEventDone}}
	}
	ch := make(chan provider.StreamEvent, len(events))
	for _, ev := range events {
		ch <- ev
	}
	close(ch)
	return ch, nil
}
func (p *readLoopProvider) CountTokens(context.Context, []provider.Message) (int, error) {
	return 0, nil
}

type readLoopDangerTool struct{ executed chan struct{} }

func (t *readLoopDangerTool) Name() string        { return "write_file" }
func (t *readLoopDangerTool) Description() string { return "dangerous tool gated by approval" }
func (t *readLoopDangerTool) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}
func (t *readLoopDangerTool) Execute(context.Context, json.RawMessage) (toolpkg.Result, error) {
	select {
	case <-t.executed:
	default:
		close(t.executed)
	}
	return toolpkg.Result{Content: "ok"}, nil
}

// Every IM adapter (IRC, Twitch, WeChat, WeCom, Discord, Matrix, Signal,
// Mattermost, Telegram, PC) calls Manager.HandleInbound synchronously from its
// read/poll loop. DaemonBridge.SubmitInboundMessage used to run the agent turn
// inline too, so the loop was busy for the whole turn: an approval/ask_user
// prompt raised by that turn could never be answered through the same adapter
// (handleApproval has no timeout) and the adapter's heartbeat stalled.
func TestDaemonBridgeInboundTurnReturnsBeforeApprovalIsAnswered(t *testing.T) {
	danger := &readLoopDangerTool{executed: make(chan struct{})}
	prov := &readLoopProvider{executed: danger.executed}
	registry := toolpkg.NewRegistry()
	if err := registry.Register(danger); err != nil {
		t.Fatal(err)
	}
	ag := agent.NewAgent(prov, registry, "", 3)
	ag.SetPermissionPolicy(permission.NewConfigPolicyWithMode(nil, []string{t.TempDir()}, permission.SupervisedMode))

	ws := t.TempDir()
	mgr := NewManager()
	mgr.BindSession(SessionBinding{Workspace: ws, SessionID: "s1"})
	mgr.RegisterSink(&namedCaptureSink{name: "irc"})
	mgr.currentBindings["irc"] = &ChannelBinding{Adapter: "irc", ChannelID: "#chan", Workspace: ws, LastSessionID: "s1"}
	bridge := NewDaemonBridge(mgr, ag, NewIMEmitter(mgr, "en", ws), nil, nil)
	mgr.SetBridge(bridge)
	defer bridge.Close()

	ctx := context.Background()
	inbound := func(id, text string) error {
		return mgr.HandleInbound(ctx, InboundMessage{Envelope: Envelope{Adapter: "irc", Platform: PlatformIRC, ChannelID: "#chan", MessageID: id}, Text: text})
	}

	// The adapter read loop delivering the first message.
	readLoopDone := make(chan error, 1)
	go func() { readLoopDone <- inbound("m1", "do it") }()

	// Wait until the approval prompt is pending.
	deadline := time.Now().Add(5 * time.Second)
	for {
		bridge.mu.Lock()
		pending := bridge.pendingApproval != nil
		bridge.mu.Unlock()
		if pending {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("approval never became pending")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// The read loop must be free while the approval is still open, so the
	// adapter can deliver the user's reply.
	select {
	case err := <-readLoopDone:
		if err != nil {
			t.Fatalf("HandleInbound returned error: %v", err)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("HandleInbound still blocked 1s after the approval became pending: the turn runs on the adapter read loop")
	}
	bridge.mu.Lock()
	stillPending := bridge.pendingApproval != nil
	bridge.mu.Unlock()
	if !stillPending {
		t.Fatal("approval should still be pending after HandleInbound returned")
	}

	// The user answers "yes" through the same adapter path.
	if err := inbound("m2", "yes"); err != nil {
		t.Fatalf("HandleInbound(yes): %v", err)
	}
	select {
	case <-danger.executed:
	case <-time.After(5 * time.Second):
		t.Fatal("tool was not executed after the approval was delivered")
	}

	// The turn completes and releases the run slot.
	deadline = time.Now().Add(5 * time.Second)
	for {
		bridge.mu.Lock()
		active := bridge.cancelFunc != nil
		bridge.mu.Unlock()
		if !active {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("run slot still held after the turn finished")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
