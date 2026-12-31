// session regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_issue1095_1096_test.go ----

func sessionNewParams(cwd string) []byte {
	b, _ := json.Marshal(struct {
		CWD string `json:"CWD"`
	}{CWD: cwd})
	return b
}

func TestIssue1095_SessionLoadRefusesActiveSession(t *testing.T) {
	tmpDir := t.TempDir()
	h := NewHandler(&config.Config{}, tool.NewRegistry(), NewTransport(strings.NewReader(""), io.Discard), &failingProvider{})
	h.initialized = true

	createResp, err := h.handleSessionNew(sessionNewParams(tmpDir))
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}
	sessionID := createResp.(SessionNewResult).SessionID

	h.sessionsMu.RLock()
	_, active := h.sessions[sessionID]
	h.sessionsMu.RUnlock()
	if !active {
		t.Fatal("session should be active after session/new")
	}

	loadParams := fmt.Sprintf(`{"SessionID":"%s"}`, sessionID)
	_, err = h.handleSessionLoad([]byte(loadParams))

	if err == nil {
		t.Fatal("session/load should reject loading an already-active session")
	}
	expectedErr := fmt.Sprintf("session %s already active: cannot load", sessionID)
	if err.Error() != expectedErr {
		t.Errorf("expected error %q, got %q", expectedErr, err.Error())
	}

	h.sessionsMu.RLock()
	_, stillActive := h.sessions[sessionID]
	oldWorkspaceDir, hasWorkspaceDir := h.workspaceDirs[sessionID]
	h.sessionsMu.RUnlock()

	if !stillActive {
		t.Fatal("original session should remain active after failed load")
	}
	if !hasWorkspaceDir {
		t.Fatal("original session's workspace dir should not be lost")
	}
	if oldWorkspaceDir == "" {
		t.Fatal("workspace dir should not be empty for active session")
	}
}

func TestIssue1095_SessionLoadResumesClosedSession(t *testing.T) {
	tmpDir := t.TempDir()
	h := NewHandler(&config.Config{}, tool.NewRegistry(), NewTransport(strings.NewReader(""), io.Discard), &failingProvider{})
	h.initialized = true

	createResp, err := h.handleSessionNew(sessionNewParams(tmpDir))
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}
	sessionID := createResp.(SessionNewResult).SessionID

	h.sessionsMu.RLock()
	session := h.sessions[sessionID]
	saveDir := h.workspaceDirs[sessionID]
	h.sessionsMu.RUnlock()
	session.AddMessage("user", []ContentBlock{{Type: "text", Text: "hi"}})
	if err := session.Save(saveDir); err != nil {
		t.Fatalf("save session: %v", err)
	}

	_, err = h.handleSessionClose([]byte(fmt.Sprintf(`{"SessionID":"%s"}`, sessionID)))
	if err != nil {
		t.Fatalf("session/close: %v", err)
	}

	h.sessionsMu.RLock()
	_, active := h.sessions[sessionID]
	h.sessionsMu.RUnlock()
	if active {
		t.Fatal("session should not be active after close")
	}

	loadParams := fmt.Sprintf(`{"SessionID":"%s"}`, sessionID)
	_, err = h.handleSessionLoad([]byte(loadParams))
	if err != nil {
		t.Fatalf("session/load of closed session should succeed: %v", err)
	}

	h.sessionsMu.RLock()
	_, activeAfterLoad := h.sessions[sessionID]
	_, hasWorkspaceDirAfterLoad := h.workspaceDirs[sessionID]
	h.sessionsMu.RUnlock()

	if !activeAfterLoad {
		t.Fatal("session should be active after successful load")
	}
	if !hasWorkspaceDirAfterLoad {
		t.Fatal("loaded session should have a workspace dir")
	}
}

func TestIssue1096_PromptDoesNotSaveAfterClose(t *testing.T) {
	tmpDir := t.TempDir()
	h := NewHandler(&config.Config{}, tool.NewRegistry(), NewTransport(strings.NewReader(""), io.Discard), &failingProvider{})
	h.initialized = true

	createResp, err := h.handleSessionNew(sessionNewParams(tmpDir))
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}
	sessionID := createResp.(SessionNewResult).SessionID

	promptParams := fmt.Sprintf(`{"SessionID":"%s","Prompt":[{"type":"text","text":"test"}]}`, sessionID)
	_, err = h.handleSessionPrompt([]byte(promptParams))
	if err != nil {
		t.Fatalf("session/prompt: %v", err)
	}

	time.Sleep(100 * time.Millisecond)

	_, err = h.handleSessionClose([]byte(fmt.Sprintf(`{"SessionID":"%s"}`, sessionID)))
	if err != nil {
		t.Fatalf("session/close: %v", err)
	}

	time.Sleep(500 * time.Millisecond)

	sessionFile := fmt.Sprintf("%s/%s.json", tmpDir, sessionID)
	if _, err := os.Stat(sessionFile); err == nil {
		t.Errorf("session file should not exist after close during prompt: %s", sessionFile)
	}

	h.sessionsMu.RLock()
	_, active := h.sessions[sessionID]
	h.sessionsMu.RUnlock()
	if active {
		t.Fatal("session should not be in active list after close")
	}
}

