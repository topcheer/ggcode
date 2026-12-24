package tui2

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/opentui"
)

// These tests measure the provider payload the tui2 shell produces across
// several turns and UI actions, and pin the prompt-cache invariant from
// docs/design/prompt-prefix-cache.md: within one session the message list is
// append-only, the system head is written once, and the tools array never
// changes. The shell only owns the per-turn prompt and callbacks
// (AgentBackend.RunTurn), so anything that leaks UI state into the request
// shows up here as a rewritten prefix.

// recordedCall is one model request as the provider received it: every
// message marshalled on its own (so an append-only list compares per index)
// and the tools array as one document.
type recordedCall struct {
	messages [][]byte
	tools    []byte
}

type recordingProvider struct {
	mu      sync.Mutex
	streams [][]provider.StreamEvent
	calls   []recordedCall
	// chatText is returned from non-streaming Chat calls (compaction summaries).
	chatText string
	// rejectImages fails ChatStream with a 400-style error for any request
	// that carries an image block, like an endpoint without vision support.
	rejectImages bool
}

func (p *recordingProvider) Name() string { return "recording" }

func (p *recordingProvider) Chat(ctx context.Context, messages []provider.Message, tools []provider.ToolDefinition) (*provider.ChatResponse, error) {
	p.record(messages, tools)
	msg := provider.Message{Role: "assistant"}
	if p.chatText != "" {
		msg.Content = []provider.ContentBlock{provider.TextBlock(p.chatText)}
	}
	return &provider.ChatResponse{Message: msg}, nil
}

// requestHasImage reports whether any message carries an image block.
func requestHasImage(messages []provider.Message) bool {
	for _, m := range messages {
		for _, b := range m.Content {
			if b.Type == "image" {
				return true
			}
		}
	}
	return false
}

func (p *recordingProvider) ChatStream(ctx context.Context, messages []provider.Message, tools []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	p.record(messages, tools)
	if p.rejectImages && requestHasImage(messages) {
		return nil, fmt.Errorf("status code: 400: image blocks are not supported")
	}
	p.mu.Lock()
	idx := len(p.calls) - 1
	var events []provider.StreamEvent
	if idx >= 0 && idx < len(p.streams) {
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

func (p *recordingProvider) CountTokens(context.Context, []provider.Message) (int, error) {
	return 0, nil
}

func (p *recordingProvider) record(messages []provider.Message, tools []provider.ToolDefinition) {
	call := recordedCall{messages: make([][]byte, 0, len(messages))}
	for _, m := range messages {
		b, err := json.Marshal(m)
		if err != nil {
			b = []byte(fmt.Sprintf("marshal error: %v", err))
		}
		call.messages = append(call.messages, b)
	}
	call.tools, _ = json.Marshal(tools)
	p.mu.Lock()
	p.calls = append(p.calls, call)
	p.mu.Unlock()
}

func (p *recordingProvider) snapshot() []recordedCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]recordedCall(nil), p.calls...)
}

// assertPrefixStable checks every consecutive pair of model requests: the
// tools array is byte-identical, the earlier message list is a byte-prefix of
// the later one, and the system role appears only at index 0.
func assertPrefixStable(t *testing.T, calls []recordedCall) {
	t.Helper()
	if len(calls) < 2 {
		t.Fatalf("need at least 2 model requests, got %d", len(calls))
	}
	for i, call := range calls {
		if !bytes.Equal(call.tools, calls[0].tools) {
			t.Fatalf("request %d: tools array differs from request 0\n first: %s\n this:  %s", i, toolNames(calls[0].tools), toolNames(call.tools))
		}
		for j, raw := range call.messages {
			var head struct {
				Role string `json:"role"`
			}
			_ = json.Unmarshal(raw, &head)
			if head.Role == "system" && j != 0 {
				t.Fatalf("request %d: system-role message at index %d (folded into messages[0] by the provider, it invalidates the prefix)", i, j)
			}
		}
		if i == 0 {
			continue
		}
		prev := calls[i-1]
		for j := range prev.messages {
			if j >= len(call.messages) {
				t.Fatalf("request %d: message list shrank (%d -> %d): history was cut", i, len(prev.messages), len(call.messages))
			}
			if !bytes.Equal(prev.messages[j], call.messages[j]) {
				t.Fatalf("request %d: message %d rewritten mid-history\n before: %s\n after:  %s", i, j, describeMessage(prev.messages[j]), describeMessage(call.messages[j]))
			}
		}
	}
}

