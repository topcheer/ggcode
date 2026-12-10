package acp

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/tool"
)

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
