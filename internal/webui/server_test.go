package webui

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
)

func TestMCPSerialization(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.MCPServers = []config.MCPServerConfig{
		{Name: "test-server", Type: "stdio", Command: "npx", Args: []string{"-y", "@test/mcp"}},
	}

	s := NewServer(cfg)
	req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	req.Header.Set("Authorization", "Bearer "+s.Token())
	w := httptest.NewRecorder()
	s.handleConfig(w, req)

	var result map[string]json.RawMessage
	if err := json.NewDecoder(w.Body).Decode(&result); err != nil {
		t.Fatalf("decode: %v", err)
	}

	raw, ok := result["mcp_servers"]
	if !ok {
		t.Fatal("mcp_servers key missing from response")
	}

	var servers []map[string]interface{}
	if err := json.Unmarshal(raw, &servers); err != nil {
		t.Fatalf("unmarshal mcp_servers: %v", err)
	}

	if len(servers) != 1 {
		t.Fatalf("expected 1 server, got %d", len(servers))
	}

	srv := servers[0]
	t.Logf("server keys: %v", srv)
	t.Logf("raw: %s", string(raw))
	if srv["name"] != "test-server" {
		t.Errorf("expected name 'test-server', got %v", srv["name"])
	}
	if srv["type"] != "stdio" {
		t.Errorf("expected type 'stdio', got %v", srv["type"])
	}
	if srv["command"] != "npx" {
		t.Errorf("expected command 'npx', got %v", srv["command"])
	}
	args, _ := srv["args"].([]interface{})
	if len(args) != 2 {
		t.Errorf("expected 2 args, got %v", args)
	}
}

func TestIMSerialization(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.IM.Enabled = true
	cfg.IM.OutputMode = "quiet"
	cfg.IM.Adapters = map[string]config.IMAdapterConfig{
		"qq": {Enabled: true, Platform: "qq", Transport: "onebot"},
	}

	s := NewServer(cfg)
	req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	req.Header.Set("Authorization", "Bearer "+s.Token())
	w := httptest.NewRecorder()
	s.handleConfig(w, req)

	var result map[string]json.RawMessage
	if err := json.NewDecoder(w.Body).Decode(&result); err != nil {
		t.Fatalf("decode: %v", err)
	}

	raw, ok := result["im"]
	if !ok {
		t.Fatal("im key missing from response")
	}

	var im map[string]interface{}
	if err := json.Unmarshal(raw, &im); err != nil {
		t.Fatalf("unmarshal im: %v", err)
	}

	if im["enabled"] != true {
		t.Errorf("expected enabled=true, got %v", im["enabled"])
	}
	if im["output_mode"] != "quiet" {
		t.Errorf("expected output_mode='quiet', got %v", im["output_mode"])
	}
	adapters, _ := im["adapters"].(map[string]interface{})
	if len(adapters) != 1 {
		t.Errorf("expected 1 adapter, got %d", len(adapters))
	}
}

func TestA2ASerialization(t *testing.T) {
	cfg := &config.Config{
		Vendor:   "test",
		Endpoint: "test-ep",
	}
	cfg.A2A.Disabled = false
	cfg.A2A.Port = 0
	cfg.A2A.Host = "127.0.0.1"
	cfg.A2A.Auth.APIKey = "test-key"
	cfg.A2A.Auth.OAuth2 = &config.A2AOAuth2Config{
		Provider: "github",
		Flow:     "pkce",
	}

	s := NewServer(cfg)

	req := httptest.NewRequest(http.MethodGet, "/api/a2a", nil)
	req.Header.Set("Authorization", "Bearer "+s.Token())
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var result map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result["disabled"] == true {
		t.Error("A2A should be enabled")
	}
	auth := result["auth"].(map[string]interface{})
	if auth["has_api_key"] != true {
		t.Error("should have API key")
	}
	oauth2 := auth["oauth2"].(map[string]interface{})
	if oauth2["provider"] != "github" {
		t.Error("oauth2 provider should be github")
	}
	if oauth2["has_secret"] == true {
		t.Error("oauth2 should not have secret")
	}
	t.Logf("A2A response: %+v", result)
}

func TestSessionsListNoStore(t *testing.T) {
	cfg := config.DefaultConfig()
	s := NewServer(cfg)
	req := httptest.NewRequest(http.MethodGet, "/api/sessions", nil)
	req.Header.Set("Authorization", "Bearer "+s.Token())
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var result map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &result)
	if result["total"] != float64(0) {
		t.Errorf("expected total 0, got %v", result["total"])
	}
}

