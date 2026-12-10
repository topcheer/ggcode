package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/tool"
)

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

func TestIssue548FailAllPendingEmptyIsNoop(t *testing.T) {
	var out bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &out)
	transport.FailAllPending(nil)
	transport.FailAllPending(fmt.Errorf("boom"))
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
