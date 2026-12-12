package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

func TestTransportReadMessage(t *testing.T) {
	input := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1}}
{"jsonrpc":"2.0","id":2,"method":"session/new","params":{"cwd":"/tmp"}}
`
	transport := NewTransport(strings.NewReader(input), io.Discard)

	req, err := transport.ReadMessage()
	if err != nil {
		t.Fatalf("ReadMessage() error: %v", err)
	}
	if req.Method != "initialize" {
		t.Errorf("expected method 'initialize', got %q", req.Method)
	}
	if req.ID == nil || req.ID != float64(1) {
		t.Errorf("expected id 1, got %v", req.ID)
	}

	req, err = transport.ReadMessage()
	if err != nil {
		t.Fatalf("ReadMessage() error: %v", err)
	}
	if req.Method != "session/new" {
		t.Errorf("expected method 'session/new', got %q", req.Method)
	}

	_, err = transport.ReadMessage()
	if err != io.EOF {
		t.Errorf("expected io.EOF after stream end, got %v", err)
	}
}

func TestTransportReadMessageEmptyLines(t *testing.T) {
	input := "\n\n{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"test\"}\n\n"
	transport := NewTransport(strings.NewReader(input), io.Discard)

	var req *JSONRPCRequest
	var err error
	for {
		req, err = transport.ReadMessage()
		if err != nil {
			t.Fatalf("ReadMessage() error: %v", err)
		}
		if req != nil {
			break
		}
	}
	if req.Method != "test" {
		t.Errorf("expected method 'test', got %q", req.Method)
	}
}

func TestTransportWriteResponse(t *testing.T) {
	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)

	err := transport.WriteResponse(1, map[string]string{"status": "ok"})
	if err != nil {
		t.Fatalf("WriteResponse() error: %v", err)
	}

	var resp JSONRPCResponse
	if err := json.Unmarshal(buf.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.JSONRPC != "2.0" {
		t.Errorf("expected jsonrpc '2.0', got %q", resp.JSONRPC)
	}
	if resp.ID == nil || resp.ID != float64(1) {
		t.Errorf("expected id 1, got %v", resp.ID)
	}
	if resp.Error != nil {
		t.Errorf("expected no error, got %v", resp.Error)
	}
}

func TestTransportWriteError(t *testing.T) {
	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)

	err := transport.WriteError(1, ErrCodeMethodNotFound, "method not found: foo")
	if err != nil {
		t.Fatalf("WriteError() error: %v", err)
	}

	var resp JSONRPCResponse
	if err := json.Unmarshal(buf.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.Error == nil {
		t.Fatal("expected error in response")
	}
	if resp.Error.Code != ErrCodeMethodNotFound {
		t.Errorf("expected error code %d, got %d", ErrCodeMethodNotFound, resp.Error.Code)
	}
}

type zzSyncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *zzSyncBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *zzSyncBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

func (w *zzSyncBuffer) ReadString(delim byte) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.ReadString(delim)
}

func zzWaitLine(t *testing.T, buf *zzSyncBuffer) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if s := buf.String(); strings.HasSuffix(s, "\n") {
			return s
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("async outbound writer did not flush within 2s")
	return ""
}

func zzWaitReadLine(t *testing.T, buf *zzSyncBuffer) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if s := buf.String(); strings.Contains(s, "\n") {
			line, _ := buf.ReadString('\n')
			return line
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("async outbound writer did not flush within 2s")
	return ""
}

func TestTransportWriteNotification(t *testing.T) {
	buf := &zzSyncBuffer{}
	transport := NewTransport(strings.NewReader(""), buf)

	err := transport.WriteNotification("session/update", map[string]string{"sessionId": "abc"})
	if err != nil {
		t.Fatalf("WriteNotification() error: %v", err)
	}

	line := zzWaitLine(t, buf)
	if !strings.HasSuffix(line, "\n") {
		t.Error("notification should end with newline")
	}

	var notif map[string]interface{}
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &notif); err != nil {
		t.Fatalf("unmarshal notification: %v", err)
	}
	if notif["method"] != "session/update" {
		t.Errorf("expected method 'session/update', got %v", notif["method"])
	}
	if _, hasID := notif["id"]; hasID {
		t.Error("notification should not have id field")
	}
}

func TestTransportWriteResponseEndsWithNewline(t *testing.T) {
	buf := &zzSyncBuffer{}
	transport := NewTransport(strings.NewReader(""), buf)

	_ = transport.WriteResponse(1, "ok")
	output := zzWaitLine(t, buf)
	if !strings.HasSuffix(output, "\n") {
		t.Error("response should end with newline")
	}
	trimmed := strings.TrimSuffix(output, "\n")
	if strings.Contains(trimmed, "\n") {
		t.Error("response should not contain embedded newlines")
	}
}

func TestNewSession(t *testing.T) {
	session := NewSession("/tmp/test", nil)
	if session.ID == "" {
		t.Error("session ID should not be empty")
	}
	if session.CWD != "/tmp/test" {
		t.Errorf("expected CWD '/tmp/test', got %q", session.CWD)
	}
	if session.CreatedAt.IsZero() {
		t.Error("CreatedAt should be set")
	}
}

func TestNewSessionUniqueIDs(t *testing.T) {
	s1 := NewSession("/tmp", nil)
	s2 := NewSession("/tmp", nil)
	if s1.ID == s2.ID {
		t.Error("session IDs should be unique")
	}
}

func TestSessionAddMessage(t *testing.T) {
	session := NewSession("/tmp", nil)
	content := []ContentBlock{{Type: "text", Text: "hello"}}
	session.AddMessage("user", content)

	msgs := session.Messages()
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %d", len(msgs))
	}
	if msgs[0].Role != "user" {
		t.Errorf("expected role 'user', got %q", msgs[0].Role)
	}
	if msgs[0].Content[0].Text != "hello" {
		t.Errorf("expected text 'hello', got %q", msgs[0].Content[0].Text)
	}
}

func TestSessionCancel(t *testing.T) {
	session := NewSession("/tmp", nil)
	cancelled := false
	session.SetCancel(func() {
		cancelled = true
	})
	session.DoCancel()
	if !cancelled {
		t.Error("cancel function should have been called")
	}
}

func TestSessionCancelNil(t *testing.T) {
	session := NewSession("/tmp", nil)
	session.DoCancel()
}

func TestACPToProviderContent(t *testing.T) {
	blocks := []ContentBlock{
		{Type: "text", Text: "hello"},
		{Type: "image", ImageMIME: "image/png", ImageData: "base64data"},
	}
	result := acpToProviderContent(blocks)
	if len(result) != 2 {
		t.Fatalf("expected 2 blocks, got %d", len(result))
	}
	if result[0].Type != "text" || result[0].Text != "hello" {
		t.Errorf("first block should be text 'hello'")
	}
	if result[1].Type != "image" || result[1].ImageMIME != "image/png" {
		t.Errorf("second block should be image/png")
	}
}

func TestACPToProviderContentEmpty(t *testing.T) {
	result := acpToProviderContent(nil)
	if len(result) != 0 {
		t.Errorf("expected 0 blocks, got %d", len(result))
	}
}

func TestPermissionRequestTypes(t *testing.T) {
	req := ToolCallUpdate{
		Title: "Write test file",
		Kind:  ToolKindEdit,
		Locations: []ToolCallLocation{
			{Path: "/tmp/test.txt"},
		},
	}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded ToolCallUpdate
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded.Title != "Write test file" {
		t.Errorf("expected title 'Write test file', got %q", decoded.Title)
	}
	if len(decoded.Locations) != 1 || decoded.Locations[0].Path != "/tmp/test.txt" {
		t.Errorf("expected location '/tmp/test.txt', got %+v", decoded.Locations)
	}
}

func TestClientCapabilitiesFS(t *testing.T) {
	caps := ClientCapabilities{
		FS: &FSCapability{
			ReadTextFile:  true,
			WriteTextFile: false,
		},
	}
	if !caps.FS.ReadTextFile {
		t.Error("expected ReadTextFile to be true")
	}
	if caps.FS.WriteTextFile {
		t.Error("expected WriteTextFile to be false")
	}
}

func TestClientCapabilitiesTerminal(t *testing.T) {
	caps := ClientCapabilities{
		Terminal: true,
	}
	if !caps.Terminal {
		t.Error("expected Terminal to be true")
	}
}

func TestFSReadTextFileParams(t *testing.T) {
	params := FSReadTextFileParams{Path: "/some/file.go"}
	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(data), `"path"`) {
		t.Error("expected 'path' in JSON")
	}
}

func TestSessionSaveLoad(t *testing.T) {
	dir := t.TempDir()

	session := NewSession("/tmp/test", []MCPServer{
		{Name: "test-mcp", Command: "echo"},
	})
	session.AddMessage("user", []ContentBlock{{Type: "text", Text: "hello"}})
	session.AddMessage("assistant", []ContentBlock{{Type: "text", Text: "world"}})

	if err := session.Save(dir); err != nil {
		t.Fatalf("Save() error: %v", err)
	}

	loaded, err := LoadSession(dir, session.ID)
	if err != nil {
		t.Fatalf("LoadSession() error: %v", err)
	}
	if loaded.ID != session.ID {
		t.Errorf("expected ID %q, got %q", session.ID, loaded.ID)
	}
	if loaded.CWD != "/tmp/test" {
		t.Errorf("expected CWD '/tmp/test', got %q", loaded.CWD)
	}
	msgs := loaded.Messages()
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(msgs))
	}
	if msgs[0].Role != "user" || msgs[0].Content[0].Text != "hello" {
		t.Errorf("first message mismatch")
	}
	if msgs[1].Role != "assistant" || msgs[1].Content[0].Text != "world" {
		t.Errorf("second message mismatch")
	}
}

func TestSessionLoadNonexistent(t *testing.T) {
	dir := t.TempDir()
	_, err := LoadSession(dir, "nonexistent")
	if err == nil {
		t.Error("expected error loading nonexistent session")
	}
}

func TestSessionDataJSON(t *testing.T) {
	data := SessionData{
		ID:        "test-id",
		CWD:       "/tmp",
		CreatedAt: time.Now(),
		Messages: []Message{
			{Role: "user", Content: []ContentBlock{{Type: "text", Text: "test"}}},
		},
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded SessionData
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded.ID != "test-id" {
		t.Errorf("expected ID 'test-id', got %q", decoded.ID)
	}
}

func TestACPMCPServerToConfig(t *testing.T) {
	srv := MCPServer{
		Name:    "test-server",
		Command: "node",
		Args:    []string{"server.js"},
		Env:     []EnvVariable{{Name: "KEY", Value: "val"}},
	}
	cfg := acpMCPServerToConfig(srv)
	if cfg.Name != "test-server" {
		t.Errorf("expected name 'test-server', got %q", cfg.Name)
	}
	if cfg.Command != "node" {
		t.Errorf("expected command 'node', got %q", cfg.Command)
	}
	if cfg.Env["KEY"] != "val" {
		t.Errorf("expected env KEY=val, got %q", cfg.Env["KEY"])
	}
}

func TestACPMCPServerHTTP(t *testing.T) {
	srv := MCPServer{
		Name:    "remote-server",
		Type:    "http",
		URL:     "http://localhost:8080/mcp",
		Headers: []HTTPHeader{{Name: "Authorization", Value: "Bearer token"}},
	}
	cfg := acpMCPServerToConfig(srv)
	if cfg.Type != "http" {
		t.Errorf("expected type 'http', got %q", cfg.Type)
	}
	if cfg.URL != "http://localhost:8080/mcp" {
		t.Errorf("expected URL 'http://localhost:8080/mcp', got %q", cfg.URL)
	}
}

func TestTransportReadAnyMessageRequest(t *testing.T) {
	input := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}` + "\n"
	transport := NewTransport(strings.NewReader(input), io.Discard)

	req, resp, err := transport.ReadAnyMessage()
	if err != nil {
		t.Fatalf("ReadAnyMessage() error: %v", err)
	}
	if resp != nil {
		t.Error("expected nil response for request message")
	}
	if req == nil {
		t.Fatal("expected non-nil request")
	}
	if req.Method != "initialize" {
		t.Errorf("expected method 'initialize', got %q", req.Method)
	}
}

