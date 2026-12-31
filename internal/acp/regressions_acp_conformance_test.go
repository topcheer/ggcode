// acp_conformance regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_acp_conformance_test.go ----

// conformanceScript answers every stream with the same scripted events. It
// drives agent turns through the real loop without a model. With writes set,
// every odd stream asks for one write_file call into writeTo and every even
// one answers with plain text: each turn is then one write, then an answer,
// as in the #6009 provider.
type conformanceScript struct {
	events  []provider.StreamEvent
	writes  bool
	writeTo string
	calls   atomic.Int32
}

func (p *conformanceScript) Name() string { return "conformance-script" }

func (p *conformanceScript) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return &provider.ChatResponse{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("unused")}}}, nil
}

func (p *conformanceScript) CountTokens(context.Context, []provider.Message) (int, error) {
	return 10, nil
}

func (p *conformanceScript) ChatStream(ctx context.Context, _ []provider.Message, _ []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	events := p.events
	if p.writes {
		events = []provider.StreamEvent{
			{Type: provider.StreamEventText, Text: "Done"},
			{Type: provider.StreamEventDone},
		}
		if n := p.calls.Add(1); n%2 == 1 {
			// Each write differs from the last, so every turn has a change to confirm.
			args, _ := json.Marshal(map[string]string{"path": p.writeTo, "content": fmt.Sprintf("hello from tool %d", n)})
			events = []provider.StreamEvent{
				{Type: provider.StreamEventText, Text: "Working"},
				{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: fmt.Sprintf("call-%d", n), Name: "write_file", Arguments: args}},
			}
		}
	}
	ch := make(chan provider.StreamEvent, len(events)+1)
	for _, e := range events {
		ch <- e
	}
	close(ch)
	return ch, nil
}

// newConformanceWire drives a Handler through its real request dispatch, over
// the real agent loop, with the session store and HOME kept out of the user's.
func newConformanceWire(t *testing.T, prov provider.Provider) *issue6009Wire {
	t.Helper()
	cwd := t.TempDir()
	target := filepath.Join(cwd, "out.txt")
	switch p := prov.(type) {
	case *issue6009Provider:
		p.writeTo = target
	case *conformanceScript:
		p.writeTo = target
	}

	buf := &zzSyncBuffer{}
	registry := tool.NewRegistry()
	policy := permission.NewConfigPolicyWithMode(nil, nil, permission.SupervisedMode)
	if err := tool.RegisterBuiltinTools(registry, policy, cwd, nil, nil); err != nil {
		t.Fatalf("register builtin tools: %v", err)
	}
	h := NewHandler(&config.Config{MaxIterations: 5}, registry, NewTransport(strings.NewReader(""), buf), prov)
	h.sessionsDir = t.TempDir()
	h.initialized = true

	w := &issue6009Wire{t: t, buf: buf, h: h, answered: map[int64]bool{}}
	resp, _ := w.call("session/new", map[string]string{"cwd": cwd})
	result, _ := resp["result"].(map[string]interface{})
	w.sessionID, _ = result["sessionId"].(string)
	if w.sessionID == "" {
		t.Fatalf("session/new returned no sessionId: %v", resp)
	}
	return w
}

// conformancePermissionRequests lists the session/request_permission messages
// in msgs, each as its params object.
func conformancePermissionRequests(t *testing.T, msgs []map[string]interface{}) []map[string]interface{} {
	t.Helper()
	var out []map[string]interface{}
	for _, msg := range msgs {
		if msg["method"] != "session/request_permission" {
			continue
		}
		params, ok := msg["params"].(map[string]interface{})
		if !ok {
			t.Fatalf("permission request without params: %v", msg)
		}
		out = append(out, params)
	}
	return out
}

func conformanceToolCall(t *testing.T, req map[string]interface{}) map[string]interface{} {
	t.Helper()
	toolCall, ok := req["toolCall"].(map[string]interface{})
	if !ok {
		t.Fatalf("permission request without toolCall: %v", req)
	}
	return toolCall
}

func conformanceOptionIDs(t *testing.T, req map[string]interface{}) []string {
	t.Helper()
	options, _ := req["options"].([]interface{})
	var ids []string
	for _, o := range options {
		opt, ok := o.(map[string]interface{})
		if !ok {
			t.Fatalf("option is not an object: %v", o)
		}
		ids = append(ids, fmt.Sprint(opt["optionId"]))
	}
	return ids
}

func conformanceOptionKinds(t *testing.T, req map[string]interface{}) map[string]bool {
	t.Helper()
	kinds := map[string]bool{}
	options, _ := req["options"].([]interface{})
	for _, o := range options {
		opt, ok := o.(map[string]interface{})
		if !ok {
			t.Fatalf("option is not an object: %v", o)
		}
		kinds[fmt.Sprint(opt["kind"])] = true
	}
	return kinds
}

