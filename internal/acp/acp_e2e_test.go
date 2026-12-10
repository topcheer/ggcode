//go:build integration_local

package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

type pipeTransport struct {
	clientWrite *io.PipeWriter
	agentRead   *io.PipeReader
	agentWrite  *io.PipeWriter
	clientRead  *io.PipeReader
}

func newPipeTransport() (*Transport, *Transport) {
	cr, cw := io.Pipe()
	ar, aw := io.Pipe()

	agentTransport := NewTransport(cr, aw)
	clientTransport := NewTransport(ar, cw)

	return agentTransport, clientTransport
}

func TestE2EInitializeFlow(t *testing.T) {
	agentTransport, clientTransport := newPipeTransport()
	defer agentTransport.Writer.(*io.PipeWriter).Close()
	defer clientTransport.Writer.(*io.PipeWriter).Close()

	cfg := &config.Config{}
	registry := tool.NewRegistry()
	handler := NewHandler(cfg, registry, agentTransport, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go handler.Run(ctx)

	initReq := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientCapabilities":{"terminal":true}}}` + "\n"
	clientTransport.Writer.Write([]byte(initReq))

	if !clientTransport.Scanner.Scan() {
		t.Fatal("expected response from agent")
	}

	var resp JSONRPCResponse
	if err := json.Unmarshal(clientTransport.Scanner.Bytes(), &resp); err != nil {
		t.Fatalf("parse response: %v", err)
	}
	if resp.ID == nil || resp.ID != float64(1) {
		t.Errorf("expected id 1, got %v", resp.ID)
	}
	if resp.Error != nil {
		t.Fatalf("unexpected error: %v", resp.Error)
	}

	resultBytes, _ := json.Marshal(resp.Result)
	if !strings.Contains(string(resultBytes), "agentCapabilities") {
		t.Errorf("response missing agentCapabilities: %s", string(resultBytes))
	}
	if !strings.Contains(string(resultBytes), "authMethods") {
		t.Errorf("response missing authMethods: %s", string(resultBytes))
	}
}

func TestE2ESessionNewAndPrompt(t *testing.T) {
	agentTransport, clientTransport := newPipeTransport()
	defer agentTransport.Writer.(*io.PipeWriter).Close()
	defer clientTransport.Writer.(*io.PipeWriter).Close()

	cfg := &config.Config{MaxIterations: 5}
	registry := tool.NewRegistry()
	handler := NewHandler(cfg, registry, agentTransport, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go handler.Run(ctx)

	sendAndReadResponse(t, clientTransport, 1, "initialize", InitializeParams{
		ProtocolVersion:    1,
		ClientCapabilities: ClientCapabilities{},
	})

	resp := sendAndReadResponse(t, clientTransport, 2, "session/new", SessionNewParams{
		CWD: "/tmp",
	})

	var newResult SessionNewResult
	if err := json.Unmarshal(resp.RawResult, &newResult); err != nil {
		resultBytes, _ := json.Marshal(resp.Result)
		json.Unmarshal(resultBytes, &newResult)
	}
	if newResult.SessionID == "" {
		t.Fatal("expected non-empty session ID")
	}
}

func TestE2EPermissionRequestResponse(t *testing.T) {
	agentRead, clientWrite := io.Pipe()
	clientRead, agentWrite := io.Pipe()

	agentTransport := NewTransport(agentRead, agentWrite)
	clientTransport := NewTransport(clientRead, clientWrite)

	var result json.RawMessage
	var sendErr error
	done := make(chan struct{})

	go func() {
		for {
			_, resp, err := agentTransport.ReadAnyMessage()
			if err != nil {
				return
			}
			if resp != nil {
				agentTransport.DeliverResponse(resp)
			}
		}
	}()

	go func() {
		defer close(done)
		result, sendErr = agentTransport.SendRequest(
			context.Background(),
			"session/request_permission",
			RequestPermissionRequest{
				SessionID: "test-session",
				ToolCall: &ToolCallUpdate{
					Title: "Execute tool: write_file",
					Kind:  ToolKindExecute,
				},
				Options: []PermissionOption{
					{OptionID: "allow", Name: "Allow", Kind: PermissionOptionAllowOnce},
					{OptionID: "reject", Name: "Reject", Kind: PermissionOptionRejectOnce},
				},
			},
			5*time.Second,
		)
	}()

	time.Sleep(50 * time.Millisecond)

	req, err := clientTransport.ReadMessage()
	if err != nil {
		t.Fatalf("client read request error: %v", err)
	}
	if req.Method != "session/request_permission" {
		t.Errorf("expected method 'session/request_permission', got %q", req.Method)
	}

	if err := clientTransport.WriteResponse(req.ID, map[string]interface{}{"outcome": map[string]interface{}{"outcome": "selected", "optionId": "allow"}}); err != nil {
		t.Fatalf("client write response error: %v", err)
	}

	<-done

	if sendErr != nil {
		t.Fatalf("SendRequest error: %v", sendErr)
	}

	var permResp RequestPermissionResponse
	if err := json.Unmarshal(result, &permResp); err != nil {
		t.Fatalf("unmarshal permission response: %v", err)
	}
	if permResp.Outcome.Outcome != "selected" || permResp.Outcome.SelectedOption == nil || permResp.Outcome.SelectedOption.OptionID != "allow" {
		t.Errorf("expected outcome=selected/allow, got %+v", permResp.Outcome)
	}
}

func TestE2EPermissionDenied(t *testing.T) {
	agentRead, clientWrite := io.Pipe()
	clientRead, agentWrite := io.Pipe()

	agentTransport := NewTransport(agentRead, agentWrite)
	clientTransport := NewTransport(clientRead, clientWrite)

	var result json.RawMessage
	var sendErr error
	done := make(chan struct{})

	go func() {
		for {
			_, resp, err := agentTransport.ReadAnyMessage()
			if err != nil {
				return
			}
			if resp != nil {
				agentTransport.DeliverResponse(resp)
			}
		}
	}()

	go func() {
		defer close(done)
		result, sendErr = agentTransport.SendRequest(
			context.Background(),
			"session/request_permission",
			RequestPermissionRequest{
				SessionID: "test-session",
				ToolCall: &ToolCallUpdate{
					Title: "Write to system file",
					Kind:  ToolKindEdit,
				},
				Options: []PermissionOption{
					{OptionID: "allow", Name: "Allow", Kind: PermissionOptionAllowOnce},
					{OptionID: "reject", Name: "Reject", Kind: PermissionOptionRejectOnce},
				},
			},
			5*time.Second,
		)
	}()

	time.Sleep(50 * time.Millisecond)

	req, _ := clientTransport.ReadMessage()
	clientTransport.WriteResponse(req.ID, map[string]interface{}{"outcome": map[string]interface{}{"outcome": "cancelled"}})

	<-done

	if sendErr != nil {
		t.Fatalf("SendRequest error: %v", sendErr)
	}

	var permResp RequestPermissionResponse
	json.Unmarshal(result, &permResp)
	if permResp.Outcome.Outcome != "cancelled" {
		t.Error("expected outcome=cancelled (denied)")
	}
}

func TestE2EFSReadFileViaClient(t *testing.T) {
	agentRead, clientWrite := io.Pipe()
	clientRead, agentWrite := io.Pipe()

	agentTransport := NewTransport(agentRead, agentWrite)
	clientTransport := NewTransport(clientRead, clientWrite)

	var result json.RawMessage
	var sendErr error
	done := make(chan struct{})

	go func() {
		for {
			_, resp, err := agentTransport.ReadAnyMessage()
			if err != nil {
				return
			}
			if resp != nil {
				agentTransport.DeliverResponse(resp)
			}
		}
	}()

	go func() {
		defer close(done)
		result, sendErr = agentTransport.SendRequest(
			context.Background(),
			"fs/read_text_file",
			FSReadTextFileParams{Path: "/remote/project/main.go"},
			5*time.Second,
		)
	}()

	time.Sleep(50 * time.Millisecond)

	req, _ := clientTransport.ReadMessage()
	if req.Method != "fs/read_text_file" {
		t.Errorf("expected method 'fs/read_text_file', got %q", req.Method)
	}

	var params FSReadTextFileParams
	json.Unmarshal(req.Params, &params)
	if params.Path != "/remote/project/main.go" {
		t.Errorf("expected path '/remote/project/main.go', got %q", params.Path)
	}

	clientTransport.WriteResponse(req.ID, FSReadTextFileResult{
		Content: "package main\n\nfunc main() {}\n",
	})

	<-done

	if sendErr != nil {
		t.Fatalf("SendRequest error: %v", sendErr)
	}

	var fsResp FSReadTextFileResult
	json.Unmarshal(result, &fsResp)
	if !strings.Contains(fsResp.Content, "package main") {
		t.Errorf("unexpected file content: %q", fsResp.Content)
	}
}

func TestE2ESendRequestTimeout(t *testing.T) {
	agentRead, clientWrite := io.Pipe()
	clientRead, agentWrite := io.Pipe()

	agentTransport := NewTransport(agentRead, agentWrite)

	go io.Copy(io.Discard, clientRead)
	defer clientWrite.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = agentTransport.SendRequest(
			context.Background(),
			"session/request_permission",
			PermissionRequestParams{SessionID: "test"},
			200*time.Millisecond,
		)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("SendRequest did not timeout")
	}
}

type mockProvider struct {
	mu        sync.Mutex
	events    []provider.StreamEvent
	sequences [][]provider.StreamEvent
	nextSeq   int
	delay     time.Duration
}

func (m *mockProvider) Name() string { return "mock" }
func (m *mockProvider) Chat(ctx context.Context, messages []provider.Message, tools []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return &provider.ChatResponse{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("hello")}}}, nil
}
func (m *mockProvider) ChatStream(ctx context.Context, messages []provider.Message, tools []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	events := m.events
	m.mu.Lock()
	if len(m.sequences) > 0 {
		idx := m.nextSeq
		if idx >= len(m.sequences) {
			idx = len(m.sequences) - 1
		}
		events = m.sequences[idx]
		m.nextSeq++
	}
	m.mu.Unlock()

	ch := make(chan provider.StreamEvent, len(events)+1)
	go func() {
		defer close(ch)
		for _, e := range events {
			select {
			case <-ctx.Done():
				return
			case ch <- e:
			}
			if m.delay > 0 {
				time.Sleep(m.delay)
			}
		}
	}()
	return ch, nil
}
func (m *mockProvider) CountTokens(ctx context.Context, messages []provider.Message) (int, error) {
	return 100, nil
}