func TestTransportReadAnyMessageResponse(t *testing.T) {
	input := `{"jsonrpc":"2.0","id":1,"result":{"approved":true}}` + "\n"
	transport := NewTransport(strings.NewReader(input), io.Discard)

	req, resp, err := transport.ReadAnyMessage()
	if err != nil {
		t.Fatalf("ReadAnyMessage() error: %v", err)
	}
	if req != nil {
		t.Error("expected nil request for response message")
	}
	if resp == nil {
		t.Fatal("expected non-nil response")
	}
	if resp.ID == nil || resp.ID != float64(1) {
		t.Errorf("expected id 1, got %v", resp.ID)
	}
	if resp.Error != nil {
		t.Errorf("expected no error, got %v", resp.Error)
	}
}

func TestTransportReadAnyMessageEmptyLine(t *testing.T) {
	input := "\n\n"
	transport := NewTransport(strings.NewReader(input), io.Discard)

	req, resp, err := transport.ReadAnyMessage()
	if err != nil {
		t.Fatalf("ReadAnyMessage() error: %v", err)
	}
	if req != nil || resp != nil {
		t.Error("expected both nil for empty line")
	}
}

func TestTransportSendRequest(t *testing.T) {
	pr, pw := io.Pipe()
	transport := NewTransport(pr, pw)

	go func() {
		defer pw.Close()
		req, err := transport.ReadMessage()
		if err != nil {
			return
		}
		resp := `{"jsonrpc":"2.0","id":` + strings.Trim(string(mustMarshal(req.ID)), `"`) + `,"result":{"approved":true}}` + "\n"
		pw.Write([]byte(resp))
	}()

}

func TestToolCallUpdateJSON(t *testing.T) {
	update := ToolCallUpdate{
		ToolCallID: "call-123",
		Title:      "read_file",
		Kind:       "read",
		Status:     "running",
		RawInput:   json.RawMessage(`{"path":"/tmp/test.go"}`),
	}
	data, err := json.Marshal(update)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded ToolCallUpdate
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded.ToolCallID != "call-123" {
		t.Errorf("expected ToolCallID 'call-123', got %q", decoded.ToolCallID)
	}
	if decoded.Kind != "read" {
		t.Errorf("expected Kind 'read', got %q", decoded.Kind)
	}
	if decoded.Status != "running" {
		t.Errorf("expected Status 'running', got %q", decoded.Status)
	}
}

func TestSessionUpdateWithToolCall(t *testing.T) {
	update := SessionUpdate{
		Type:       "tool_call",
		ToolCallID: "call-456",
		Title:      "write_file",
		Kind:       "edit",
		Status:     "pending",
	}
	data, err := json.Marshal(update)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded SessionUpdate
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded.Type != "tool_call" {
		t.Errorf("expected type 'tool_call', got %q", decoded.Type)
	}
	if decoded.ToolCallID != "call-456" {
		t.Errorf("expected ToolCallID 'call-456', got %q", decoded.ToolCallID)
	}
	if decoded.Kind != "edit" {
		t.Errorf("expected Kind 'edit', got %q", decoded.Kind)
	}
}

func TestToolKind(t *testing.T) {
	tests := []struct {
		toolName string
		want     string
	}{
		// Every value here must be one the ACP schema defines: anything else
		// makes a standard client drop the tool_call update (#6009).
		{"read_file", "read"},
		{"list_directory", "read"},
		{"search_files", "search"},
		{"glob", "search"},
		{"grep", "search"},
		{"git_status", "read"},
		{"write_file", "edit"},
		{"edit_file", "edit"},
		{"run_command", "execute"},
		{"web_fetch", "fetch"},
		{"ask_user", "execute"},
		{"some_mcp_tool", "execute"},
	}
	for _, tt := range tests {
		got := toolKind(tt.toolName)
		if got != tt.want {
			t.Errorf("toolKind(%q) = %q, want %q", tt.toolName, got, tt.want)
		}
	}
}