func TestIssue1096_PromptSavesWhenSessionStillActive(t *testing.T) {
	tmpDir := t.TempDir()
	h := NewHandler(&config.Config{}, tool.NewRegistry(), NewTransport(strings.NewReader(""), io.Discard), &failingProvider{})
	h.initialized = true
	h.sessionsDir = tmpDir

	createResp, err := h.handleSessionNew(sessionNewParams(tmpDir))
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}
	sessionID := createResp.(SessionNewResult).SessionID

	promptParams := fmt.Sprintf(`{"SessionID":"%s","Prompt":[{"type":"text","text":"test"}]}`, sessionID)
	_, err = h.handleSessionPrompt([]byte(promptParams))
	if err != nil {
		t.Fatalf("session/prompt: %v", err)
	}

	sessionFile := filepath.Join(workspaceSessionsDir(tmpDir, tmpDir), sessionID+".json")
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(sessionFile); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Errorf("session file should exist after normal prompt: %s", sessionFile)
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestIssue1096_PromptDoesNotCreateOrphanInRootDir(t *testing.T) {
	tmpDir := t.TempDir()
	h := NewHandler(&config.Config{}, tool.NewRegistry(), NewTransport(strings.NewReader(""), io.Discard), &failingProvider{})
	h.initialized = true
	h.sessionsDir = tmpDir

	createResp, err := h.handleSessionNew(sessionNewParams(tmpDir))
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}
	sessionID := createResp.(SessionNewResult).SessionID

	h.sessionsMu.Lock()
	delete(h.workspaceDirs, sessionID)
	h.sessionsMu.Unlock()

	promptParams := fmt.Sprintf(`{"SessionID":"%s","Prompt":[{"type":"text","text":"test"}]}`, sessionID)
	_, err = h.handleSessionPrompt([]byte(promptParams))
	if err != nil {
		t.Fatalf("session/prompt: %v", err)
	}

	time.Sleep(500 * time.Millisecond)

	sessionFile := fmt.Sprintf("%s/%s.json", tmpDir, sessionID)
	if _, err := os.Stat(sessionFile); err == nil {
		t.Errorf("session file should not be created in root dir when workspaceDirs is missing: %s", sessionFile)
	}

}

type failingProvider struct{}

func (*failingProvider) Name() string { return "failing" }
func (*failingProvider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return nil, errors.New("no provider in test")
}
func (*failingProvider) ChatStream(context.Context, []provider.Message, []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	return nil, errors.New("no provider in test")
}
func (*failingProvider) CountTokens(context.Context, []provider.Message) (int, error) {
	return 0, errors.New("no provider in test")
}

// ---- from zz_issue1116_test.go ----

func newIssue1116Fixture(t *testing.T, sessionIDs ...string) ([]*AgentLoop, []*bytes.Buffer) {
	t.Helper()

	registry := tool.NewRegistry()
	if err := registry.Register(tool.NewAskUserTool()); err != nil {
		t.Fatalf("register ask_user singleton: %v", err)
	}
	var loops []*AgentLoop
	var bufs []*bytes.Buffer
	for _, id := range sessionIDs {
		out := &bytes.Buffer{}
		transport := NewTransport(strings.NewReader(""), out)
		session := &Session{ID: id, CWD: t.TempDir()}
		loops = append(loops, NewAgentLoop(&config.Config{}, registry, transport, session, ClientCapabilities{}, nil))
		bufs = append(bufs, out)
	}
	return loops, bufs
}

func issue1116Ctx(sessionID string) (context.Context, context.CancelFunc) {
	return context.WithTimeout(
		context.WithValue(context.Background(), acpAskUserSessionKey{}, sessionID),
		400*time.Millisecond,
	)
}