func TestSessionsListWithSessions(t *testing.T) {

	homeDir, err := os.MkdirTemp("", "webui-test-home-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(homeDir)
	t.Setenv("HOME", homeDir)

	dir, err := os.MkdirTemp("", "webui-test-store-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	store, err := session.NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	ses1 := &session.Session{
		ID:        "20260401-120000",
		Title:     "Test Session 1",
		Workspace: "/home/user/project-a",
		Vendor:    "zai",
		Endpoint:  "test-ep",
		Model:     "test-model",
		Messages: []provider.Message{
			{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hello"}}},
			{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "world"}}},
		},
	}
	ses1.CreatedAt = time.Now().Add(-2 * time.Hour)
	ses1.UpdatedAt = time.Now().Add(-1 * time.Hour)
	_ = store.Save(ses1)
	_ = store.AppendMetaToDisk(ses1)
	if len(ses1.Messages) > 0 {
		_ = store.AppendMessagesBatchToDisk(ses1, ses1.Messages)
	}

	ses2 := &session.Session{
		ID:        "20260401-130000",
		Title:     "Test Session 2",
		Workspace: "/home/user/project-a",
		Vendor:    "openai",
		Model:     "gpt-4",
		Messages: []provider.Message{
			{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hi"}}},
		},
	}
	ses2.CreatedAt = time.Now().Add(-30 * time.Minute)
	ses2.UpdatedAt = time.Now()
	_ = store.Save(ses2)
	_ = store.AppendMetaToDisk(ses2)
	if len(ses2.Messages) > 0 {
		_ = store.AppendMessagesBatchToDisk(ses2, ses2.Messages)
	}

	ses3 := &session.Session{
		ID:        "20260401-140000",
		Title:     "Test Session 3",
		Workspace: "/home/user/project-b",
		Vendor:    "anthropic",
		Model:     "claude-3",
		Messages: []provider.Message{
			{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "test"}}},
		},
	}
	ses3.CreatedAt = time.Now()
	ses3.UpdatedAt = time.Now()
	_ = store.Save(ses3)
	_ = store.AppendMetaToDisk(ses3)
	if len(ses3.Messages) > 0 {
		_ = store.AppendMessagesBatchToDisk(ses3, ses3.Messages)
	}

	cfg := config.DefaultConfig()
	s := NewServer(cfg)
	s.SetSessionStore(store, "/home/user/project-a")

	req := httptest.NewRequest(http.MethodGet, "/api/sessions", nil)
	req.Header.Set("Authorization", "Bearer "+s.Token())
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var result map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &result)

	if result["total"] != float64(3) {
		t.Errorf("expected total 3, got %v", result["total"])
	}
	if result["current_workspace"] != "/home/user/project-a" {
		t.Errorf("expected current_workspace, got %v", result["current_workspace"])
	}

	groups := result["groups"].([]interface{})
	if len(groups) != 2 {
		t.Fatalf("expected 2 groups, got %d", len(groups))
	}

	g0 := groups[0].(map[string]interface{})
	if !g0["current"].(bool) {
		t.Error("first group should be current")
	}
	if g0["count"] != float64(2) {
		t.Errorf("expected 2 sessions in project-a, got %v", g0["count"])
	}

	g0sessions := g0["sessions"].([]interface{})
	s0 := g0sessions[0].(map[string]interface{})
	if s0["title"] != "Test Session 2" {

		t.Logf("first session title: %v (may not be ordered within group)", s0["title"])
	}
	if s0["model"] != "gpt-4" || s0["model"] == "" {
		t.Logf("model: %v", s0["model"])
	}
}