func TestAgentLoopSetMode(t *testing.T) {
	cfg := &config.Config{MaxIterations: 10}
	registry := tool.NewRegistry()
	session := NewSession("/tmp", nil)
	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)

	al := NewAgentLoop(cfg, registry, transport, session, ClientCapabilities{}, nil)
	if al.Mode() != "supervised" {
		t.Errorf("expected default mode 'supervised', got %q", al.Mode())
	}

	if err := al.SetMode("bypass"); err != nil {
		t.Fatalf("SetMode(bypass): %v", err)
	}
	if al.Mode() != "bypass" {
		t.Errorf("expected mode 'bypass' after SetMode, got %q", al.Mode())
	}
	if got := al.policy.Mode(); got != permission.BypassMode {
		t.Errorf("expected the session policy to follow into bypass, got %v", got)
	}

	// Legacy aliases are accepted and stored in canonical form.
	for alias, canonical := range map[string]string{"autopilot": "bypass", "auto": "supervised"} {
		if err := al.SetMode(alias); err != nil {
			t.Fatalf("SetMode(%s): %v", alias, err)
		}
		if al.Mode() != canonical {
			t.Errorf("expected mode %q after SetMode(%s), got %q", canonical, alias, al.Mode())
		}
	}

	if err := al.SetMode("supervised"); err != nil {
		t.Fatalf("SetMode(supervised): %v", err)
	}
	if al.Mode() != "supervised" {
		t.Errorf("expected mode 'supervised' after SetMode, got %q", al.Mode())
	}

	// A mode the user cannot switch to is rejected and changes nothing.
	if err := al.SetMode("plan"); err == nil {
		t.Error("expected an error for a mode that is not switchable")
	}
	if al.Mode() != "supervised" {
		t.Errorf("a rejected SetMode must not change the mode, got %q", al.Mode())
	}
}

func TestSessionWithMCPManager(t *testing.T) {
	session := NewSession("/tmp", nil)
	if session.mcpManager != nil {
		t.Error("expected nil mcpManager initially")
	}
}

func TestHandlerSessionNew(t *testing.T) {
	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)
	cfg := &config.Config{}
	registry := tool.NewRegistry()
	h := NewHandler(cfg, registry, transport, nil)
	h.initialized = true

	params := SessionNewParams{CWD: "/tmp"}
	paramsJSON, _ := json.Marshal(params)
	result, err := h.handleSessionNew(paramsJSON)
	if err != nil {
		t.Fatalf("handleSessionNew error: %v", err)
	}
	newResult, ok := result.(SessionNewResult)
	if !ok {
		t.Fatal("expected SessionNewResult")
	}
	if newResult.SessionID == "" {
		t.Error("expected non-empty session ID")
	}
}

func TestHandlerSessionCancelNotFound(t *testing.T) {
	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)
	cfg := &config.Config{}
	registry := tool.NewRegistry()
	h := NewHandler(cfg, registry, transport, nil)
	h.initialized = true

	params := SessionCancelParams{SessionID: "nonexistent"}
	paramsJSON, _ := json.Marshal(params)
	_, err := h.handleSessionCancel(paramsJSON)
	if err == nil {
		t.Error("expected error for nonexistent session")
	}
}

func TestHandlerSessionSetMode(t *testing.T) {
	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)
	cfg := &config.Config{}
	registry := tool.NewRegistry()
	h := NewHandler(cfg, registry, transport, nil)
	h.initialized = true

	newParams := SessionNewParams{CWD: t.TempDir()}
	newParamsJSON, _ := json.Marshal(newParams)
	newResult, err := h.handleSessionNew(newParamsJSON)
	if err != nil {
		t.Fatalf("handleSessionNew error: %v", err)
	}
	sessionID := newResult.(SessionNewResult).SessionID

	modeParams := SessionSetModeParams{SessionID: sessionID, ModeID: "bypass"}
	modeParamsJSON, _ := json.Marshal(modeParams)
	_, err = h.handleSessionSetMode(modeParamsJSON)
	if err != nil {
		t.Fatalf("handleSessionSetMode error: %v", err)
	}
}

func TestTransportReadAnyMessageRawResult(t *testing.T) {
	input := `{"jsonrpc":"2.0","id":1,"result":{"approved":true,"reason":"ok"}}` + "\n"
	transport := NewTransport(strings.NewReader(input), io.Discard)

	_, resp, err := transport.ReadAnyMessage()
	if err != nil {
		t.Fatalf("ReadAnyMessage() error: %v", err)
	}
	if resp == nil {
		t.Fatal("expected non-nil response")
	}
	if resp.RawResult == nil {
		t.Fatal("expected RawResult to be preserved")
	}
	var result struct {
		Approved bool   `json:"approved"`
		Reason   string `json:"reason"`
	}
	if err := json.Unmarshal(resp.RawResult, &result); err != nil {
		t.Fatalf("unmarshal RawResult: %v", err)
	}
	if !result.Approved {
		t.Error("expected Approved true")
	}
	if result.Reason != "ok" {
		t.Errorf("expected Reason 'ok', got %q", result.Reason)
	}
}

func mustMarshal(v interface{}) []byte {
	data, _ := json.Marshal(v)
	return data
}

func TestHandlerSessionClose(t *testing.T) {
	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)
	cfg := &config.Config{}
	registry := tool.NewRegistry()
	h := NewHandler(cfg, registry, transport, nil)
	h.initialized = true

	newParams := SessionNewParams{CWD: t.TempDir()}
	newParamsJSON, _ := json.Marshal(newParams)
	newResult, newErr := h.handleSessionNew(newParamsJSON)
	if newErr != nil {
		t.Fatalf("handleSessionNew error: %v", newErr)
	}
	sessionID := newResult.(SessionNewResult).SessionID

	closeParams := CloseSessionRequest{SessionID: sessionID}
	closeParamsJSON, _ := json.Marshal(closeParams)
	result, err := h.handleSessionClose(closeParamsJSON)
	if err != nil {
		t.Fatalf("handleSessionClose error: %v", err)
	}
	if _, ok := result.(CloseSessionResponse); !ok {
		t.Error("expected CloseSessionResponse")
	}

	h.sessionsMu.RLock()
	_, exists := h.sessions[sessionID]
	h.sessionsMu.RUnlock()
	if exists {
		t.Error("session should be removed after close")
	}

	// Closing a session that does not exist succeeds (ACP "Errors").
	closeParams2 := CloseSessionRequest{SessionID: "nonexistent"}
	closeParamsJSON2, _ := json.Marshal(closeParams2)
	if _, err = h.handleSessionClose(closeParamsJSON2); err != nil {
		t.Errorf("closing a session that does not exist should succeed, got %v", err)
	}
}

func TestHandlerSessionList(t *testing.T) {
	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)
	cfg := &config.Config{}
	registry := tool.NewRegistry()
	h := NewHandler(cfg, registry, transport, nil)
	h.initialized = true

	for _, cwd := range []string{"/tmp/a", "/tmp/b"} {
		params := SessionNewParams{CWD: cwd}
		paramsJSON, _ := json.Marshal(params)
		h.handleSessionNew(paramsJSON)
	}

	listParams := ListSessionsRequest{}
	listParamsJSON, _ := json.Marshal(listParams)
	result, err := h.handleSessionList(listParamsJSON)
	if err != nil {
		t.Fatalf("handleSessionList error: %v", err)
	}
	listResult, ok := result.(ListSessionsResponse)
	if !ok {
		t.Fatal("expected ListSessionsResponse")
	}
	if listResult.Sessions == nil {
		t.Error("Sessions should be non-nil slice")
	}
}