func TestIssue1116_PerSessionAskUserHandlerRouting(t *testing.T) {
	loops, bufs := newIssue1116Fixture(t, "sess-A", "sess-B", "sess-C")
	loopA, loopB, loopC := loops[0], loops[1], loops[2]
	bufA, bufB := bufs[0], bufs[1]

	entry, ok := loopA.registry.Get("ask_user")
	if !ok {
		t.Fatal("ask_user missing from shared registry after setupAskUserHandler")
	}
	disp, ok := entry.(*acpAskUserSession)
	if !ok {
		t.Fatalf("expected *acpAskUserSession dispatcher in registry, got %T", entry)
	}

	routeAndExpect := func(sessionID string, wantBuf *bytes.Buffer) {
		ctx, cancel := issue1116Ctx(sessionID)
		defer cancel()
		res, err := disp.Execute(ctx, []byte(`{}`))
		if err != nil {
			t.Fatalf("dispatcher Execute(%s): %v", sessionID, err)
		}
		if !res.IsError {
			t.Fatalf("Execute(%s): expected error result from aborted approval wait", sessionID)
		}
		if !strings.Contains(res.Content, "ask_user failed") {
			t.Fatalf("Execute(%s): unexpected content %q", sessionID, res.Content)
		}
		if !bytes.Contains(wantBuf.Bytes(), []byte(`session/request_permission`)) {
			t.Fatalf("session %s: its transport never received the permission request", sessionID)
		}
	}

	routeAndExpect("sess-A", bufA)
	routeAndExpect("sess-B", bufB)
	if loopB.registry != loopA.registry {
		t.Fatal("loops A and B unexpectedly use different registries")
	}
	_ = loopC

}

func TestIssue1116_UnknownTaggedSessionGetsCleanError(t *testing.T) {
	loops, _ := newIssue1116Fixture(t, "sess-A")

	entry, _ := loops[0].registry.Get("ask_user")
	disp, ok := entry.(*acpAskUserSession)
	if !ok {
		t.Fatalf("expected *acpAskUserSession dispatcher, got %T", entry)
	}

	ctx, cancel := issue1116Ctx("sess-not-registered")
	defer cancel()
	res, err := disp.Execute(ctx, []byte(`{}`))
	if err != nil {
		t.Fatalf("unexpected hard error: %v", err)
	}
	if !res.IsError {
		t.Fatal("expected IsError result for unknown tagged session")
	}
	if !strings.Contains(res.Content, "no handler") {
		t.Fatalf("unexpected content: %q", res.Content)
	}
}

func TestIssue1116_LegacyDefaultPreservedButRegistryReplaced(t *testing.T) {
	registry := tool.NewRegistry()
	base := tool.NewAskUserTool()
	if err := registry.Register(base); err != nil {
		t.Fatalf("register singleton: %v", err)
	}

	sessions := []string{"s1", "s2", "s3"}
	for _, id := range sessions {
		transport := NewTransport(strings.NewReader(""), io.Discard)
		session := &Session{ID: id, CWD: t.TempDir()}
		NewAgentLoop(&config.Config{}, registry, transport, session, ClientCapabilities{}, nil)
	}

	dispatcher, _ := registry.Get("ask_user")
	if _, ok := dispatcher.(*acpAskUserSession); !ok {
		t.Fatalf("registry serves %T instead of dispatcher", dispatcher)
	}
	if !base.HasHandler() {
		t.Fatal("legacy default handler was dropped from the singleton")
	}
}

// ---- from zz_issue1145_test.go ----

func newIssue1145Handler(t *testing.T) *Handler {
	t.Helper()
	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)
	h := NewHandler(&config.Config{}, tool.NewRegistry(), transport, nil)
	h.initialized = true
	h.sessionsDir = t.TempDir()
	return h
}

func issue1145RegisterSession(t *testing.T, h *Handler) string {
	t.Helper()
	newParams, _ := json.Marshal(SessionNewParams{CWD: t.TempDir()})
	newRes, err := h.handleSessionNew(newParams)
	if err != nil {
		t.Fatalf("session/new error: %v", err)
	}
	return newRes.(SessionNewResult).SessionID
}

func issue1145AttachLoop(t *testing.T, h *Handler, sessionID string) *AgentLoop {
	t.Helper()
	loop := NewAgentLoop(h.cfg, h.toolRegistry, h.transport, h.sessions[sessionID], h.clientCaps, nil)
	h.sessionsMu.Lock()
	h.agentLoops[sessionID] = loop
	h.sessionsMu.Unlock()
	t.Cleanup(func() {
		h.sessionsMu.Lock()
		delete(h.agentLoops, sessionID)
		h.sessionsMu.Unlock()
	})
	return loop
}

func issue1145ModeValue(t *testing.T, res interface{}) SessionConfigValueId {
	t.Helper()
	resp, ok := res.(SetSessionConfigOptionResponse)
	if !ok {
		t.Fatalf("unexpected response type %T", res)
	}
	for _, opt := range resp.ConfigOptions {
		if opt.ID == sessionConfigMode {
			return opt.CurrentValue
		}
	}
	t.Fatal("mode config option missing from response")
	return ""
}