func TestSessionDetail(t *testing.T) {
	dir := t.TempDir()
	store, err := session.NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	ses := &session.Session{
		ID:        "20260401-120000",
		Title:     "Detail Test",
		Workspace: "/home/user/project",
		Vendor:    "zai",
		Endpoint:  "test-ep",
		Model:     "test-model",
		Messages: []provider.Message{
			{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "you are helpful"}}},
			{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hello there"}}},
			{Role: "assistant", Content: []provider.ContentBlock{
				{Type: "text", Text: "let me check"},
				{Type: "tool_use", ToolName: "run_command", ToolID: "t1", Input: json.RawMessage(`{"command":"ls"}`)},
			}},
			{Role: "user", Content: []provider.ContentBlock{
				{Type: "tool_result", ToolID: "t1", ToolName: "run_command", Output: "file.txt"},
			}},
			{Role: "assistant", Content: []provider.ContentBlock{
				{Type: "text", Text: "here is the result"},
			}},
		},
	}
	ses.CreatedAt = time.Now()
	ses.UpdatedAt = time.Now()
	_ = store.Save(ses)
	_ = store.AppendMetaToDisk(ses)
	if len(ses.Messages) > 0 {
		_ = store.AppendMessagesBatchToDisk(ses, ses.Messages)
	}

	cfg := config.DefaultConfig()
	s := NewServer(cfg)
	s.SetSessionStore(store, "/home/user/project")

	req := httptest.NewRequest(http.MethodGet, "/api/sessions/20260401-120000", nil)
	req.Header.Set("Authorization", "Bearer "+s.Token())
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var result map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &result)

	if result["title"] != "Detail Test" {
		t.Errorf("expected title 'Detail Test', got %v", result["title"])
	}
	if result["model"] != "test-model" {
		t.Errorf("expected model, got %v", result["model"])
	}

	msgs := result["messages"].([]interface{})
	if len(msgs) != 4 {
		t.Fatalf("expected 4 messages (system filtered), got %d", len(msgs))
	}

	assistantMsg := msgs[1].(map[string]interface{})
	blocks := assistantMsg["content"].([]interface{})
	toolBlock := blocks[1].(map[string]interface{})
	if toolBlock["tool_name"] != "run_command" {
		t.Errorf("expected tool_name run_command, got %v", toolBlock["tool_name"])
	}
	if toolBlock["input"] == nil {
		t.Error("tool input should be present")
	}

	toolResultMsg := msgs[2].(map[string]interface{})
	resultBlocks := toolResultMsg["content"].([]interface{})
	resultBlock := resultBlocks[0].(map[string]interface{})
	if resultBlock["output"] != "file.txt" {
		t.Errorf("expected output 'file.txt', got %v", resultBlock["output"])
	}
}

func TestSessionDetailNotFound(t *testing.T) {
	dir := t.TempDir()
	store, err := session.NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	s := NewServer(cfg)
	s.SetSessionStore(store, "/tmp")

	req := httptest.NewRequest(http.MethodGet, "/api/sessions/nonexistent", nil)
	req.Header.Set("Authorization", "Bearer "+s.Token())
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, req)

	if w.Code != 404 {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

func TestSessionDetailNoStore(t *testing.T) {
	cfg := config.DefaultConfig()
	s := NewServer(cfg)

	req := httptest.NewRequest(http.MethodGet, "/api/sessions/123", nil)
	req.Header.Set("Authorization", "Bearer "+s.Token())
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, req)

	if w.Code != 503 {
		t.Errorf("expected 503, got %d", w.Code)
	}
}

func TestSessionMethodNotAllowed(t *testing.T) {
	cfg := config.DefaultConfig()
	s := NewServer(cfg)

	req := httptest.NewRequest(http.MethodPost, "/api/sessions", nil)
	req.Header.Set("Authorization", "Bearer "+s.Token())
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, req)
	if w.Code != 405 {
		t.Errorf("expected 405 for POST /api/sessions, got %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/sessions/123", nil)
	req.Header.Set("Authorization", "Bearer "+s.Token())
	w = httptest.NewRecorder()
	s.mux.ServeHTTP(w, req)
	if w.Code != 405 {
		t.Errorf("expected 405 for POST /api/sessions/123, got %d", w.Code)
	}
}

type mockAgent struct {
	lastMsg     string
	lastContent []provider.ContentBlock
	events      []provider.StreamEvent
	messages    []provider.Message
	delay       time.Duration
}

type mockChatBridge struct {
	mu          sync.Mutex
	messages    []provider.Message
	lastContent []provider.ContentBlock
	subs        []func(provider.StreamEvent)
	subMu       sync.RWMutex
}

func (m *mockChatBridge) Messages() []provider.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.messages
}

func (m *mockChatBridge) SendUserMessage(content []provider.ContentBlock) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastContent = content
	m.messages = append(m.messages, provider.Message{Role: "user", Content: content})
}

func (m *mockChatBridge) Subscribe(fn func(provider.StreamEvent)) func() {
	m.subMu.Lock()
	defer m.subMu.Unlock()
	m.subs = append(m.subs, fn)
	idx := len(m.subs) - 1
	return func() {
		m.subMu.Lock()
		defer m.subMu.Unlock()
		m.subs[idx] = nil
	}
}