func TestHandlerSessionSetConfigOption(t *testing.T) {
	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)
	cfg := &config.Config{}
	registry := tool.NewRegistry()
	h := NewHandler(cfg, registry, transport, nil)
	h.initialized = true

	newParams := SessionNewParams{CWD: t.TempDir()}
	newParamsJSON, _ := json.Marshal(newParams)
	newResult, err := h.handleSessionNew(newParamsJSON)
	if err != nil {
		t.Fatalf("handleSessionNew error: %v", err)
	}
	sessionID := newResult.(SessionNewResult).SessionID

	configParams := SetSessionConfigOptionRequest{
		SessionID: sessionID,
		ConfigID:  "mode",
		Value:     "auto",
	}
	configParamsJSON, _ := json.Marshal(configParams)
	result, err := h.handleSetConfigOption(configParamsJSON)
	if err != nil {
		t.Fatalf("handleSetConfigOption error: %v", err)
	}
	configResult, ok := result.(SetSessionConfigOptionResponse)
	if !ok {
		t.Fatal("expected SetSessionConfigOptionResponse")
	}
	found := false
	for _, opt := range configResult.ConfigOptions {
		// "auto" is a legacy alias: it is accepted and answered in canonical form.
		if opt.ID == "mode" && opt.CurrentValue == "supervised" {
			found = true
		}
	}
	if !found {
		t.Error("expected mode config option with currentValue 'supervised'")
	}
}

func TestSessionModeStateJSON(t *testing.T) {
	state := SessionModeState{CurrentModeID: "supervised", AvailableModes: availableSessionModes()}
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	// The keys are the ACP schema's: currentModeId / availableModes.
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal to map: %v", err)
	}
	if _, ok := raw["currentModeId"]; !ok {
		t.Errorf("expected key currentModeId, got %s", data)
	}
	if _, ok := raw["availableModes"]; !ok {
		t.Errorf("expected key availableModes, got %s", data)
	}
	for _, legacy := range []string{"modes", "current"} {
		if _, ok := raw[legacy]; ok {
			t.Errorf("did not expect pre-conformance key %q, got %s", legacy, data)
		}
	}

	var decoded SessionModeState
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(decoded.AvailableModes) != 2 {
		t.Errorf("expected 2 modes (supervised, bypass), got %d", len(decoded.AvailableModes))
	}
	if decoded.CurrentModeID != "supervised" {
		t.Errorf("expected current 'supervised', got %q", decoded.CurrentModeID)
	}
	for _, m := range decoded.AvailableModes {
		if m.ID == "" {
			t.Error("mode ID should not be empty")
		}
		if m.Name == "" {
			t.Error("mode Name should not be empty")
		}
	}
}

func TestPermissionOptionJSON(t *testing.T) {
	opts := []PermissionOption{
		{OptionID: "allow", Name: "Allow", Kind: PermissionOptionAllowOnce},
		{OptionID: "reject", Name: "Reject", Kind: PermissionOptionRejectOnce},
	}
	data, err := json.Marshal(opts)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded []PermissionOption
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(decoded) != 2 {
		t.Fatalf("expected 2 options, got %d", len(decoded))
	}
	if decoded[0].OptionID != "allow" {
		t.Errorf("expected optionId 'allow', got %q", decoded[0].OptionID)
	}
	if decoded[0].Kind != PermissionOptionAllowOnce {
		t.Errorf("expected kind 'allow_once', got %q", decoded[0].Kind)
	}
}

func TestRequestPermissionOutcomeJSON(t *testing.T) {
	outcome := RequestPermissionOutcome{
		Outcome: "selected",
		SelectedOption: &SelectedPermissionOutcome{
			OptionID: "allow",
		},
	}
	data, err := json.Marshal(outcome)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(data) != `{"outcome":"selected","optionId":"allow"}` {
		t.Fatalf("expected flat selected outcome JSON, got %s", string(data))
	}
	var decoded RequestPermissionOutcome
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded.Outcome != "selected" {
		t.Errorf("expected outcome 'selected', got %q", decoded.Outcome)
	}
	if decoded.SelectedOption == nil || decoded.SelectedOption.OptionID != "allow" {
		t.Error("expected selectedOption with optionId 'allow'")
	}

	outcome2 := RequestPermissionOutcome{Outcome: "cancelled"}
	data2, _ := json.Marshal(outcome2)
	var decoded2 RequestPermissionOutcome
	json.Unmarshal(data2, &decoded2)
	if decoded2.Outcome != "cancelled" {
		t.Errorf("expected outcome 'cancelled', got %q", decoded2.Outcome)
	}
	if decoded2.SelectedOption != nil {
		t.Error("expected nil SelectedOption for cancelled outcome")
	}

	var legacyDecoded RequestPermissionOutcome
	if err := json.Unmarshal([]byte(`{"outcome":"selected","selectedOption":{"optionId":"allow"}}`), &legacyDecoded); err != nil {
		t.Fatalf("unmarshal legacy selected outcome: %v", err)
	}
	if legacyDecoded.SelectedOption == nil || legacyDecoded.SelectedOption.OptionID != "allow" {
		t.Fatal("expected legacy nested selectedOption to decode")
	}
}

func TestSessionConfigOptionJSON(t *testing.T) {
	opts := (&Handler{}).configOptionsFor(NewSession("/tmp", nil))
	data, err := json.Marshal(opts)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	// Each choice is the schema's {value, name}: `value` is what
	// session/set_config_option sends back.
	var raw []map[string]interface{}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal to maps: %v", err)
	}
	choices, _ := raw[0]["options"].([]interface{})
	if len(choices) != 2 {
		t.Fatalf("expected 2 mode choices, got %v", raw[0]["options"])
	}
	for _, c := range choices {
		choice, ok := c.(map[string]interface{})
		if !ok {
			t.Fatalf("expected an object for a mode choice, got %T", c)
		}
		if choice["value"] == "" || choice["name"] == "" {
			t.Errorf("expected a select option with value and name, got %v", choice)
		}
		if _, ok := choice["id"]; ok {
			t.Errorf("did not expect pre-conformance key \"id\", got %v", choice)
		}
	}

	var decoded []SessionConfigOption
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(decoded) == 0 {
		t.Fatal("expected at least one config option")
	}
	modeOpt := decoded[0]
	if modeOpt.Type != "select" {
		t.Errorf("expected type 'select', got %q", modeOpt.Type)
	}
	if modeOpt.ID != "mode" {
		t.Errorf("expected ID 'mode', got %q", modeOpt.ID)
	}
	if modeOpt.Category != "mode" {
		t.Errorf("expected category 'mode', got %q", modeOpt.Category)
	}
	if modeOpt.CurrentValue != "supervised" {
		t.Errorf("expected currentValue 'supervised', got %q", modeOpt.CurrentValue)
	}
}

func TestStopReasonJSON(t *testing.T) {
	resp := PromptResponse{StopReason: StopReasonEndTurn}
	data, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded PromptResponse
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded.StopReason != StopReasonEndTurn {
		t.Errorf("expected stopReason 'end_turn', got %q", decoded.StopReason)
	}
}

func TestInitializeResponseSessionCapabilities(t *testing.T) {
	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)
	cfg := &config.Config{}
	registry := tool.NewRegistry()
	h := NewHandler(cfg, registry, transport, nil)

	params := InitializeParams{
		ProtocolVersion:    ProtocolVersion,
		ClientCapabilities: ClientCapabilities{},
	}
	paramsJSON, _ := json.Marshal(params)
	result, err := h.handleInitialize(paramsJSON)
	if err != nil {
		t.Fatalf("handleInitialize error: %v", err)
	}
	initResult, ok := result.(InitializeResult)
	if !ok {
		t.Fatal("expected InitializeResult")
	}
	if initResult.ProtocolVersion != ProtocolVersion {
		t.Errorf("expected protocol version %d, got %d", ProtocolVersion, initResult.ProtocolVersion)
	}
	if initResult.AgentCapabilities.SessionCapabilities == nil {
		t.Fatal("expected SessionCapabilities to be set")
	}
	if initResult.AgentCapabilities.SessionCapabilities.Close == nil {
		t.Error("expected Close capability")
	}
	if initResult.AgentCapabilities.SessionCapabilities.List == nil {
		t.Error("expected List capability")
	}
	if initResult.AgentCapabilities.SessionCapabilities.Resume == nil {
		t.Error("expected Resume capability")
	}
}