func issue1145SessionMode(t *testing.T, h *Handler, sessionID string) string {
	t.Helper()
	h.sessionsMu.RLock()
	session := h.sessions[sessionID]
	h.sessionsMu.RUnlock()
	if session == nil {
		t.Fatalf("session %s is not registered", sessionID)
	}
	return session.Mode()
}

// issue1145RequestError is the JSON-RPC code a handler error carries.
func issue1145RequestError(t *testing.T, err error) int {
	t.Helper()
	var re *RequestError
	if !errors.As(err, &re) {
		t.Fatalf("expected a *RequestError, got %T: %v", err, err)
	}
	return re.Code
}

func TestIssue1145ConfigOptionModeDowngradeReallyApplies(t *testing.T) {
	h := newIssue1145Handler(t)
	sessionID := issue1145RegisterSession(t, h)
	loop := issue1145AttachLoop(t, h, sessionID)

	params, _ := json.Marshal(SetSessionConfigOptionRequest{
		SessionID: sessionID,
		ConfigID:  sessionConfigMode,
		Value:     "bypass",
	})
	if _, err := h.handleSetConfigOption(params); err != nil {
		t.Fatalf("set_config_option bypass error: %v", err)
	}
	if got := loop.PermissionMode().String(); got != "bypass" {
		t.Fatalf("active loop mode = %q, want bypass", got)
	}

	params, _ = json.Marshal(SetSessionConfigOptionRequest{
		SessionID: sessionID,
		ConfigID:  sessionConfigMode,
		Value:     "supervised",
	})
	res, err := h.handleSetConfigOption(params)
	if err != nil {
		t.Fatalf("set_config_option error: %v", err)
	}

	if got := issue1145SessionMode(t, h, sessionID); got != "supervised" {
		t.Fatalf("session mode = %q, want supervised", got)
	}
	if applied := loop.Mode(); applied != "supervised" {
		t.Errorf("active loop mode = %q, want supervised (the loop must follow for #1145)", applied)
	}
	if echo := issue1145ModeValue(t, res); echo != "supervised" {
		t.Errorf("response CurrentValue for mode = %q, want supervised", echo)
	}
}

func TestIssue1145ConfigOptionUnknownSessionErrors(t *testing.T) {
	h := newIssue1145Handler(t)

	params, _ := json.Marshal(SetSessionConfigOptionRequest{
		SessionID: "does-not-exist",
		ConfigID:  sessionConfigMode,
		Value:     "supervised",
	})
	_, err := h.handleSetConfigOption(params)
	if err == nil {
		t.Fatal("set_config_option on unknown session should return an error")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Errorf("error should mention missing session, got: %v", err)
	}
	// The ACP spec asks for "resource not found" with data.sessionId.
	if code := issue1145RequestError(t, err); code != ErrCodeResourceNotFound {
		t.Errorf("error code = %d, want %d", code, ErrCodeResourceNotFound)
	}
}

func TestIssue1145ConfigOptionInvalidModeValueRejected(t *testing.T) {
	h := newIssue1145Handler(t)
	sessionID := issue1145RegisterSession(t, h)
	loop := issue1145AttachLoop(t, h, sessionID)

	params, _ := json.Marshal(SetSessionConfigOptionRequest{
		SessionID: sessionID,
		ConfigID:  sessionConfigMode,
		Value:     "banana",
	})
	_, err := h.handleSetConfigOption(params)
	if err == nil {
		t.Fatal("set_config_option with undeclared value \"banana\" should return an error")
	}
	if code := issue1145RequestError(t, err); code != ErrCodeInvalidParams {
		t.Errorf("error code = %d, want %d (invalid params)", code, ErrCodeInvalidParams)
	}

	if got := issue1145SessionMode(t, h, sessionID); got != "" {
		t.Errorf("invalid value must not be persisted, session mode = %q", got)
	}
	if applied := loop.Mode(); applied != "supervised" {
		t.Errorf("active loop mode = %q after invalid value, want unchanged supervised", applied)
	}
}