func conformanceErrorCode(t *testing.T, resp map[string]interface{}) (float64, map[string]interface{}) {
	t.Helper()
	rpcErr, ok := resp["error"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected a JSON-RPC error, got %v", resp)
	}
	code, _ := rpcErr["code"].(float64)
	data, _ := rpcErr["data"].(map[string]interface{})
	return code, data
}

// conformanceAnswerFirstFor answers the first unanswered permission request
// whose tool call is named toolName with optionID, and reports whether it saw
// one. Requests for other tool calls are left to the wire's auto-approval.
func conformanceAnswerFirstFor(t *testing.T, w *issue6009Wire, toolName, optionID string) map[string]interface{} {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		for _, msg := range w.messages() {
			if msg["method"] != "session/request_permission" {
				continue
			}
			rid, ok := msg["id"].(float64)
			if !ok || w.answered[int64(rid)] {
				continue
			}
			params, _ := msg["params"].(map[string]interface{})
			toolCall, _ := params["toolCall"].(map[string]interface{})
			if fmt.Sprint(toolCall["name"]) != toolName {
				continue
			}
			w.answered[int64(rid)] = true
			raw, err := json.Marshal(map[string]interface{}{
				"outcome": map[string]string{"outcome": "selected", "optionId": optionID},
			})
			if err != nil {
				t.Fatalf("marshal permission response: %v", err)
			}
			// RawResult is what the read loop fills in from the raw message;
			// delivering the response directly bypasses that step.
			w.h.transport.DeliverResponse(&JSONRPCResponse{JSONRPC: "2.0", ID: int64(rid), RawResult: raw})
			return params
		}
		if time.Now().After(deadline) {
			t.Fatalf("no permission request for %s reached the wire; wire so far:\n%s", toolName, w.buf.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSessionSetupSpeaksTheACPSchema(t *testing.T) {
	var buf strings.Builder
	h := NewHandler(&config.Config{DefaultMode: "autopilot"}, tool.NewRegistry(), NewTransport(strings.NewReader(""), &nopWriteCloser{w: &buf}), nil)
	h.initialized = true
	h.sessionsDir = t.TempDir()

	result, err := h.handleSessionNew(json.RawMessage(`{"cwd":` + jsonString(t.TempDir()) + `,"mcpServers":[]}`))
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]interface{}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}

	modes, _ := raw["modes"].(map[string]interface{})
	if modes["currentModeId"] != "bypass" {
		t.Errorf("modes.currentModeId = %v, want bypass (default_mode autopilot normalizes)", modes["currentModeId"])
	}
	available, _ := modes["availableModes"].([]interface{})
	if len(available) != 2 {
		t.Fatalf("modes.availableModes = %v, want supervised and bypass", available)
	}
	for _, legacy := range []string{"modes", "current"} {
		if _, ok := modes[legacy]; ok {
			t.Errorf("modes must not carry the pre-conformance key %q: %v", legacy, modes)
		}
	}

	opts, _ := raw["configOptions"].([]interface{})
	modeOpt, _ := opts[0].(map[string]interface{})
	if modeOpt["category"] != "mode" || modeOpt["currentValue"] != "bypass" {
		t.Errorf("mode config option = %v, want category mode and currentValue bypass", modeOpt)
	}
	choices, _ := modeOpt["options"].([]interface{})
	for _, c := range choices {
		choice, ok := c.(map[string]interface{})
		if !ok {
			t.Fatalf("a mode choice must be an object, got %v", c)
		}
		if choice["value"] == "" || choice["name"] == "" {
			t.Errorf("a mode choice is {value, name} in the schema, got %v", choice)
		}
		if _, ok := choice["id"]; ok {
			t.Errorf("a mode choice must not carry the pre-conformance key \"id\": %v", choice)
		}
	}

	// The request types read the schema's keys and still accept the old ones.
	var auth AuthenticateRequest
	if err := json.Unmarshal([]byte(`{"methodId":"api-key"}`), &auth); err != nil || auth.MethodID != "api-key" {
		t.Errorf("authenticate methodId: %v, %q", err, auth.MethodID)
	}
	if err := json.Unmarshal([]byte(`{"authMethodId":"api-key"}`), &auth); err != nil || auth.MethodID != "api-key" {
		t.Errorf("legacy authenticate authMethodId: %v, %q", err, auth.MethodID)
	}
	var setMode SetSessionModeRequest
	if err := json.Unmarshal([]byte(`{"sessionId":"s","modeId":"bypass"}`), &setMode); err != nil || setMode.ModeID != "bypass" {
		t.Errorf("set_mode modeId: %v, %q", err, setMode.ModeID)
	}
	if err := json.Unmarshal([]byte(`{"sessionId":"s","mode":"bypass"}`), &setMode); err != nil || setMode.ModeID != "bypass" {
		t.Errorf("legacy set_mode mode: %v, %q", err, setMode.ModeID)
	}
	var load LoadSessionRequest
	if err := json.Unmarshal([]byte(`{"sessionId":"s","cwd":"/tmp","mcpServers":[{"name":"m","command":"x"}]}`), &load); err != nil {
		t.Fatal(err)
	}
	if load.CWD != "/tmp" || len(load.MCPServers) != 1 {
		t.Errorf("session/load cwd/mcpServers not read: %+v", load)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

type nopWriteCloser struct {
	w io.Writer
}

func (c *nopWriteCloser) Write(p []byte) (int, error) { return c.w.Write(p) }

func TestSetModeSwitchesTheSessionAndAnnouncesItself(t *testing.T) {
	w := newConformanceWire(t, &conformanceScript{writes: true})
	cwd := w.h.sessions[w.sessionID].CWD
	target := filepath.Join(cwd, "out.txt")

	resp, before := w.call("session/set_mode", map[string]string{"sessionId": w.sessionID, "modeId": "bypass"})
	if _, hasErr := resp["error"]; hasErr {
		t.Fatalf("session/set_mode: %v", resp)
	}
	update := issue6009Find(t, before, UpdateCurrentMode)
	if update["currentModeId"] != "bypass" {
		t.Errorf("current_mode_update = %v, want bypass", update)
	}
	if got := issue1145SessionMode(t, w.h, w.sessionID); got != "bypass" {
		t.Errorf("session mode = %q, want bypass", got)
	}

	// A turn in bypass writes the file without asking anybody.
	resp, before = w.call("session/prompt", w.promptParams())
	if got := issue6009StopReason(t, resp); got != "end_turn" {
		t.Errorf("stopReason = %q, want end_turn", got)
	}
	if reqs := conformancePermissionRequests(t, before); len(reqs) != 0 {
		t.Errorf("bypass must not ask for permission, got %v", reqs)
	}
	if _, err := os.Stat(target); err != nil {
		t.Errorf("the file was not written in bypass: %v", err)
	}
	// The announcement carries the tool's own name in the schema's `name`.
	if call := issue6009Find(t, before, UpdateToolCall); call["name"] != "write_file" {
		t.Errorf("tool_call name = %v, want write_file", call["name"])
	}

	// The legacy key still switches, and is answered in canonical form.
	resp, before = w.call("session/set_mode", map[string]string{"sessionId": w.sessionID, "mode": "auto"})
	if _, hasErr := resp["error"]; hasErr {
		t.Fatalf("legacy session/set_mode: %v", resp)
	}
	if update := issue6009Find(t, before, UpdateCurrentMode); update["currentModeId"] != "supervised" {
		t.Errorf("legacy alias auto must be announced as supervised, got %v", update)
	}
}

func TestSupervisedSessionConfirmsTheWriteItIsAbout(t *testing.T) {
	w := newConformanceWire(t, &conformanceScript{writes: true})
	cwd := w.h.sessions[w.sessionID].CWD

	_, before := w.call("session/prompt", w.promptParams())

	reqs := conformancePermissionRequests(t, before)
	if len(reqs) != 1 {
		t.Fatalf("supervised must confirm the file write once, got %d requests: %v", len(reqs), reqs)
	}
	toolCall := conformanceToolCall(t, reqs[0])
	// The request names the call: the client shows it under the tool call the
	// stream already announced (tool_call toolCallId "call-1").
	if toolCall["toolCallId"] != "call-1" {
		t.Errorf("toolCallId = %v, want call-1 (the id of the announced tool call)", toolCall["toolCallId"])
	}
	if toolCall["kind"] != "edit" || toolCall["status"] != "pending" {
		t.Errorf("toolCall = %v, want kind edit and status pending", toolCall)
	}
	locations, _ := toolCall["locations"].([]interface{})
	if len(locations) != 1 {
		t.Errorf("toolCall.locations = %v, want the file", toolCall["locations"])
	}
	rawInput, isObject := toolCall["rawInput"].(map[string]interface{})
	if !isObject {
		t.Fatalf("rawInput is not an object: %v", toolCall["rawInput"])
	}
	if !strings.Contains(fmt.Sprint(rawInput["diff"]), "hello from tool") {
		t.Errorf("rawInput should carry the diff being written, got %v", rawInput)
	}
	if got := conformanceOptionIDs(t, reqs[0]); strings.Join(got, ",") != "allow,reject" {
		t.Errorf("options = %v, want allow,reject as in the app's diff confirmation", got)
	}
	if _, err := os.Stat(filepath.Join(cwd, "out.txt")); err != nil {
		t.Errorf("an allowed write must land: %v", err)
	}
}

func TestApprovalRequestNamesTheCallAndAlwaysAllowPersists(t *testing.T) {
	// "Always allow" is written to the rules file every front-end shares; keep
	// that file out of the other tests' way.
	t.Setenv("HOME", t.TempDir())
	w := newConformanceWire(t, &conformanceScript{writes: true})
	h := w.h

	// Gate write_file for this session, as a configured tools rule would.
	loop := h.agentLoopForSession(h.sessions[w.sessionID])
	loop.policy.SetOverride("write_file", permission.Ask)

	promptID := w.send("session/prompt", w.promptParams())

	// The approval request comes first and is about one identified tool call.
	req := conformanceAnswerFirstFor(t, w, "write_file", permissionOptionAllowAlways)
	toolCall := conformanceToolCall(t, req)
	if toolCall["toolCallId"] != "call-1" {
		t.Errorf("toolCallId = %v, want call-1", toolCall["toolCallId"])
	}
	if toolCall["status"] != "pending" {
		t.Errorf("status = %v, want pending", toolCall["status"])
	}
	if !strings.Contains(fmt.Sprint(toolCall["rawInput"]), "out.txt") {
		t.Errorf("rawInput should carry the call's arguments, got %v", toolCall["rawInput"])
	}
	kinds := conformanceOptionKinds(t, req)
	if !kinds["allow_once"] || !kinds["allow_always"] || !kinds["reject_once"] {
		t.Errorf("options kinds = %v, want allow_once, allow_always and reject_once", kinds)
	}

	resp, _ := w.await(promptID)
	if got := issue6009StopReason(t, resp); got != "end_turn" {
		t.Fatalf("stopReason = %q, want end_turn; wire:\n%s", got, w.buf.String())
	}

	// The decision is a rule now: on this policy, and in the shared file.
	if d, _ := loop.policy.Check("write_file", json.RawMessage(`{"path":"/tmp/x"}`)); d != permission.Allow {
		t.Errorf("write_file = %v after always-allow, want allow", d)
	}
	rules := permission.LoadRules(permission.RulesFilePath(config.ConfigDir()))
	if rules.ToolOverrides["write_file"] != "allow" {
		t.Errorf("rules file = %+v, want write_file allow", rules.ToolOverrides)
	}

	// A later turn builds its policy from that file: the tool is not approved
	// again (the write confirmation is a separate request).
	mark := w.consumed
	resp, _ = w.call("session/prompt", w.promptParams())
	if got := issue6009StopReason(t, resp); got != "end_turn" {
		t.Fatalf("second turn stopReason = %q", got)
	}
	var later []map[string]interface{}
	for _, req := range conformancePermissionRequests(t, w.bufMessagesFrom(mark)) {
		later = append(later, conformanceToolCall(t, req))
	}
	if len(later) != 1 || later[0]["name"] != nil {
		t.Errorf("second turn permission requests = %v, want only the write confirmation", later)
	}
}

func TestRejectedApprovalDoesNotRunTheTool(t *testing.T) {
	w := newConformanceWire(t, &conformanceScript{writes: true})
	h := w.h
	cwd := h.sessions[w.sessionID].CWD
	loop := h.agentLoopForSession(h.sessions[w.sessionID])
	loop.policy.SetOverride("write_file", permission.Ask)

	promptID := w.send("session/prompt", w.promptParams())
	conformanceAnswerFirstFor(t, w, "write_file", permissionOptionReject)

	resp, _ := w.await(promptID)
	if got := issue6009StopReason(t, resp); got != "end_turn" {
		t.Fatalf("stopReason = %q, want end_turn", got)
	}
	if _, err := os.Stat(filepath.Join(cwd, "out.txt")); !os.IsNotExist(err) {
		t.Errorf("a rejected write must not touch the file: %v", err)
	}
	// A rejection is not an "always" decision.
	if d, _ := loop.policy.Check("write_file", json.RawMessage(`{"path":"/tmp/x"}`)); d != permission.Ask {
		t.Errorf("write_file = %v after a one-time rejection, want ask", d)
	}
}

func TestWriteConfirmationCapsTheDiffItCarries(t *testing.T) {
	req := writePermissionRequest(context.Background(), &AgentLoop{}, "/tmp/big.txt",
		strings.Repeat("é", writePreviewMaxBytes/2+100))
	var rawInput map[string]string
	if err := json.Unmarshal(req.ToolCall.RawInput, &rawInput); err != nil {
		t.Fatalf("rawInput: %v", err)
	}
	if !strings.Contains(rawInput["diff"], "diff truncated") {
		t.Errorf("a diff past the cap must say so, got %d bytes", len(rawInput["diff"]))
	}
	if len(rawInput["diff"]) > writePreviewMaxBytes+64 {
		t.Errorf("diff on the wire = %d bytes, want at most %d", len(rawInput["diff"]), writePreviewMaxBytes)
	}
	// A short diff travels whole.
	small := writePermissionRequest(context.Background(), &AgentLoop{}, "/tmp/a.txt", "+ a\n")
	if !strings.Contains(string(small.ToolCall.RawInput), "+ a") || strings.Contains(string(small.ToolCall.RawInput), "truncated") {
		t.Errorf("a short diff must not be touched: %s", small.ToolCall.RawInput)
	}
}

// bufMessagesFrom lists every wire message from the given index on, without
// touching what the wire counts as consumed.
func (w *issue6009Wire) bufMessagesFrom(mark int) []map[string]interface{} {
	w.t.Helper()
	var out []map[string]interface{}
	for i, line := range strings.Split(strings.TrimSpace(w.buf.String()), "\n") {
		if i < mark || line == "" {
			continue
		}
		var msg map[string]interface{}
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			w.t.Fatalf("agent wrote a line that is not JSON: %q", line)
		}
		out = append(out, msg)
	}
	return out
}

func TestBadRequestsGetTheSpecsErrorCodes(t *testing.T) {
	w := newConformanceWire(t, &conformanceScript{})

	// An unknown mode is invalid parameters (-32602) and says what is available.
	resp, _ := w.call("session/set_mode", map[string]string{"sessionId": w.sessionID, "modeId": "banana"})
	code, _ := conformanceErrorCode(t, resp)
	if float64(ErrCodeInvalidParams) != code {
		t.Errorf("unknown mode: code = %v, want %v; %v", code, ErrCodeInvalidParams, resp)
	}
	rpcErr, _ := resp["error"].(map[string]interface{})
	if !strings.Contains(fmt.Sprint(rpcErr["message"]), "supervised") {
		t.Errorf("the error should list the available modes, got %v", rpcErr["message"])
	}

	// An unknown session is "resource not found" (-32002) with data.sessionId.
	resp, _ = w.call("session/set_mode", map[string]string{"sessionId": "does-not-exist", "modeId": "bypass"})
	code, data := conformanceErrorCode(t, resp)
	if float64(ErrCodeResourceNotFound) != code || data["sessionId"] != "does-not-exist" {
		t.Errorf("unknown session: code = %v data = %v, want %v and data.sessionId; %v", code, data, ErrCodeResourceNotFound, resp)
	}

	// An option the agent did not declare is rejected, not silently applied.
	resp, _ = w.call("session/set_config_option", map[string]string{"sessionId": w.sessionID, "configId": "model", "value": "x"})
	code, _ = conformanceErrorCode(t, resp)
	if float64(ErrCodeInvalidParams) != code {
		t.Errorf("unknown config option: code = %v, want %v; %v", code, ErrCodeInvalidParams, resp)
	}

	// A mode the app treats as internal is not switchable from a client.
	resp, _ = w.call("session/set_config_option", map[string]string{"sessionId": w.sessionID, "configId": "mode", "value": "plan"})
	code, _ = conformanceErrorCode(t, resp)
	if float64(ErrCodeInvalidParams) != code {
		t.Errorf("mode plan: code = %v, want %v; %v", code, ErrCodeInvalidParams, resp)
	}

	// Nothing above changed the session's mode.
	if got := issue1145SessionMode(t, w.h, w.sessionID); got != "" {
		t.Errorf("rejected requests must not set a mode, got %q", got)
	}
}

func TestSwitchModeToolDrivesTheSessionPolicy(t *testing.T) {
	cfg := &config.Config{MaxIterations: 5}
	registry := tool.NewRegistry()
	if err := tool.RegisterBuiltinTools(registry, permission.NewConfigPolicyWithMode(nil, nil, permission.SupervisedMode), t.TempDir(), nil, nil); err != nil {
		t.Fatal(err)
	}
	session := NewSession(t.TempDir(), nil)
	session.SetMode("supervised")
	al := NewAgentLoop(cfg, registry, NewTransport(strings.NewReader(""), &nopWriteCloser{w: io.Discard}), session, ClientCapabilities{}, nil)

	// The registry's switch_mode tool was built with another policy; through
	// the context it must still act on this session.
	switchTool, ok := registry.Get("switch_mode")
	if !ok {
		t.Fatal("switch_mode not found in registry")
	}
	var announced []string
	al.onModeChanged = func(mode string) { announced = append(announced, mode) }

	// A rule set on the session must survive the switch.
	al.policy.SetOverride("write_file", permission.Deny)
	policyBefore := al.policy

	ctx := tool.WithModeSwitcher(context.Background(), sessionModeSwitcher{al: al})
	args, _ := json.Marshal(map[string]string{"mode": "autopilot", "description": "test"})
	result, err := switchTool.Execute(ctx, args)
	if err != nil {
		t.Fatalf("switch_mode: %v", err)
	}
	if result.IsError {
		t.Fatalf("switch_mode failed: %s", result.Content)
	}
	if got := al.PermissionMode(); got != permission.BypassMode {
		t.Errorf("session mode = %v after the model switched to bypass, want bypass", got)
	}
	if al.policy != policyBefore {
		t.Error("switching must keep the session's policy object")
	}
	if d, _ := al.policy.Check("write_file", json.RawMessage(`{"path":"/tmp/x"}`)); d != permission.Deny {
		t.Errorf("a session rule must survive the switch, got %v", d)
	}
	if strings.Join(announced, ",") != "bypass" {
		t.Errorf("the handler must be told about the model's switch, got %v", announced)
	}
}

func TestTurnEndReportsHowTheModelStopped(t *testing.T) {
	cases := []struct {
		name   string
		events []provider.StreamEvent
		want   string
	}{
		{
			name: "output limit",
			events: []provider.StreamEvent{
				{Type: provider.StreamEventText, Text: "cut"},
				{Type: provider.StreamEventDone, Truncated: true},
			},
			want: string(StopReasonMaxTokens),
		},
		{
			name: "provider refusal",
			events: []provider.StreamEvent{
				{Type: provider.StreamEventDone, PolicyBlocked: true},
			},
			want: string(StopReasonRefusal),
		},
		{
			name: "model done",
			events: []provider.StreamEvent{
				{Type: provider.StreamEventText, Text: "ok"},
				{Type: provider.StreamEventDone},
			},
			want: string(StopReasonEndTurn),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newConformanceWire(t, &conformanceScript{events: tc.events})
			resp, _ := w.call("session/prompt", w.promptParams())
			if got := issue6009StopReason(t, resp); got != tc.want {
				t.Errorf("stopReason = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReasoningIsStreamedAsThought(t *testing.T) {
	w := newConformanceWire(t, &conformanceScript{events: []provider.StreamEvent{
		{Type: provider.StreamEventReasoning, Text: "weighing options"},
		{Type: provider.StreamEventText, Text: "answer"},
		{Type: provider.StreamEventDone},
	}})
	_, before := w.call("session/prompt", w.promptParams())

	thought := issue6009Find(t, before, UpdateAgentThoughtChunk)
	content, _ := thought["content"].(map[string]interface{})
	if content["type"] != "text" || content["text"] != "weighing options" {
		t.Errorf("agent_thought_chunk = %v, want the reasoning text", thought)
	}
	types := issue6009UpdateTypes(before)
	// The title the first user message yields is announced as soon as the
	// message arrives, before the model's first token; what follows is the
	// turn itself.
	if want := "session_info_update,agent_thought_chunk,agent_message_chunk"; strings.Join(issue6009WithoutUsage(types), ",") != want {
		t.Errorf("update order = %v, want %v", types, want)
	}
}

func TestStoppingATurnLeavesNoErrorLineInTheReply(t *testing.T) {
	// The user pressed Stop: the turn ends with stopReason "cancelled". The
	// reply must not gain a "context canceled" line on top of that.
	w := newConformanceWire(t, &conformanceScript{events: []provider.StreamEvent{
		{Type: provider.StreamEventText, Text: "partial answer"},
		{Type: provider.StreamEventError, Error: context.Canceled},
	}})
	resp, before := w.call("session/prompt", w.promptParams())
	for _, msg := range before {
		if msg["method"] == "session/update" && strings.Contains(fmt.Sprint(msg["params"]), "canceled") {
			t.Errorf("a stopped turn must not put the cancellation into the reply: %v", msg["params"])
		}
	}
	if _, hasErr := resp["error"]; !hasErr && issue6009StopReason(t, resp) != string(StopReasonCancelled) {
		t.Errorf("a stopped turn ends as cancelled, got %v", resp)
	}
}

func TestAFailedTurnStillSaysWhy(t *testing.T) {
	// A real failure is different: the cause stays visible in the chat.
	w := newConformanceWire(t, &conformanceScript{events: []provider.StreamEvent{
		{Type: provider.StreamEventError, Error: errors.New("provider exploded")},
	}})
	_, before := w.call("session/prompt", w.promptParams())
	chunk := issue6009Find(t, before, UpdateAgentMessageChunk)
	content, _ := chunk["content"].(map[string]interface{})
	if !strings.Contains(fmt.Sprint(content["text"]), "provider exploded") {
		t.Errorf("a failed turn must show its cause, got %v", chunk)
	}
}

func TestFirstUserMessageTitlesTheSession(t *testing.T) {
	w := newConformanceWire(t, &conformanceScript{events: []provider.StreamEvent{{Type: provider.StreamEventText, Text: "ok"}, {Type: provider.StreamEventDone}}})
	w.h.sessions[w.sessionID].AddMessage("user", []ContentBlock{{Type: "text", Text: "  Fix the   login bug\nplease"}})

	_, before := w.call("session/prompt", w.promptParams())
	info := issue6009Find(t, before, UpdateSessionInfo)
	if info["title"] != "Fix the login bug" {
		t.Errorf("session_info_update title = %v, want the first user line", info)
	}

	// Announced once: a second turn does not repeat it.
	resp, before := w.call("session/prompt", w.promptParams())
	if got := issue6009StopReason(t, resp); got != "end_turn" {
		t.Fatalf("stopReason = %q", got)
	}
	for _, kind := range issue6009UpdateTypes(before) {
		if kind == UpdateSessionInfo {
			t.Error("the title must be announced only the first time")
		}
	}

	var listed []SessionInfo
	for _, dir := range w.h.sessionSearchDirs("") {
		listed = append(listed, readSessionInfos(dir)...)
	}
	found := false
	for _, s := range listed {
		if s.SessionID == w.sessionID {
			found = true
			if s.Title != "Fix the login bug" {
				t.Errorf("session/list title = %q, want the derived title", s.Title)
			}
		}
	}
	if !found {
		t.Errorf("session/list did not return the session: %+v", listed)
	}
}

func TestSessionLoadFollowsTheClientCwdAndKeepsTheMode(t *testing.T) {
	h := newIssue1145Handler(t)
	oldCWD, newCWD := t.TempDir(), t.TempDir()
	session := NewSession(oldCWD, nil)
	session.SetMode("bypass")
	session.AddMessage("user", []ContentBlock{{Type: "text", Text: "hello"}})
	oldDir := workspaceSessionsDir(h.sessionsDir, oldCWD)
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := session.Save(oldDir); err != nil {
		t.Fatal(err)
	}

	params, _ := json.Marshal(map[string]interface{}{
		"sessionId":  session.ID,
		"cwd":        newCWD,
		"mcpServers": []map[string]string{},
	})
	result, err := h.handleSessionLoad(params)
	if err != nil {
		t.Fatalf("session/load: %v", err)
	}
	load := result.(SessionLoadResult)
	// The mode the session was left in wins over the configured default.
	if load.Modes == nil || load.Modes.CurrentModeID != "bypass" {
		t.Errorf("session/load modes = %+v, want current bypass", load.Modes)
	}

	h.sessionsMu.RLock()
	loaded := h.sessions[session.ID]
	h.sessionsMu.RUnlock()
	if loaded == nil || loaded.CWD != newCWD {
		t.Fatalf("loaded session cwd = %v, want the client's %q", loaded, newCWD)
	}

	// The stored session follows: a copy in the new directory, none left behind.
	if _, err := os.Stat(filepath.Join(workspaceSessionsDir(h.sessionsDir, newCWD), session.ID+".json")); err != nil {
		t.Errorf("session was not stored under the new cwd: %v", err)
	}
	if _, err := os.Stat(filepath.Join(oldDir, session.ID+".json")); !os.IsNotExist(err) {
		t.Errorf("the old copy must be gone, got %v", err)
	}
}

func TestLegacySessionFilesStillLoadAndListWithTitle(t *testing.T) {
	h := newIssue1145Handler(t)
	cwd := t.TempDir()
	id := "0123456789abcdef0123456789abcdef"
	dir := workspaceSessionsDir(h.sessionsDir, cwd)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// A file as an older build wrote it: no title, image keys imageMime/imageData.
	legacy := fmt.Sprintf(`{
		"id": %q, "cwd": %q,
		"createdAt": "2026-01-01T00:00:00Z", "updatedAt": "2026-01-01T00:00:00Z",
		"messages": [
			{"role": "user", "content": [
				{"type": "text", "text": "Sort the imports"},
				{"type": "image", "imageMime": "image/png", "imageData": "aGk="}
			]},
			{"role": "assistant", "content": [{"type": "text", "text": "done"}]}
		]
	}`, id, cwd)
	if err := os.WriteFile(filepath.Join(dir, id+".json"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}

	listed := readSessionInfos(dir)
	if len(listed) != 1 || listed[0].Title != "Sort the imports" {
		t.Fatalf("session/list = %+v, want one session titled by its first user message", listed)
	}

	params, _ := json.Marshal(map[string]interface{}{"sessionId": id, "mcpServers": []map[string]string{}})
	if _, err := h.handleSessionLoad(params); err != nil {
		t.Fatalf("session/load of a legacy file: %v", err)
	}
	h.sessionsMu.RLock()
	loaded := h.sessions[id]
	h.sessionsMu.RUnlock()
	if loaded == nil {
		t.Fatal("session was not registered by session/load")
	}
	blocks := loaded.Messages()[0].Content
	if len(blocks) != 2 || blocks[1].ImageMIME != "image/png" || blocks[1].ImageData != "aGk=" {
		t.Fatalf("legacy image block = %+v, want its mime and data read", blocks)
	}
}

func TestSessionPolicyIsTheApplicationsInteractivePolicy(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := &config.Config{
		ToolPerms:   map[string]config.ToolPermission{"write_file": "ask", "read_file": "deny"},
		DefaultMode: "autopilot",
		AllowedDirs: []string{"."},
	}
	cwd := t.TempDir()

	policy := sessionPermissionPolicy(cfg, cwd)
	// tools.<name>.permission rules
	if d, _ := policy.Check("write_file", json.RawMessage(`{"path":"/tmp/x"}`)); d != permission.Ask {
		t.Errorf("write_file = %v, want ask from tools.write_file.permission", d)
	}
	if d, _ := policy.Check("read_file", json.RawMessage(`{"path":"/tmp/x"}`)); d != permission.Deny {
		t.Errorf("read_file = %v, want deny from tools.read_file.permission", d)
	}
	// default_mode, normalized
	if policy.Mode() != permission.BypassMode {
		t.Errorf("mode = %v, want bypass from default_mode autopilot", policy.Mode())
	}
	// allowed_dirs entries resolve against the session's directory ("." is it)
	if !policy.AllowedPath(filepath.Join(cwd, "note.txt")) {
		t.Errorf("%s is outside the allowed dirs, want \".\" to resolve to the session directory", filepath.Join(cwd, "note.txt"))
	}
	if policy.AllowedPath(filepath.Join(t.TempDir(), "elsewhere.txt")) {
		t.Error("a file outside the allowed dirs must not be allowed")
	}

	// A persisted always-allow rule applies to the next session.
	rulesFile := &permission.PermissionRulesFile{
		ToolOverrides:        map[string]string{"run_command": "allow"},
		CommandAllowPatterns: []string{},
		CommandDenyPatterns:  []string{},
	}
	if err := permission.SaveRules(permission.RulesFilePath(config.ConfigDir()), rulesFile); err != nil {
		t.Fatal(err)
	}
	next := sessionPermissionPolicy(cfg, cwd)
	if d, _ := next.Check("run_command", json.RawMessage(`{"command":"ls"}`)); d != permission.Allow {
		t.Errorf("run_command = %v, want allow from the persisted rules", d)
	}

	// No config: still a usable supervised policy.
	if fallback := sessionPermissionPolicy(nil, cwd); fallback == nil || fallback.Mode() != permission.SupervisedMode {
		t.Errorf("policy without config = %v, want supervised", fallback)
	}
}

// conformanceErrReader blocks until closed, then fails as a closed stdin does:
// closing the input does not wake the read, which is why Run must not sit in it.
type conformanceErrReader struct {
	once   sync.Once
	closed chan struct{}
}

func (r *conformanceErrReader) Read([]byte) (int, error) {
	<-r.closed
	return 0, errors.New("read |0: file already closed")
}

func (r *conformanceErrReader) Close() error {
	r.once.Do(func() { close(r.closed) })
	return nil
}

func TestRunReturnsWhenCancelledWhileWaitingForInput(t *testing.T) {
	// The read never returns while the test waits: only the context can end Run.
	reader := &conformanceErrReader{closed: make(chan struct{})}
	t.Cleanup(func() { _ = reader.Close() }) // lets the reader goroutine finish
	out := &nopWriteCloser{w: io.Discard}
	h := NewHandler(&config.Config{}, tool.NewRegistry(), NewTransport(reader, out), nil)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- h.Run(ctx) }()
	time.Sleep(50 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("a cancelled Run is a normal shutdown, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run stayed blocked in its read after the context was cancelled")
	}
}

func TestRunSurvivesALineThatIsNotJSONRPC(t *testing.T) {
	var out strings.Builder
	input := "this is not json-rpc\n" +
		`{"jsonrpc":"2.0","id":3,"method":"nonexistent/method","params":{}}` + "\n"
	h := NewHandler(&config.Config{}, tool.NewRegistry(), NewTransport(strings.NewReader(input), &nopWriteCloser{w: &out}), nil)
	h.initialized = true

	if err := h.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	var resp JSONRPCResponse
	if err := json.Unmarshal([]byte(strings.TrimSpace(out.String())), &resp); err != nil {
		t.Fatalf("the request after the bad line was not answered; agent wrote %q", out.String())
	}
	if resp.Error == nil || resp.Error.Code != ErrCodeMethodNotFound {
		t.Errorf("error = %+v, want method not found for the request after the bad line", resp.Error)
	}
}

func TestRequestsBeforeInitializeAreRejected(t *testing.T) {
	var buf strings.Builder
	h := NewHandler(&config.Config{}, tool.NewRegistry(), NewTransport(strings.NewReader(""), &nopWriteCloser{w: &buf}), nil)

	h.handleRequest(context.Background(), &JSONRPCRequest{JSONRPC: "2.0", ID: 7, Method: "session/list", Params: json.RawMessage(`{}`)})

	var resp JSONRPCResponse
	if err := json.Unmarshal([]byte(buf.String()), &resp); err != nil {
		t.Fatalf("agent wrote %q", buf.String())
	}
	if resp.Error == nil || resp.Error.Code != ErrCodeInvalidRequest {
		t.Errorf("error = %+v, want code %d before initialize", resp.Error, ErrCodeInvalidRequest)
	}
}