func TestSessionNewReturnsModesAndConfig(t *testing.T) {
	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)
	cfg := &config.Config{}
	registry := tool.NewRegistry()
	h := NewHandler(cfg, registry, transport, nil)
	h.initialized = true

	params := SessionNewParams{CWD: "/tmp"}
	paramsJSON, _ := json.Marshal(params)
	result, err := h.handleSessionNew(paramsJSON)
	if err != nil {
		t.Fatalf("handleSessionNew error: %v", err)
	}
	newResult := result.(SessionNewResult)
	if newResult.SessionID == "" {
		t.Error("expected non-empty session ID")
	}
	if newResult.Modes == nil {
		t.Error("expected Modes to be set")
	}
	if len(newResult.Modes.AvailableModes) != 2 {
		t.Errorf("expected 2 modes (supervised, bypass), got %d", len(newResult.Modes.AvailableModes))
	}
	if newResult.Modes.CurrentModeID != "supervised" {
		t.Errorf("expected current mode 'supervised', got %q", newResult.Modes.CurrentModeID)
	}
	if len(newResult.ConfigOptions) == 0 {
		t.Error("expected ConfigOptions to be set")
	}
}

func TestPlanEntryJSON(t *testing.T) {
	plan := Plan{
		Entries: []PlanEntry{
			{Content: "Read file", Priority: PlanEntryPriorityHigh, Status: PlanEntryStatusCompleted},
			{Content: "Edit file", Priority: PlanEntryPriorityMedium, Status: PlanEntryStatusInProgress},
			{Content: "Test", Priority: PlanEntryPriorityLow, Status: PlanEntryStatusPending},
		},
	}
	data, err := json.Marshal(plan)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded Plan
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(decoded.Entries) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(decoded.Entries))
	}
	if decoded.Entries[0].Priority != PlanEntryPriorityHigh {
		t.Errorf("expected high priority, got %q", decoded.Entries[0].Priority)
	}
	if decoded.Entries[1].Status != PlanEntryStatusInProgress {
		t.Errorf("expected in_progress status, got %q", decoded.Entries[1].Status)
	}
}

func TestDiffJSON(t *testing.T) {
	diff := Diff{
		Path:    "/tmp/test.go",
		OldText: "old code",
		NewText: "new code",
	}
	data, err := json.Marshal(diff)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded Diff
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded.Path != "/tmp/test.go" {
		t.Errorf("expected path '/tmp/test.go', got %q", decoded.Path)
	}
	if decoded.OldText != "old code" {
		t.Errorf("expected oldText 'old code', got %q", decoded.OldText)
	}
}

func TestContentBlockResourceLink(t *testing.T) {
	block := ContentBlock{
		Type: "resource_link",
		URI:  "file:///tmp/test.go",
	}
	data, err := json.Marshal(block)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded ContentBlock
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded.Type != "resource_link" {
		t.Errorf("expected type 'resource_link', got %q", decoded.Type)
	}
	if decoded.URI != "file:///tmp/test.go" {
		t.Errorf("expected URI 'file:///tmp/test.go', got %q", decoded.URI)
	}
}

func TestProtocolVersionConstant(t *testing.T) {
	if ProtocolVersion != 1 {
		t.Errorf("expected ProtocolVersion 1, got %d", ProtocolVersion)
	}
}

func TestValidateCWD(t *testing.T) {
	tests := []struct {
		name    string
		cwd     string
		wantErr bool
	}{
		{"empty", "", true},
		{"root", "/", true},
		{"relative", "some/relative/path", true},
		{"nonexistent", "/nonexistent/dir/xyz", true},
		{"valid tmp", "/tmp", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateCWD(tt.cwd)
			if (err != nil) != tt.wantErr {
				t.Errorf("validateCWD(%q) error = %v, wantErr %v", tt.cwd, err, tt.wantErr)
			}
		})
	}
}

func TestHandlerSessionNewRejectsInvalidCWD(t *testing.T) {
	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)
	cfg := &config.Config{}
	registry := tool.NewRegistry()
	h := NewHandler(cfg, registry, transport, nil)
	h.initialized = true

	tests := []struct {
		name string
		cwd  string
	}{
		{"empty", ""},
		{"root", "/"},
		{"relative", "foo/bar"},
		{"nonexistent", "/nonexistent/dir/xyz"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			params := SessionNewParams{CWD: tt.cwd}
			paramsJSON, _ := json.Marshal(params)
			_, err := h.handleSessionNew(paramsJSON)
			if err == nil {
				t.Errorf("expected error for cwd %q, got nil", tt.cwd)
			}
		})
	}
}

type askUserTestHarness struct {
	agentInput  *io.PipeWriter
	agentOutput *io.PipeReader
	registry    *tool.Registry
	session     *Session
	agentLoop   *AgentLoop
	handler     *Handler
	cancel      context.CancelFunc
}

func readAgentRequest(t *testing.T, reader *io.PipeReader) map[string]interface{} {
	t.Helper()
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)
	if !scanner.Scan() {
		t.Fatal("no request from agent")
	}
	var req map[string]interface{}
	if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}
	return req
}

func writeAgentResponse(t *testing.T, writer *io.PipeWriter, id interface{}, result interface{}) {
	t.Helper()
	data, err := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	})
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	data = append(data, '\n')
	if _, err := writer.Write(data); err != nil {
		t.Fatalf("write response: %v", err)
	}
}