func TestIssue1145ConfigOptionValidEchoConsistentWithoutLoop(t *testing.T) {
	h := newIssue1145Handler(t)
	sessionID := issue1145RegisterSession(t, h)

	params, _ := json.Marshal(SetSessionConfigOptionRequest{
		SessionID: sessionID,
		ConfigID:  sessionConfigMode,
		Value:     "bypass",
	})
	res, err := h.handleSetConfigOption(params)
	if err != nil {
		t.Fatalf("set_config_option error: %v", err)
	}

	if got := issue1145SessionMode(t, h, sessionID); got != "bypass" {
		t.Fatalf("session mode = %q, want bypass", got)
	}
	if echo := issue1145ModeValue(t, res); echo != "bypass" {
		t.Errorf("response CurrentValue for mode = %q, want bypass (echo must match applied value)", echo)
	}

	// The mode chosen before the first turn is the one the turn runs with.
	loop := h.agentLoopForSession(h.sessions[sessionID])
	if applied := loop.Mode(); applied != "bypass" {
		t.Errorf("loop created after set_config_option runs in %q, want bypass", applied)
	}
}

func TestIssue1145NonModeConfigOptionRejected(t *testing.T) {
	h := newIssue1145Handler(t)
	sessionID := issue1145RegisterSession(t, h)

	params, _ := json.Marshal(SetSessionConfigOptionRequest{
		SessionID: sessionID,
		ConfigID:  "model",
		Value:     "some-model-id",
	})
	_, err := h.handleSetConfigOption(params)
	if err == nil {
		t.Fatal("set_config_option for an option the agent did not declare should return an error")
	}
	if code := issue1145RequestError(t, err); code != ErrCodeInvalidParams {
		t.Errorf("error code = %d, want %d (invalid params)", code, ErrCodeInvalidParams)
	}
	if !strings.Contains(err.Error(), "model") {
		t.Errorf("error should name the unknown option, got: %v", err)
	}
	if got := issue1145SessionMode(t, h, sessionID); got != "" {
		t.Errorf("a rejected config update must not change the mode, got %q", got)
	}
}

func TestIssue1145LegacyAliasModeValueNormalizes(t *testing.T) {
	h := newIssue1145Handler(t)
	sessionID := issue1145RegisterSession(t, h)

	params, _ := json.Marshal(SetSessionConfigOptionRequest{
		SessionID: sessionID,
		ConfigID:  sessionConfigMode,
		Value:     "auto",
	})
	res, err := h.handleSetConfigOption(params)
	if err != nil {
		t.Fatalf("set_config_option with legacy alias: %v", err)
	}
	if got := issue1145SessionMode(t, h, sessionID); got != "supervised" {
		t.Errorf("legacy alias 'auto' must be stored as supervised, got %q", got)
	}
	if echo := issue1145ModeValue(t, res); echo != "supervised" {
		t.Errorf("response CurrentValue for mode = %q, want supervised", echo)
	}
}

// ---- from zz_issue548_test.go ----

func newIssue548Handler(t *testing.T) *Handler {
	t.Helper()
	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)
	h := NewHandler(&config.Config{}, tool.NewRegistry(), transport, nil)
	h.initialized = true
	dir := t.TempDir()
	h.sessionsDir = dir
	return h
}