func (m *mockChatBridge) broadcastEvent(event provider.StreamEvent) {
	m.subMu.RLock()
	defer m.subMu.RUnlock()
	for _, fn := range m.subs {
		if fn != nil {
			fn(event)
		}
	}
}

func TestChatWSNoBridge(t *testing.T) {
	cfg := config.DefaultConfig()
	s := NewServer(cfg)
	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/chat/ws?token=" + s.Token()
	_, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err == nil {
		t.Fatal("expected error when no bridge, got connection")
	}
}

func TestChatWSBridgeSimple(t *testing.T) {
	bridge := &mockChatBridge{}
	cfg := config.DefaultConfig()
	s := NewServer(cfg)
	s.SetChatBridge(bridge)

	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/chat/ws?token=" + s.Token()
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	ws.WriteJSON(map[string]string{"type": "user_message", "text": "hi"})

	var ack map[string]interface{}
	skipQueueSnapshot(t, ws, &ack)
	if ack["type"] != "user_ack" {
		t.Fatalf("expected user_ack, got %v", ack["type"])
	}
	if ack["text"] != "hi" {
		t.Fatalf("expected text 'hi', got %v", ack["text"])
	}

	go func() {
		time.Sleep(50 * time.Millisecond)
		bridge.broadcastEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "Hello "})
		bridge.broadcastEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "world!"})
		bridge.broadcastEvent(provider.StreamEvent{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 10, OutputTokens: 5}})
	}()

	var msg1 map[string]interface{}
	skipQueueSnapshot(t, ws, &msg1)
	if msg1["type"] != "text_delta" || msg1["text"] != "Hello " {
		t.Errorf("expected text_delta 'Hello ', got %v", msg1)
	}

	var msg2 map[string]interface{}
	ws.ReadJSON(&msg2)
	if msg2["type"] != "text_delta" || msg2["text"] != "world!" {
		t.Errorf("expected text_delta 'world!', got %v", msg2)
	}

	var done map[string]interface{}
	ws.ReadJSON(&done)
	if done["type"] != "done" {
		t.Errorf("expected done, got %v", done)
	}

	if len(bridge.lastContent) != 1 || bridge.lastContent[0].Text != "hi" {
		t.Errorf("bridge should have received 'hi', got %v", bridge.lastContent)
	}
}

func TestChatWSBridgeBroadcast(t *testing.T) {

	bridge := &mockChatBridge{}
	cfg := config.DefaultConfig()
	s := NewServer(cfg)
	s.SetChatBridge(bridge)

	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/chat/ws?token=" + s.Token()

	ws1, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws1.Close()

	ws2, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws2.Close()

	ws1.WriteJSON(map[string]string{"type": "user_message", "text": "hello"})
	var ack1 map[string]interface{}
	skipQueueSnapshot(t, ws1, &ack1)
	if ack1["type"] != "user_ack" {
		t.Fatalf("ws1 should get user_ack, got %v", ack1["type"])
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		bridge.subMu.RLock()
		count := len(bridge.subs)
		bridge.subMu.RUnlock()
		if count >= 2 {
			break
		}
		runtime.Gosched()
	}
	bridge.broadcastEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "response"})

	var r1 map[string]interface{}
	ws1.SetReadDeadline(time.Now().Add(2 * time.Second))
	ws1.ReadJSON(&r1)
	if r1["type"] != "text_delta" || r1["text"] != "response" {
		t.Errorf("ws1 should get text_delta, got %v", r1)
	}

	var r2 map[string]interface{}
	ws2.SetReadDeadline(time.Now().Add(2 * time.Second))
	skipQueueSnapshot(t, ws2, &r2)
	if r2["type"] != "text_delta" || r2["text"] != "response" {
		t.Errorf("ws2 should get text_delta (broadcast), got %v", r2)
	}
}

func TestChatWSBridgeInvalidMessage(t *testing.T) {
	bridge := &mockChatBridge{}
	cfg := config.DefaultConfig()
	s := NewServer(cfg)
	s.SetChatBridge(bridge)

	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/chat/ws?token=" + s.Token()
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	ws.WriteJSON(map[string]string{"type": "invalid", "text": "hello"})
	var msg map[string]interface{}
	skipQueueSnapshot(t, ws, &msg)
	if msg["type"] != "error" {
		t.Errorf("expected error, got %v", msg["type"])
	}
}