func TestAskUserHandlerSingleChoice(t *testing.T) {
	cr, cw := io.Pipe()
	ar, aw := io.Pipe()

	agentTransport := NewTransport(cr, aw)

	registry := tool.NewRegistry()
	policy := permission.NewConfigPolicyWithMode(nil, nil, permission.AutoMode)
	if err := tool.RegisterBuiltinTools(registry, policy, "/tmp", nil, nil); err != nil {
		t.Fatalf("register: %v", err)
	}

	cfg := &config.Config{MaxIterations: 100}
	session := NewSession("/tmp", nil)
	handler := NewHandler(cfg, registry, agentTransport, nil)
	handler.initialized = true
	handler.sessions["test-session"] = session
	_ = NewAgentLoop(cfg, registry, agentTransport, session, ClientCapabilities{}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go handler.Run(ctx)

	askTool, _ := registry.Get("ask_user")

	done := make(chan tool.AskUserResponse, 1)
	errCh := make(chan error, 1)
	go func() {
		input := json.RawMessage(`{
			"title": "Pick a color",
			"questions": [{
				"id": "q1",
				"title": "Color",
				"prompt": "Pick a color",
				"kind": "single",
				"choices": [
					{"id": "opt_a", "label": "Red"},
					{"id": "opt_b", "label": "Blue"}
				]
			}]
		}`)
		result, err := askTool.Execute(context.Background(), input)
		if err != nil {
			errCh <- err
			return
		}
		if result.IsError {
			errCh <- fmt.Errorf("tool error: %s", result.Content)
			return
		}
		var resp tool.AskUserResponse
		if err := json.Unmarshal([]byte(result.Content), &resp); err != nil {
			errCh <- err
			return
		}
		done <- resp
	}()

	req := readAgentRequest(t, ar)
	if req["method"] != "session/request_permission" {
		t.Fatalf("expected method session/request_permission, got %v", req["method"])
	}
	reqID := req["id"]

	params, _ := req["params"].(map[string]interface{})
	options, _ := params["options"].([]interface{})
	if len(options) != 2 {
		t.Errorf("expected 2 options, got %d", len(options))
	}

	writeAgentResponse(t, cw, reqID, map[string]interface{}{
		"outcome": map[string]interface{}{
			"outcome":  "selected",
			"optionId": "opt_a",
		},
	})

	select {
	case resp := <-done:
		if resp.Status != tool.AskUserStatusSubmitted {
			t.Errorf("status = %q, want %q", resp.Status, tool.AskUserStatusSubmitted)
		}
		if resp.AnsweredCount != 1 {
			t.Errorf("AnsweredCount = %d, want 1", resp.AnsweredCount)
		}
		if len(resp.Answers) != 1 {
			t.Fatalf("Answers = %d, want 1", len(resp.Answers))
		}
		ans := resp.Answers[0]
		if !ans.Answered {
			t.Error("expected Answered=true")
		}
		if len(ans.SelectedChoiceIDs) != 1 || ans.SelectedChoiceIDs[0] != "opt_a" {
			t.Errorf("SelectedChoiceIDs = %v, want [opt_a]", ans.SelectedChoiceIDs)
		}
	case err := <-errCh:
		t.Fatalf("ask_user error: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timeout")
	}
}

func TestAskUserHandlerTextSubmit(t *testing.T) {
	cr, cw := io.Pipe()
	ar, aw := io.Pipe()
	agentTransport := NewTransport(cr, aw)

	registry := tool.NewRegistry()
	policy := permission.NewConfigPolicyWithMode(nil, nil, permission.AutoMode)
	tool.RegisterBuiltinTools(registry, policy, "/tmp", nil, nil)

	cfg := &config.Config{MaxIterations: 100}
	session := NewSession("/tmp", nil)
	handler := NewHandler(cfg, registry, agentTransport, nil)
	handler.initialized = true
	handler.sessions["test-session"] = session
	_ = NewAgentLoop(cfg, registry, agentTransport, session, ClientCapabilities{}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go handler.Run(ctx)

	askTool, _ := registry.Get("ask_user")

	done := make(chan string, 1)
	doneResult := make(chan string, 1)
	go func() {
		input := json.RawMessage(`{
			"title": "Enter name",
			"questions": [{
				"id": "q1",
				"title": "Name",
				"prompt": "Enter your name",
				"kind": "text"
			}]
		}`)
		result, err := askTool.Execute(context.Background(), input)
		if err != nil {
			done <- err.Error()
			return
		}
		if result.IsError {
			done <- result.Content
			return
		}
		doneResult <- result.Content
	}()

	req := readAgentRequest(t, ar)
	reqID := req["id"]

	writeAgentResponse(t, cw, reqID, map[string]interface{}{
		"outcome": map[string]interface{}{
			"outcome":  "selected",
			"optionId": "submit",
		},
	})

	select {
	case errMsg := <-done:
		if !strings.Contains(errMsg, "does not support text input") {
			t.Errorf("expected 'does not support text input' in error, got: %s", errMsg)
		}
	case content := <-doneResult:
		t.Errorf("expected error fallback, got result: %s", content)
	case <-time.After(5 * time.Second):
		t.Fatal("timeout")
	}
}

func TestAskUserHandlerCancelled(t *testing.T) {
	cr, cw := io.Pipe()
	ar, aw := io.Pipe()
	agentTransport := NewTransport(cr, aw)

	registry := tool.NewRegistry()
	policy := permission.NewConfigPolicyWithMode(nil, nil, permission.AutoMode)
	tool.RegisterBuiltinTools(registry, policy, "/tmp", nil, nil)

	cfg := &config.Config{MaxIterations: 100}
	session := NewSession("/tmp", nil)
	handler := NewHandler(cfg, registry, agentTransport, nil)
	handler.initialized = true
	handler.sessions["test-session"] = session
	_ = NewAgentLoop(cfg, registry, agentTransport, session, ClientCapabilities{}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go handler.Run(ctx)

	askTool, _ := registry.Get("ask_user")

	done := make(chan string, 1)
	doneResult := make(chan string, 1)
	go func() {
		input := json.RawMessage(`{
			"title": "Pick",
			"questions": [{
				"id": "q1",
				"title": "Pick",
				"prompt": "Pick one",
				"kind": "single",
				"choices": [{"id": "a", "label": "A"}]
			}]
		}`)
		result, err := askTool.Execute(context.Background(), input)
		if err != nil {
			done <- err.Error()
			return
		}
		if result.IsError {
			done <- result.Content
			return
		}
		doneResult <- result.Content
	}()

	req := readAgentRequest(t, ar)
	reqID := req["id"]

	writeAgentResponse(t, cw, reqID, map[string]interface{}{
		"outcome": map[string]interface{}{
			"outcome": "cancelled",
		},
	})

	select {
	case errMsg := <-done:
		if !strings.Contains(errMsg, "dismissed") {
			t.Errorf("expected 'dismissed' in error, got: %s", errMsg)
		}
	case content := <-doneResult:
		t.Errorf("expected error fallback, got result: %s", content)
	case <-time.After(5 * time.Second):
		t.Fatal("timeout")
	}
}

func TestAskUserHandlerNoHandlerWithoutACP(t *testing.T) {
	registry := tool.NewRegistry()
	policy := permission.NewConfigPolicyWithMode(nil, nil, permission.AutoMode)
	if err := tool.RegisterBuiltinTools(registry, policy, "/tmp", nil, nil); err != nil {
		t.Fatalf("register: %v", err)
	}

	askTool, ok := registry.Get("ask_user")
	if !ok {
		t.Fatal("ask_user not found")
	}

	input := json.RawMessage(`{"questions":[{"id":"q1","title":"Q","prompt":"Q?","kind":"text"}]}`)
	result, err := askTool.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !result.IsError {
		t.Error("expected error result when no handler set")
	}
	if !strings.Contains(result.Content, "interactive") {
		t.Errorf("expected 'interactive' in error, got: %s", result.Content)
	}
}

func TestSessionUpdateToolCallJSON(t *testing.T) {
	update := SessionUpdateParams{
		SessionID: "sess-1",
		Update: SessionUpdate{
			Type:       "tool_call",
			ToolCallID: "call-001",
			Title:      "read_file",
			Kind:       "read",
			Status:     "pending",
			RawInput:   json.RawMessage(`{"path":"/tmp/test.go"}`),
		},
	}
	data, err := json.Marshal(update)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	raw := string(data)
	for _, key := range []string{`"sessionUpdate":"tool_call"`, `"toolCallId":"call-001"`, `"title":"read_file"`, `"kind":"read"`, `"status":"pending"`, `"rawInput"`} {
		if !strings.Contains(raw, key) {
			t.Errorf("JSON missing %q in: %s", key, raw)
		}
	}
	if strings.Contains(raw, `"toolCall":{`) {
		t.Errorf("JSON should not have nested toolCall object: %s", raw)
	}

	var decoded SessionUpdateParams
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded.Update.Type != "tool_call" {
		t.Errorf("Type = %q", decoded.Update.Type)
	}
	if decoded.Update.ToolCallID != "call-001" {
		t.Errorf("ToolCallID = %q", decoded.Update.ToolCallID)
	}
	if decoded.Update.Kind != "read" {
		t.Errorf("Kind = %q", decoded.Update.Kind)
	}
	if decoded.Update.Status != "pending" {
		t.Errorf("Status = %q", decoded.Update.Status)
	}
}

func TestSessionUpdateToolCallUpdateJSON(t *testing.T) {
	update := SessionUpdateParams{
		SessionID: "sess-1",
		Update: SessionUpdate{
			Type:       "tool_call_update",
			ToolCallID: "call-001",
			Title:      "Read /tmp/test.go",
			Status:     "completed",
		},
	}
	data, err := json.Marshal(update)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	raw := string(data)
	if !strings.Contains(raw, `"sessionUpdate":"tool_call_update"`) {
		t.Errorf("missing sessionUpdate type: %s", raw)
	}
	if !strings.Contains(raw, `"title":"Read /tmp/test.go"`) {
		t.Errorf("missing formatted title: %s", raw)
	}
	if !strings.Contains(raw, `"status":"completed"`) {
		t.Errorf("missing status: %s", raw)
	}
	if strings.Contains(raw, `"content"`) {
		t.Errorf("tool_call_update should not have content field: %s", raw)
	}
}

func TestSessionUpdateAgentMessageJSON(t *testing.T) {
	update := SessionUpdateParams{
		SessionID: "sess-1",
		Update: SessionUpdate{
			Type: "agent_message_chunk",
			Content: &ContentBlock{
				Type: "text",
				Text: "Hello!",
			},
		},
	}
	data, err := json.Marshal(update)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	raw := string(data)
	if !strings.Contains(raw, `"content":{"type":"text","text":"Hello!"}`) {
		t.Errorf("content should be single object: %s", raw)
	}
}

func TestSessionUpdateToolCallUpdateWithContentArray(t *testing.T) {
	contentEntries := []ToolCallContentEntry{
		{Type: "content", Content: &ContentBlock{Type: "text", Text: "result text"}},
	}
	update := SessionUpdateParams{
		SessionID: "sess-1",
		Update: SessionUpdate{
			Type:       "tool_call_update",
			ToolCallID: "call-001",
			Status:     "completed",
			Content:    contentEntries,
		},
	}
	data, err := json.Marshal(update)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	raw := string(data)
	if !strings.Contains(raw, `"content":[{"type":"content"`) {
		t.Errorf("content should be array: %s", raw)
	}
}

func TestHandleStreamEventToolCallFormat(t *testing.T) {
	buf := &zzSyncBuffer{}
	transport := NewTransport(strings.NewReader(""), buf)
	registry := tool.NewRegistry()
	cfg := &config.Config{MaxIterations: 100}
	session := NewSession("/tmp", nil)

	al := NewAgentLoop(cfg, registry, transport, session, ClientCapabilities{}, nil)

	err := al.handleStreamEvent(provider.StreamEvent{
		Type: provider.StreamEventToolCallDone,
		Tool: provider.ToolCallDelta{
			ID:        "call-123",
			Name:      "read_file",
			Arguments: json.RawMessage(`{"path":"/tmp/test.go"}`),
		},
	})
	if err != nil {
		t.Fatalf("handleStreamEvent: %v", err)
	}

	line := zzWaitReadLine(t, buf)

	var notif map[string]interface{}
	if err := json.Unmarshal([]byte(line), &notif); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if notif["method"] != "session/update" {
		t.Errorf("method = %v", notif["method"])
	}
	params, _ := notif["params"].(map[string]interface{})
	update, _ := params["update"].(map[string]interface{})
	if update["sessionUpdate"] != "tool_call" {
		t.Errorf("sessionUpdate = %v", update["sessionUpdate"])
	}
	// The title is the label the TUI shows too; the raw tool name says
	// nothing about what is being read (#6009).
	if update["title"] != "Read /tmp/test.go" {
		t.Errorf("title = %v, want 'Read /tmp/test.go'", update["title"])
	}
	if update["kind"] != "read" {
		t.Errorf("kind = %v", update["kind"])
	}
	if update["status"] != "pending" {
		t.Errorf("status = %v", update["status"])
	}
	rawInput, _ := update["rawInput"].(map[string]interface{})
	if rawInput["path"] != "/tmp/test.go" {
		t.Errorf("rawInput = %v, want the call arguments", update["rawInput"])
	}
	locations, _ := update["locations"].([]interface{})
	if len(locations) != 1 || locations[0].(map[string]interface{})["path"] != "/tmp/test.go" {
		t.Errorf("locations = %v, want the file being read", update["locations"])
	}
	// ggcode's own client looks a tool up by raw name, so the name travels in
	// _meta beside the human title.
	meta, _ := update["_meta"].(map[string]interface{})
	ggcode, _ := meta["ggcode"].(map[string]interface{})
	if ggcode["toolName"] != "read_file" {
		t.Errorf("_meta = %v, want ggcode.toolName read_file", update["_meta"])
	}
}

func TestHandleStreamEventToolCallUpdateFormat(t *testing.T) {
	buf := &zzSyncBuffer{}
	transport := NewTransport(strings.NewReader(""), buf)
	registry := tool.NewRegistry()
	cfg := &config.Config{MaxIterations: 100}
	session := NewSession("/tmp", nil)

	al := NewAgentLoop(cfg, registry, transport, session, ClientCapabilities{}, nil)

	err := al.handleStreamEvent(provider.StreamEvent{
		Type: provider.StreamEventToolResult,
		Tool: provider.ToolCallDelta{
			ID:        "call-123",
			Name:      "read_file",
			Arguments: json.RawMessage(`{"path":"/tmp/test.go"}`),
		},
		Result:  "file contents",
		IsError: false,
	})
	if err != nil {
		t.Fatalf("handleStreamEvent: %v", err)
	}

	line := zzWaitReadLine(t, buf)

	var notif map[string]interface{}
	if err := json.Unmarshal([]byte(line), &notif); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	params, _ := notif["params"].(map[string]interface{})
	update, _ := params["update"].(map[string]interface{})
	if update["sessionUpdate"] != "tool_call_update" {
		t.Errorf("sessionUpdate = %v", update["sessionUpdate"])
	}
	if update["title"] != "Read /tmp/test.go" {
		t.Errorf("title = %v, want formatted 'Read /tmp/test.go'", update["title"])
	}
	if update["status"] != "completed" {
		t.Errorf("status = %v", update["status"])
	}
	// Without the output a client can only show that a tool ran, never
	// what it returned (#6009).
	content, _ := update["content"].([]interface{})
	if len(content) != 1 {
		t.Fatalf("content = %v, want one content entry", update["content"])
	}
	entry, _ := content[0].(map[string]interface{})
	text, _ := entry["content"].(map[string]interface{})
	if entry["type"] != "content" || text["text"] != "file contents" {
		t.Errorf("content entry = %v, want the tool output as text", content[0])
	}
	if update["rawOutput"] != "file contents" {
		t.Errorf("rawOutput = %v, want the verbatim output", update["rawOutput"])
	}
}

func TestHandleStreamEventToolCallUpdateFailed(t *testing.T) {
	buf := &zzSyncBuffer{}
	transport := NewTransport(strings.NewReader(""), buf)
	registry := tool.NewRegistry()
	cfg := &config.Config{MaxIterations: 100}
	session := NewSession("/tmp", nil)

	al := NewAgentLoop(cfg, registry, transport, session, ClientCapabilities{}, nil)

	al.handleStreamEvent(provider.StreamEvent{
		Type: provider.StreamEventToolResult,
		Tool: provider.ToolCallDelta{
			ID:        "call-456",
			Name:      "run_command",
			Arguments: json.RawMessage(`{"command":"go test ./..."}`),
		},
		Result:  "exit code 1",
		IsError: true,
	})

	line := zzWaitReadLine(t, buf)
	var notif map[string]interface{}
	json.Unmarshal([]byte(line), &notif)
	params, _ := notif["params"].(map[string]interface{})
	update, _ := params["update"].(map[string]interface{})

	if update["sessionUpdate"] != "tool_call_update" {
		t.Errorf("sessionUpdate = %v", update["sessionUpdate"])
	}
	if update["title"] != "go test ./..." {
		t.Errorf("title = %v, want 'go test ./...'", update["title"])
	}
	if update["status"] != "failed" {
		t.Errorf("status = %v, want 'failed'", update["status"])
	}
}

func TestHandleStreamEventAgentMessage(t *testing.T) {
	buf := &zzSyncBuffer{}
	transport := NewTransport(strings.NewReader(""), buf)
	registry := tool.NewRegistry()
	cfg := &config.Config{MaxIterations: 100}
	session := NewSession("/tmp", nil)

	al := NewAgentLoop(cfg, registry, transport, session, ClientCapabilities{}, nil)

	al.handleStreamEvent(provider.StreamEvent{
		Type: provider.StreamEventText,
		Text: "Hello from the agent!",
	})

	line := zzWaitReadLine(t, buf)
	var notif map[string]interface{}
	json.Unmarshal([]byte(line), &notif)
	params, _ := notif["params"].(map[string]interface{})
	update, _ := params["update"].(map[string]interface{})

	if update["sessionUpdate"] != "agent_message_chunk" {
		t.Errorf("sessionUpdate = %v", update["sessionUpdate"])
	}
	content, _ := update["content"].(map[string]interface{})
	if content["type"] != "text" {
		t.Errorf("content type = %v", content["type"])
	}
	if content["text"] != "Hello from the agent!" {
		t.Errorf("content text = %v", content["text"])
	}
}

func TestSaveSkipsEmptySession(t *testing.T) {
	dir := t.TempDir()
	s := NewSession("/tmp", nil)
	s.SetSaveDir(dir)

	if err := s.Save(dir); err != nil {
		t.Fatalf("Save empty session: %v", err)
	}

	path := filepath.Join(dir, s.ID+".json")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("empty session file should not exist, got err=%v", err)
	}
}

func TestSaveDeletesPreviouslySavedEmptySession(t *testing.T) {
	dir := t.TempDir()
	s := NewSession("/tmp", nil)
	s.SetSaveDir(dir)

	s.AddMessage("user", []ContentBlock{{Type: "text", Text: "hi"}})
	if err := s.Save(dir); err != nil {
		t.Fatalf("Save: %v", err)
	}
	path := filepath.Join(dir, s.ID+".json")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		t.Fatal("session file should exist after first save")
	}

	s2 := &Session{ID: s.ID, CWD: "/tmp", saveDir: dir}
	if err := s2.Save(dir); err != nil {
		t.Fatalf("Save empty: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("empty session file should have been deleted")
	}
}

func TestSaveWithMessages(t *testing.T) {
	dir := t.TempDir()
	s := NewSession("/tmp", nil)
	s.SetSaveDir(dir)

	s.AddMessage("user", []ContentBlock{{Type: "text", Text: "hello"}})
	s.AddMessage("assistant", []ContentBlock{{Type: "text", Text: "world"}})

	if err := s.Save(dir); err != nil {
		t.Fatalf("Save: %v", err)
	}

	path := filepath.Join(dir, s.ID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read session file: %v", err)
	}

	var sd SessionData
	if err := json.Unmarshal(data, &sd); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(sd.Messages) != 2 {
		t.Errorf("expected 2 messages, got %d", len(sd.Messages))
	}
	if sd.Messages[0].Role != "user" {
		t.Errorf("message 0 role = %q", sd.Messages[0].Role)
	}
}

func TestHasMessages(t *testing.T) {
	s := NewSession("/tmp", nil)
	if s.HasMessages() {
		t.Error("new session should not have messages")
	}
	s.AddMessage("user", []ContentBlock{{Type: "text", Text: "hi"}})
	if !s.HasMessages() {
		t.Error("session with message should report HasMessages=true")
	}
}

func TestCleanupEmptySessionsOnEOF(t *testing.T) {
	dir := t.TempDir()

	cr, cw := io.Pipe()
	_, aw := io.Pipe()
	transport := NewTransport(cr, aw)

	registry := tool.NewRegistry()
	policy := permission.NewConfigPolicyWithMode(nil, nil, permission.AutoMode)
	tool.RegisterBuiltinTools(registry, policy, "/tmp", nil, nil)

	cfg := &config.Config{MaxIterations: 100}
	handler := NewHandler(cfg, registry, transport, nil)
	handler.sessionsDir = dir
	handler.initialized = true

	sessionWith := NewSession("/tmp", nil)
	sessionWith.AddMessage("user", []ContentBlock{{Type: "text", Text: "hi"}})
	sessionDir := filepath.Join(dir, "ws1")
	os.MkdirAll(sessionDir, 0o755)
	sessionWith.SetSaveDir(sessionDir)
	sessionWith.Save(sessionDir)

	sessionEmpty := NewSession("/tmp", nil)
	sessionDir2 := filepath.Join(dir, "ws2")
	os.MkdirAll(sessionDir2, 0o755)
	sessionEmpty.SetSaveDir(sessionDir2)

	handler.sessionsMu.Lock()
	handler.sessions[sessionWith.ID] = sessionWith
	handler.workspaceDirs[sessionWith.ID] = sessionDir
	handler.sessions[sessionEmpty.ID] = sessionEmpty
	handler.workspaceDirs[sessionEmpty.ID] = sessionDir2
	handler.sessionsMu.Unlock()

	emptyPath := filepath.Join(sessionDir2, sessionEmpty.ID+".json")
	os.WriteFile(emptyPath, []byte(`{"id":"`+sessionEmpty.ID+`"}`), 0o644)

	cw.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	handler.Run(ctx)

	withPath := filepath.Join(sessionDir, sessionWith.ID+".json")
	if _, err := os.Stat(withPath); os.IsNotExist(err) {
		t.Error("session with messages should be preserved")
	}

	if _, err := os.Stat(emptyPath); !os.IsNotExist(err) {
		t.Error("empty session file should have been cleaned up")
	}
}

func TestProviderToACPMessage(t *testing.T) {
	providerMsgs := []provider.Message{
		{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "you are helpful"}}},
		{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hello"}}},
		{Role: "assistant", Content: []provider.ContentBlock{
			{Type: "text", Text: "let me check"},
			{Type: "tool_use", ToolName: "run_command", ToolID: "t1", Input: json.RawMessage(`{"command":"ls"}`)},
		}},
		{Role: "user", Content: []provider.ContentBlock{
			{Type: "tool_result", ToolID: "t1", ToolName: "run_command", Output: "file.txt", IsError: false},
		}},
	}

	acpMsgs := providerToACPMessage(providerMsgs)
	if len(acpMsgs) != 4 {
		t.Fatalf("expected 4 messages, got %d", len(acpMsgs))
	}
	if acpMsgs[0].Role != "system" {
		t.Errorf("msg 0 role = %q", acpMsgs[0].Role)
	}
	if acpMsgs[1].Content[0].Text != "hello" {
		t.Errorf("msg 1 text = %q", acpMsgs[1].Content[0].Text)
	}
	if acpMsgs[2].Content[1].ToolName != "run_command" {
		t.Errorf("msg 2 tool_name = %q", acpMsgs[2].Content[1].ToolName)
	}
	if acpMsgs[3].Content[0].Output != "file.txt" {
		t.Errorf("msg 3 output = %q", acpMsgs[3].Content[0].Output)
	}
}

func TestReplaceConversation(t *testing.T) {
	s := NewSession("/tmp", nil)

	s.AddMessage("user", []ContentBlock{{Type: "text", Text: "hello"}})
	s.AddMessage("assistant", []ContentBlock{{Type: "text", Text: "world"}})
	if len(s.Messages()) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(s.Messages()))
	}

	s.ReplaceConversation([]Message{
		{Role: "system", Content: []ContentBlock{{Type: "text", Text: "summary of previous conversation"}}},
		{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hello"}}},
	})

	msgs := s.Messages()
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages after replace, got %d", len(msgs))
	}
	if msgs[0].Role != "system" {
		t.Errorf("msg 0 role = %q", msgs[0].Role)
	}
	if msgs[0].Content[0].Text != "summary of previous conversation" {
		t.Errorf("msg 0 text = %q", msgs[0].Content[0].Text)
	}
}