func issue548PersistSession(t *testing.T, h *Handler, id, cwd string, updated time.Time) {
	t.Helper()
	s := NewSession(cwd, nil)
	s.ID = id
	s.CreatedAt = updated.Add(-time.Hour)
	s.AddMessage("user", []ContentBlock{{Type: "text", Text: "hello"}})
	dir := workspaceSessionsDir(h.sessionsDir, cwd)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data := SessionData{
		ID:        id,
		CWD:       cwd,
		CreatedAt: s.CreatedAt,
		UpdatedAt: updated,
		Messages:  s.Messages(),
	}
	b, _ := json.Marshal(data)
	if err := os.WriteFile(filepath.Join(dir, id+".json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestIssue548SessionListReadsSaveLayout(t *testing.T) {
	h := newIssue548Handler(t)
	issue548PersistSession(t, h, "sess-alpha", "/tmp/wk", time.Now())
	issue548PersistSession(t, h, "sess-beta", "/tmp/wk", time.Now().Add(-time.Minute))

	params, _ := json.Marshal(ListSessionsRequest{CWD: "/tmp/wk"})
	res, err := h.handleSessionList(params)
	if err != nil {
		t.Fatalf("handleSessionList error: %v", err)
	}
	list := res.(ListSessionsResponse)
	if len(list.Sessions) != 2 {
		t.Fatalf("expected 2 sessions from Save layout, got %d (%+v)", len(list.Sessions), list.Sessions)
	}
	byID := map[string]SessionInfo{}
	for _, s := range list.Sessions {
		byID[s.SessionID] = s
	}
	if _, ok := byID["sess-alpha"]; !ok {
		t.Error("sess-alpha missing from list")
	}
	if _, ok := byID["sess-beta"]; !ok {
		t.Error("sess-beta missing from list")
	}
	if byID["sess-alpha"].CWD != "/tmp/wk" {
		t.Errorf("alpha CWD = %q, want /tmp/wk", byID["sess-alpha"].CWD)
	}
}

func TestIssue548SessionListUnscopedScansAllWorkspaces(t *testing.T) {
	h := newIssue548Handler(t)
	issue548PersistSession(t, h, "sess-w1", "/tmp/wk1", time.Now())
	issue548PersistSession(t, h, "sess-w2", "/tmp/wk2", time.Now())

	params, _ := json.Marshal(ListSessionsRequest{})
	res, err := h.handleSessionList(params)
	if err != nil {
		t.Fatalf("handleSessionList error: %v", err)
	}
	list := res.(ListSessionsResponse)
	if len(list.Sessions) != 2 {
		t.Fatalf("expected 2 sessions across workspaces, got %d", len(list.Sessions))
	}
}

func TestIssue548SessionListSaveThenListIntegration(t *testing.T) {
	h := newIssue548Handler(t)
	s := NewSession(t.TempDir(), nil)
	s.AddMessage("user", []ContentBlock{{Type: "text", Text: "hi"}})
	dir := workspaceSessionsDir(h.sessionsDir, s.CWD)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(dir); err != nil {
		t.Fatalf("Save error: %v", err)
	}
	params, _ := json.Marshal(ListSessionsRequest{CWD: s.CWD})
	res, err := h.handleSessionList(params)
	if err != nil {
		t.Fatal(err)
	}
	list := res.(ListSessionsResponse)
	if len(list.Sessions) != 1 || list.Sessions[0].SessionID != s.ID {
		t.Fatalf("Save+list roundtrip failed: %+v", list.Sessions)
	}
}

func TestIssue548SetModeSurvivesPromptGap(t *testing.T) {
	h := newIssue548Handler(t)

	newParams, _ := json.Marshal(SessionNewParams{CWD: t.TempDir()})
	newRes, err := h.handleSessionNew(newParams)
	if err != nil {
		t.Fatal(err)
	}
	sessionID := newRes.(SessionNewResult).SessionID

	// A turn is in flight: the loop exists and must follow the switch.
	loop := NewAgentLoop(h.cfg, h.toolRegistry, h.transport, h.sessions[sessionID], h.clientCaps, nil)
	h.sessionsMu.Lock()
	h.agentLoops[sessionID] = loop
	h.sessionsMu.Unlock()

	modeParams, _ := json.Marshal(SessionSetModeParams{SessionID: sessionID, ModeID: "bypass"})
	if _, err := h.handleSessionSetMode(modeParams); err != nil {
		t.Fatalf("set_mode error: %v", err)
	}
	if got := loop.Mode(); got != "bypass" {
		t.Fatalf("running loop mode = %q, want bypass", got)
	}

	// The turn ended: the loop is dropped, as after every turn.
	h.sessionsMu.Lock()
	delete(h.agentLoops, sessionID)
	h.sessionsMu.Unlock()

	// The loop created for the next turn starts in the session's mode by
	// itself: nobody re-applies it at prompt time.
	recreated := h.agentLoopForSession(h.sessions[sessionID])
	defer func() {
		h.sessionsMu.Lock()
		delete(h.agentLoops, sessionID)
		h.sessionsMu.Unlock()
	}()
	if got := recreated.Mode(); got != "bypass" {
		t.Fatalf("recreated loop mode = %q, want bypass", got)
	}
	if got := recreated.policy.Mode().String(); got != "bypass" {
		t.Errorf("recreated loop policy mode = %q, want bypass", got)
	}
}

func TestIssue548SetModeWithoutLoopStillRecorded(t *testing.T) {
	h := newIssue548Handler(t)
	newParams, _ := json.Marshal(SessionNewParams{CWD: t.TempDir()})
	newRes, _ := h.handleSessionNew(newParams)
	sessionID := newRes.(SessionNewResult).SessionID

	modeParams, _ := json.Marshal(SessionSetModeParams{SessionID: sessionID, ModeID: "bypass"})
	if _, err := h.handleSessionSetMode(modeParams); err != nil {
		t.Fatalf("set_mode without loop should succeed, got %v", err)
	}
	if got := issue1145SessionMode(t, h, sessionID); got != "bypass" {
		t.Fatalf("session mode = %q, want bypass", got)
	}
}

func TestIssue548CloseDropsSessionAndIsIdempotent(t *testing.T) {
	h := newIssue548Handler(t)
	newParams, _ := json.Marshal(SessionNewParams{CWD: t.TempDir()})
	newRes, _ := h.handleSessionNew(newParams)
	sessionID := newRes.(SessionNewResult).SessionID

	modeParams, _ := json.Marshal(SessionSetModeParams{SessionID: sessionID, ModeID: "auto"})
	if _, err := h.handleSessionSetMode(modeParams); err != nil {
		t.Fatalf("set_mode error: %v", err)
	}

	closeParams, _ := json.Marshal(CloseSessionRequest{SessionID: sessionID})
	if _, err := h.handleSessionClose(closeParams); err != nil {
		t.Fatal(err)
	}
	h.sessionsMu.RLock()
	_, stillThere := h.sessions[sessionID]
	h.sessionsMu.RUnlock()
	if stillThere {
		t.Error("session/close must drop the session")
	}

	// Closing a session that does not exist succeeds (ACP "Errors").
	if _, err := h.handleSessionClose(closeParams); err != nil {
		t.Errorf("closing a closed session should succeed, got %v", err)
	}
}

func TestIssue548FailAllPendingFailsWaiter(t *testing.T) {
	var out bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &out)

	var wg sync.WaitGroup
	wg.Add(1)
	errCh := make(chan error, 1)
	go func() {
		defer wg.Done()
		_, err := transport.SendRequest(context.Background(), "session/request_permission", map[string]any{}, 5*time.Minute)
		errCh <- err
	}()

	deadline := time.Now().Add(2 * time.Second)
	registered := false
	for time.Now().Before(deadline) {
		transport.pendingMu.Lock()
		registered = len(transport.pending) > 0
		transport.pendingMu.Unlock()
		if registered {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !registered {
		t.Fatal("SendRequest never registered a pending entry")
	}

	transport.FailAllPending(fmt.Errorf("client disconnected"))

	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("expected error from SendRequest after FailAllPending")
		}
		if !strings.Contains(err.Error(), "client disconnected") {
			t.Errorf("error = %v, want it to mention 'client disconnected'", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SendRequest still hanging after FailAllPending (would have waited 5min)")
	}
	wg.Wait()
}

// TestIssue548FailAllPendingEmptyIsNoop pins the empty-map path of
// FailAllPending (#548): with no waiter registered, neither a nil nor a real
// error may write anything to the wire and the pending map must stay empty.
func TestIssue548FailAllPendingEmptyIsNoop(t *testing.T) {
	var out bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &out)
	transport.FailAllPending(nil)
	transport.FailAllPending(fmt.Errorf("boom"))

	transport.pendingMu.Lock()
	left := len(transport.pending)
	transport.pendingMu.Unlock()
	if left != 0 {
		t.Errorf("pending map should be empty, has %d", left)
	}
	if out.Len() != 0 {
		t.Errorf("FailAllPending on an empty map wrote %q to the wire", out.String())
	}
}

func TestIssue548RunEOFFailsPendingThenCleansUp(t *testing.T) {
	var out bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &out)
	h := NewHandler(&config.Config{}, tool.NewRegistry(), transport, nil)
	h.initialized = true

	errCh := make(chan error, 1)
	go func() {
		errCh <- h.Run(context.Background())
	}()

	select {
	case err := <-errCh:
		if err != nil {
			t.Errorf("Run on EOF should return nil, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return on EOF")
	}

	transport.pendingMu.Lock()
	left := len(transport.pending)
	transport.pendingMu.Unlock()
	if left != 0 {
		t.Errorf("pending map should be empty after EOF Run, has %d", left)
	}
}

func TestIssue548PromptEnforcesNegotiatedAuthMethod(t *testing.T) {
	h := newIssue548Handler(t)
	newParams, _ := json.Marshal(SessionNewParams{CWD: t.TempDir()})
	newRes, _ := h.handleSessionNew(newParams)
	sessionID := newRes.(SessionNewResult).SessionID

	h.authMu.Lock()
	h.authMethodUsed = "agent"
	h.authenticated = false
	h.authErr = fmt.Errorf("device flow rejected")
	h.authMu.Unlock()

	promptParams, _ := json.Marshal(SessionPromptParams{SessionID: sessionID, Prompt: []ContentBlock{{Type: "text", Text: "hi"}}})
	_, err := h.handleSessionPrompt(promptParams)
	if err == nil {
		t.Fatal("expected prompt to be rejected while negotiated auth method has failed")
	}
	if !strings.Contains(err.Error(), "authentication required (agent)") || !strings.Contains(err.Error(), "device flow rejected") {
		t.Errorf("error = %v, want it to propagate the device-flow failure", err)
	}
}

func TestIssue548PromptRejectedWhileAuthInProgress(t *testing.T) {
	h := newIssue548Handler(t)
	newParams, _ := json.Marshal(SessionNewParams{CWD: t.TempDir()})
	newRes, _ := h.handleSessionNew(newParams)
	sessionID := newRes.(SessionNewResult).SessionID

	h.authMu.Lock()
	h.authMethodUsed = "agent"
	h.authenticated = false
	h.authErr = nil
	h.authMu.Unlock()

	promptParams, _ := json.Marshal(SessionPromptParams{SessionID: sessionID, Prompt: []ContentBlock{{Type: "text", Text: "hi"}}})
	_, err := h.handleSessionPrompt(promptParams)
	if err == nil {
		t.Fatal("expected prompt to be rejected while auth is still in progress")
	}
	if !strings.Contains(err.Error(), "still in progress") {
		t.Errorf("error = %v, want 'still in progress'", err)
	}
}

func TestIssue548PromptAllowedAfterSuccessfulAuth(t *testing.T) {
	h := newIssue548Handler(t)
	newParams, _ := json.Marshal(SessionNewParams{CWD: t.TempDir()})
	newRes, _ := h.handleSessionNew(newParams)
	sessionID := newRes.(SessionNewResult).SessionID

	h.authMu.Lock()
	h.authMethodUsed = "agent"
	h.authenticated = true
	h.authErr = nil
	h.authMu.Unlock()

	promptParams, _ := json.Marshal(SessionPromptParams{SessionID: sessionID, Prompt: []ContentBlock{{Type: "text", Text: "hi"}}})
	res, err := h.handleSessionPrompt(promptParams)
	if err != nil {
		t.Fatalf("prompt should proceed once authenticated, got %v", err)
	}
	deferred, ok := res.(*deferredPrompt)
	if !ok {
		t.Fatalf("expected *deferredPrompt, got %T", res)
	}
	// The response is only written after the turn ends, and the run slot has
	// to be free by then (#6009).
	select {
	case <-deferred.done:
	case <-time.After(5 * time.Second):
		t.Fatal("prompt turn did not report its completion")
	}
	h.sessionsMu.RLock()
	loop := h.agentLoops[sessionID]
	h.sessionsMu.RUnlock()
	if loop != nil {
		loop.Stop()
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		h.sessionsMu.RLock()
		_, running := h.agentLoops[sessionID]
		h.sessionsMu.RUnlock()
		if !running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("agentLoop goroutine for session %s did not exit within 2s; t.TempDir cleanup would race its session-dir writes (#2663)", sessionID)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestIssue548SetModeUnknownSessionStillErrors(t *testing.T) {
	h := newIssue548Handler(t)
	modeParams, _ := json.Marshal(SessionSetModeParams{SessionID: "nope", ModeID: "supervised"})
	_, err := h.handleSessionSetMode(modeParams)
	if err == nil {
		t.Fatal("set_mode on unknown session must error")
	}
	if code := issue1145RequestError(t, err); code != ErrCodeResourceNotFound {
		t.Errorf("error code = %d, want %d (resource not found)", code, ErrCodeResourceNotFound)
	}
}

// ---- from zz_issue752_workspacedirs_test.go ----

func TestSessionCloseDeletesWorkspaceDir(t *testing.T) {
	h := NewHandler(&config.Config{}, tool.NewRegistry(), nil, nil)
	h.initialized = true

	params, _ := json.Marshal(map[string]interface{}{
		"cwd":        t.TempDir(),
		"mcpServers": []interface{}{},
	})
	sidRaw, err := h.handleSessionNew(params)
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}
	sidRes, ok := sidRaw.(SessionNewResult)
	if !ok {
		t.Fatalf("session/new returned %T, want SessionNewResult", sidRaw)
	}
	sid := sidRes.SessionID

	h.sessionsMu.RLock()
	_, inSessions := h.sessions[sid]
	dir, inDirs := h.workspaceDirs[sid]
	h.sessionsMu.RUnlock()
	if !inSessions || !inDirs || dir == "" {
		t.Fatalf("pre-close state: sessions=%v dirs=%v dir=%q", inSessions, inDirs, dir)
	}

	closeParams, _ := json.Marshal(map[string]interface{}{"sessionId": sid})
	if _, err := h.handleSessionClose(closeParams); err != nil {
		t.Fatalf("session/close: %v", err)
	}

	h.sessionsMu.RLock()
	_, inSessions = h.sessions[sid]
	_, inDirs = h.workspaceDirs[sid]
	h.sessionsMu.RUnlock()
	if inSessions {
		t.Error("session entry must be deleted on close")
	}
	if inDirs {
		t.Error("#752: workspaceDirs entry must be deleted on close")
	}
}