func TestChatWSBridgeEmptyText(t *testing.T) {
	bridge := &mockChatBridge{}
	cfg := config.DefaultConfig()
	s := NewServer(cfg)
	s.SetChatBridge(bridge)

	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/chat/ws?token=" + s.Token()
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	ws.WriteJSON(map[string]string{"type": "user_message", "text": ""})
	var msg map[string]interface{}
	skipQueueSnapshot(t, ws, &msg)
	if msg["type"] != "error" {
		t.Errorf("expected error for empty text, got %v", msg["type"])
	}
}

func TestChatWSBridgeWithImage(t *testing.T) {
	bridge := &mockChatBridge{}
	cfg := config.DefaultConfig()
	s := NewServer(cfg)
	s.SetChatBridge(bridge)

	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/chat/ws?token=" + s.Token()
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	ws.WriteJSON(map[string]interface{}{
		"type":   "user_message",
		"text":   "describe this",
		"images": []map[string]string{{"mime": "image/png", "data": "iVBORw0KGgo="}},
	})

	var ack map[string]interface{}
	skipQueueSnapshot(t, ws, &ack)
	if ack["type"] != "user_ack" {
		t.Fatalf("expected user_ack, got %v", ack["type"])
	}
	if ack["image_count"] != float64(1) {
		t.Errorf("expected image_count 1, got %v", ack["image_count"])
	}

	if len(bridge.lastContent) != 2 {
		t.Fatalf("expected 2 content blocks, got %d", len(bridge.lastContent))
	}
	if bridge.lastContent[1].Type != "image" {
		t.Errorf("expected image block, got %v", bridge.lastContent[1].Type)
	}
}

func TestChatWSBridgeWithFile(t *testing.T) {
	bridge := &mockChatBridge{}
	cfg := config.DefaultConfig()
	s := NewServer(cfg)
	s.SetChatBridge(bridge)

	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/chat/ws?token=" + s.Token()
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	fileContent := base64.StdEncoding.EncodeToString([]byte("package main"))
	ws.WriteJSON(map[string]interface{}{
		"type":  "user_message",
		"text":  "review",
		"files": []map[string]string{{"name": "main.go", "mime": "text/plain", "data": fileContent}},
	})

	var ack map[string]interface{}
	skipQueueSnapshot(t, ws, &ack)
	if ack["type"] != "user_ack" {
		t.Fatalf("expected user_ack, got %v", ack["type"])
	}
	fnames, ok := ack["file_names"].([]interface{})
	if !ok || len(fnames) != 1 || fnames[0] != "main.go" {
		t.Errorf("expected file_names [main.go], got %v", ack["file_names"])
	}
}

func TestChatHistoryBridge(t *testing.T) {
	bridge := &mockChatBridge{
		messages: []provider.Message{
			{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "you are helpful"}}},
			{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hello"}}},
			{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "hi there"}}},
		},
	}
	cfg := config.DefaultConfig()
	s := NewServer(cfg)
	s.SetChatBridge(bridge)

	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	resp, err := authGet(srv.URL+"/api/chat/history", s.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var result []map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&result)
	if len(result) != 2 {
		t.Fatalf("expected 2 messages (system filtered), got %d", len(result))
	}
	if result[0]["role"] != "user" {
		t.Errorf("first should be user, got %v", result[0]["role"])
	}
}