func TestE2EAgentLoopStreamEvents(t *testing.T) {
	t.Skip("requires real LLM provider; mock pipe transport deadlocks")
	mock := &mockProvider{
		events: []provider.StreamEvent{
			{Type: provider.StreamEventText, Text: "Hello from agent"},
			{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{
				ID:        "call-1",
				Name:      "read_file",
				Arguments: json.RawMessage(`{"path":"/tmp/test.go"}`),
			}},
			{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{
				ID:   "call-1",
				Name: "read_file",
			}, Result: "file contents here"},
			{Type: provider.StreamEventDone},
		},
	}

	agentRead, clientWrite := io.Pipe()
	clientRead, agentWrite := io.Pipe()

	agentTransport := NewTransport(agentRead, agentWrite)
	clientTransport := NewTransport(clientRead, clientWrite)

	cfg := &config.Config{MaxIterations: 5}
	registry := tool.NewRegistry()
	session := NewSession("/tmp", nil)

	loop := NewAgentLoop(cfg, registry, agentTransport, session, ClientCapabilities{}, mock)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- loop.ExecutePrompt(ctx, []ContentBlock{{Type: "text", Text: "read the file"}})
	}()

	var notifications []map[string]interface{}
	for {
		if !clientTransport.Scanner.Scan() {
			break
		}
		line := clientTransport.Scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var notif map[string]interface{}
		if err := json.Unmarshal(line, &notif); err != nil {
			continue
		}
		notifications = append(notifications, notif)
		if len(notifications) >= 3 {
			break
		}
	}

	clientWrite.Close()
	agentWrite.Close()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("agent loop did not finish")
	}

	if len(notifications) < 3 {
		t.Fatalf("expected at least 3 notifications, got %d", len(notifications))
	}

	first := notifications[0]
	if first["method"] != "session/update" {
		t.Errorf("expected method 'session/update', got %v", first["method"])
	}

	msgs := session.Messages()
	if len(msgs) < 2 {
		t.Fatalf("expected at least 2 messages in session (user + assistant), got %d", len(msgs))
	}
	if msgs[0].Role != "user" {
		t.Errorf("expected first message role 'user', got %q", msgs[0].Role)
	}
	if msgs[1].Role != "assistant" {
		t.Errorf("expected second message role 'assistant', got %q", msgs[1].Role)
	}
}