func toolNames(toolsJSON []byte) string {
	var defs []struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(toolsJSON, &defs)
	names := make([]string, 0, len(defs))
	for _, d := range defs {
		names = append(names, d.Name)
	}
	return strings.Join(names, ",")
}

func describeMessage(raw []byte) string {
	var m struct {
		Role    string `json:"role"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	_ = json.Unmarshal(raw, &m)
	var text string
	for _, c := range m.Content {
		if c.Type == "text" {
			text += c.Text
		}
	}
	if len(text) > 160 {
		text = text[:160] + "..."
	}
	return fmt.Sprintf("[%s] %s", m.Role, strings.ReplaceAll(text, "\n", " "))
}

func newPrefixShell(t *testing.T, rp *recordingProvider) (*Shell, *opentui.App, tcell.SimulationScreen) {
	t.Helper()
	registry := tool.NewRegistry()
	if err := registry.Register(echoTool{}); err != nil {
		t.Fatal(err)
	}
	ag := agent.NewAgent(rp, registry, "You are a coding assistant.", 5)
	ag.SetSupportsVision(true)
	pol := permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.ParsePermissionMode("bypass"))
	ag.SetPermissionPolicy(pol)
	backend := NewAgentBackend(ag, pol)
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "prefix", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	return sh, app, sim
}

// turnAndWait submits prompt and returns once the model answered: the
// sentinel only exists in the scripted response (never on the welcome
// screen), the provider has seen wantCalls requests, and the shell is idle
// again. Keys are drained one per frame by the sim, so "idle" alone is not
// a turn boundary.
func turnAndWait(t *testing.T, sh *Shell, sim tcell.SimulationScreen, rp *recordingProvider, wantCalls int, prompt, sentinel string) {
	t.Helper()
	typeAndEnter(sim, prompt)
	waitForUI(t, sh.app, "provider received the turn", func() bool { return len(rp.snapshot()) >= wantCalls })
	waitText(t, sh.app, sim, sentinel)
	waitIdle(t, sh)
}

func TestShellTurnsKeepProviderPrefixStable(t *testing.T) {
	rp := &recordingProvider{streams: [][]provider.StreamEvent{
		{{Type: provider.StreamEventText, Text: "SENTINEL-ONE"}, {Type: provider.StreamEventDone}},
		// Tool round trip: two model requests inside one turn.
		{
			{Type: provider.StreamEventText, Text: "Running echo."},
			{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "tc-1", Name: "echo", Arguments: json.RawMessage(`{"text":"hi"}`)}},
			{Type: provider.StreamEventDone},
		},
		{{Type: provider.StreamEventText, Text: "SENTINEL-ECHO-DONE"}, {Type: provider.StreamEventDone}},
		{{Type: provider.StreamEventText, Text: "SENTINEL-THREE"}, {Type: provider.StreamEventDone}},
		{{Type: provider.StreamEventText, Text: "SENTINEL-FOUR"}, {Type: provider.StreamEventDone}},
	}}
	sh, app, sim := newPrefixShell(t, rp)

	turnAndWait(t, sh, sim, rp, 1, "first", "SENTINEL-ONE")

	// UI state that must never reach the request: sidebar toggle, the Agents
	// & teams panel, sub-agent notifications, a terminal resize.
	// Every call below runs on the UI goroutine (uiEval): ToggleSidebar and
	// HandleAgentUpdate mutate nodes that app.Run's render goroutine reads,
	// so calling them from the test goroutine is a data race under -race.
	uiEval(t, app, func() bool { sh.ToggleSidebar(); return true })
	uiEval(t, app, func() bool {
		sh.HandleAgentUpdate(AgentUpdate{ID: "a-1", Name: "explorer", Kind: "subagent", Status: "working", CurrentTool: "read_file", Text: "sub-agent stream"})
		return true
	})
	uiEval(t, app, func() bool { sh.OpenAgents(); return true })
	waitText(t, app, sim, "Agents & teams")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "agents panel closes", func() bool { return sh.agentsPanel == nil })
	resizeSim(t, sim, 120, 40)

	turnAndWait(t, sh, sim, rp, 3, "second", "SENTINEL-ECHO-DONE")
	turnAndWait(t, sh, sim, rp, 4, "third", "SENTINEL-THREE")
	uiEval(t, app, func() bool {
		sh.HandleAgentUpdate(AgentUpdate{ID: "a-1", Name: "explorer", Kind: "subagent", Status: "done", Result: "sub-agent result", Done: true})
		return true
	})
	turnAndWait(t, sh, sim, rp, 5, "four", "SENTINEL-FOUR")

	calls := rp.snapshot()
	if len(calls) != 5 {
		t.Fatalf("model requests = %d, want 5 (4 turns, one tool round trip)", len(calls))
	}
	assertPrefixStable(t, calls)

	// The turn the shell sent is the one the model received, as the last
	// message of each turn's first request; sub-agent text never entered it.
	last := calls[len(calls)-1]
	var m struct {
		Role    string `json:"role"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(last.messages[len(last.messages)-1], &m); err != nil {
		t.Fatal(err)
	}
	if m.Role != "user" {
		t.Fatalf("last message role = %q, want user", m.Role)
	}
	joined := describeMessage(last.messages[len(last.messages)-1])
	if !strings.Contains(joined, "four") {
		t.Fatalf("last user message does not carry the prompt: %s", joined)
	}
	for i, call := range calls {
		for j, raw := range call.messages {
			if bytes.Contains(raw, []byte("sub-agent stream")) || bytes.Contains(raw, []byte("sub-agent result")) {
				t.Fatalf("request %d message %d carries sub-agent output: %s", i, j, describeMessage(raw))
			}
		}
	}
}

func TestShellImageTurnKeepsProviderPrefixStable(t *testing.T) {
	rp := &recordingProvider{streams: [][]provider.StreamEvent{
		{{Type: provider.StreamEventText, Text: "SENTINEL-BEFORE"}, {Type: provider.StreamEventDone}},
		{{Type: provider.StreamEventText, Text: "SENTINEL-PIXEL"}, {Type: provider.StreamEventDone}},
		{{Type: provider.StreamEventText, Text: "SENTINEL-AFTER"}, {Type: provider.StreamEventDone}},
	}}
	sh, app, sim := newPrefixShell(t, rp)

	turnAndWait(t, sh, sim, rp, 1, "before the image", "SENTINEL-BEFORE")
	path := writeTestPNG(t)
	typeAndEnter(sim, "/image "+path)
	waitForUI(t, app, "image pending", func() bool { return len(sh.pendingImages) == 1 })
	turnAndWait(t, sh, sim, rp, 2, "describe this", "SENTINEL-PIXEL")
	turnAndWait(t, sh, sim, rp, 3, "after the image", "SENTINEL-AFTER")

	calls := rp.snapshot()
	if len(calls) != 3 {
		t.Fatalf("model requests = %d, want 3", len(calls))
	}
	assertPrefixStable(t, calls)
	// The image turn rode the new user message as an image block (JPEG once
	// fitted for the model), and the turn after it still matched the earlier
	// prefix byte for byte.
	second := calls[1].messages[len(calls[1].messages)-1]
	if !bytes.Contains(second, []byte(`"type":"image"`)) || !bytes.Contains(second, []byte("image/jpeg")) {
		t.Fatalf("image turn's last message lacks the jpeg block: %s", describeMessage(second))
	}
}