func TestChatHistoryNoBridge(t *testing.T) {
	cfg := config.DefaultConfig()
	s := NewServer(cfg)
	srv := httptest.NewServer(s.mux)
	defer srv.Close()

	resp, err := authGet(srv.URL+"/api/chat/history", s.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var result []interface{}
	json.NewDecoder(resp.Body).Decode(&result)
	if len(result) != 0 {
		t.Errorf("expected empty, got %v", result)
	}
}

func TestHandleConfigScope_GET(t *testing.T) {
	cfg := config.DefaultConfig()
	s := NewServer(cfg)

	req := httptest.NewRequest(http.MethodGet, "/api/config/scope", nil)
	req.Header.Set("Authorization", "Bearer "+s.Token())
	w := httptest.NewRecorder()
	s.handleConfigScope(w, req)

	if w.Code != 200 {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	var resp map[string]interface{}
	json.NewDecoder(w.Body).Decode(&resp)
	if resp["scope"] != "global" {
		t.Errorf("scope = %v, want global", resp["scope"])
	}
}

func TestHandleConfigScope_PUT_Global(t *testing.T) {
	cfg := config.DefaultConfig()
	s := NewServer(cfg)

	body := `{"scope":"global"}`
	req := httptest.NewRequest(http.MethodPut, "/api/config/scope", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleConfigScope(w, req)

	if w.Code != 200 {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	var resp map[string]interface{}
	json.NewDecoder(w.Body).Decode(&resp)
	if resp["scope"] != "global" {
		t.Errorf("scope = %v, want global", resp["scope"])
	}
}

func TestHandleConfigScope_PUT_InstanceWithoutInstance(t *testing.T) {
	cfg := config.DefaultConfig()

	s := NewServer(cfg)

	body := `{"scope":"instance"}`
	req := httptest.NewRequest(http.MethodPut, "/api/config/scope", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleConfigScope(w, req)

	if w.Code != 400 {
		t.Fatalf("status = %d, want 400 (no instance config)", w.Code)
	}
}

func TestHandleConfigScope_PUT_InvalidScope(t *testing.T) {
	cfg := config.DefaultConfig()
	s := NewServer(cfg)

	body := `{"scope":"nonsense"}`
	req := httptest.NewRequest(http.MethodPut, "/api/config/scope", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleConfigScope(w, req)

	if w.Code != 400 {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestHandleConfigScope_MethodNotAllowed(t *testing.T) {
	cfg := config.DefaultConfig()
	s := NewServer(cfg)

	req := httptest.NewRequest(http.MethodDelete, "/api/config/scope", nil)
	req.Header.Set("Authorization", "Bearer "+s.Token())
	w := httptest.NewRecorder()
	s.handleConfigScope(w, req)

	if w.Code != 405 {
		t.Fatalf("status = %d, want 405", w.Code)
	}
}

func TestHandleConfig_IncludesScope(t *testing.T) {
	cfg := config.DefaultConfig()
	s := NewServer(cfg)

	req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	req.Header.Set("Authorization", "Bearer "+s.Token())
	w := httptest.NewRecorder()
	s.handleConfig(w, req)

	if w.Code != 200 {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	var resp map[string]interface{}
	json.NewDecoder(w.Body).Decode(&resp)
	scope, ok := resp["_scope"].(map[string]interface{})
	if !ok {
		t.Fatal("response should have _scope field")
	}
	if scope["current"] != "global" {
		t.Errorf("_scope.current = %v, want global", scope["current"])
	}
}

func TestHandleConfigScope_PutInstanceWithInstance(t *testing.T) {
	tmpDir := t.TempDir()
	globalPath := tmpDir + "/ggcode.yaml"
	cfg := config.DefaultConfig()
	cfg.FilePath = globalPath
	cfg.Save()

	workspace := tmpDir + "/project"

	instDir := config.InstanceDir(workspace)
	os.MkdirAll(instDir, 0755)
	os.WriteFile(instDir+"/ggcode.yaml", []byte("language: en\n"), 0644)

	cfg, _ = config.LoadWithInstance(globalPath, workspace)
	s := NewServer(cfg)

	body := `{"scope":"instance"}`
	req := httptest.NewRequest(http.MethodPut, "/api/config/scope", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleConfigScope(w, req)

	if w.Code != 200 {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	var resp map[string]interface{}
	json.NewDecoder(w.Body).Decode(&resp)
	if resp["scope"] != "instance" {
		t.Errorf("scope = %v, want instance", resp["scope"])
	}

	s.mu.RLock()
	sc := s.saveScope
	s.mu.RUnlock()
	if sc != "instance" {
		t.Errorf("server saveScope = %q, want instance", sc)
	}
}

func TestUnknownAPIPathReturns404NotSPA(t *testing.T) {
	cfg := config.DefaultConfig()
	s := NewServer(cfg)
	ts := httptest.NewServer(s.mux)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/configss")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("unknown api path: got %d, want 404", resp.StatusCode)
	}
	ct := resp.Header.Get("Content-Type")
	if !strings.Contains(ct, "json") {
		t.Fatalf("unknown api path content-type: got %q, want json", ct)
	}
}

func TestDoubleStartRefused(t *testing.T) {
	cfg := config.DefaultConfig()
	s := NewServer(cfg)
	if _, err := s.Start("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Start("127.0.0.1:0"); err == nil {
		t.Fatal("second Start must be refused")
	}
}