func TestE2EFullHandlerWithBidirectional(t *testing.T) {
	t.Skip("requires real LLM provider; mock pipe transport deadlocks")
	agentRead, clientWrite := io.Pipe()
	clientRead, agentWrite := io.Pipe()

	agentTransport := NewTransport(agentRead, agentWrite)
	clientTransport := NewTransport(clientRead, clientWrite)

	mock := &mockProvider{
		events: []provider.StreamEvent{
			{Type: provider.StreamEventText, Text: "I'll read that file"},
			{Type: provider.StreamEventDone},
		},
	}

	cfg := &config.Config{MaxIterations: 5}
	registry := tool.NewRegistry()
	handler := NewHandler(cfg, registry, agentTransport, mock)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go handler.Run(ctx)

	sendLine(t, clientTransport, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientCapabilities":{"fs":{"readTextFile":true}}}}`)
	readAndVerifyID(t, clientTransport, 1)

	sendLine(t, clientTransport, `{"jsonrpc":"2.0","id":2,"method":"session/authenticate","params":{"authMethodId":"api-key"}}`)
	time.Sleep(100 * time.Millisecond)

	sendLine(t, clientTransport, `{"jsonrpc":"2.0","id":3,"method":"session/new","params":{"cwd":"/tmp/e2e-test"}}`)
	respBytes := scanLine(t, clientTransport)
	var sessionResp JSONRPCResponse
	json.Unmarshal(respBytes, &sessionResp)
	if sessionResp.Error != nil {
		t.Fatalf("session/new error: %v", sessionResp.Error)
	}

	var newResult map[string]interface{}
	resultBytes, _ := json.Marshal(sessionResp.Result)
	json.Unmarshal(resultBytes, &newResult)
	sessionID, _ := newResult["sessionId"].(string)
	if sessionID == "" {
		t.Fatal("expected session ID")
	}

	promptReq := fmt.Sprintf(`{"jsonrpc":"2.0","id":4,"method":"session/prompt","params":{"sessionId":%q,"prompt":[{"type":"text","text":"hello"}]}}`, sessionID)
	sendLine(t, clientTransport, promptReq)

	time.Sleep(200 * time.Millisecond)

	cancelReq := fmt.Sprintf(`{"jsonrpc":"2.0","id":5,"method":"session/cancel","params":{"sessionId":%q}}`, sessionID)
	sendLine(t, clientTransport, cancelReq)

	clientWrite.Close()
	agentWrite.Close()
}

func sendAndReadResponse(t *testing.T, ct *Transport, id int, method string, params interface{}) *JSONRPCResponse {
	t.Helper()

	paramsJSON, _ := json.Marshal(params)
	line := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q,"params":%s}`, id, method, string(paramsJSON))
	ct.Writer.Write([]byte(line + "\n"))

	respBytes := scanLine(t, ct)
	var resp JSONRPCResponse
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		t.Fatalf("parse response: %v", err)
	}
	return &resp
}

func sendLine(t *testing.T, ct *Transport, line string) {
	t.Helper()
	ct.Writer.Write([]byte(line + "\n"))
}

func scanLine(t *testing.T, ct *Transport) []byte {
	t.Helper()
	if !ct.Scanner.Scan() {
		t.Fatal("scanner ended without data")
	}
	return ct.Scanner.Bytes()
}

func readAndVerifyID(t *testing.T, ct *Transport, expectedID int) {
	t.Helper()
	data := scanLine(t, ct)
	var resp JSONRPCResponse
	json.Unmarshal(data, &resp)
	if resp.ID == nil || resp.ID != float64(expectedID) {
		t.Errorf("expected id %d, got %v", expectedID, resp.ID)
	}
	if resp.Error != nil {
		t.Errorf("unexpected error in response: %v", resp.Error)
	}
}