func TestCheckpointHandlerPersistsCompactedSession(t *testing.T) {
	dir := t.TempDir()

	s := NewSession("/tmp", nil)
	s.SetSaveDir(dir)
	s.AddMessage("user", []ContentBlock{{Type: "text", Text: "hello"}})
	s.AddMessage("assistant", []ContentBlock{{Type: "text", Text: "world"}})
	s.Save(dir)

	path := filepath.Join(dir, s.ID+".json")
	data, _ := os.ReadFile(path)
	var sd1 SessionData
	json.Unmarshal(data, &sd1)
	if len(sd1.Messages) != 2 {
		t.Fatalf("initial: expected 2 messages, got %d", len(sd1.Messages))
	}

	s.ReplaceConversation([]Message{
		{Role: "system", Content: []ContentBlock{{Type: "text", Text: "summary"}}},
	})
	s.Save(dir)

	data2, _ := os.ReadFile(path)
	var sd2 SessionData
	json.Unmarshal(data2, &sd2)
	if len(sd2.Messages) != 1 {
		t.Fatalf("after compact: expected 1 message, got %d", len(sd2.Messages))
	}
	if sd2.Messages[0].Content[0].Text != "summary" {
		t.Errorf("compacted message text = %q", sd2.Messages[0].Content[0].Text)
	}
}
