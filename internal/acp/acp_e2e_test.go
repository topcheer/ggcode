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
