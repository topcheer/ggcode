package acp

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// issue6009Provider is a scripted streaming provider: the first stream asks
// for one write_file call, every later stream answers with plain text. That is
// enough to drive a complete agent turn through the real tool loop.
type issue6009Provider struct {
	calls   atomic.Int32
	fail    error         // returned by the first ChatStream when set
	hold    chan struct{} // first stream waits here when set (cancel tests)
	entered chan struct{} // closed when the first stream starts
	writeTo string
}

func (p *issue6009Provider) Name() string { return "issue6009" }

func (p *issue6009Provider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return &provider.ChatResponse{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("unused")}}}, nil
}

func (p *issue6009Provider) CountTokens(context.Context, []provider.Message) (int, error) {
	return 10, nil
}

func (p *issue6009Provider) ChatStream(ctx context.Context, _ []provider.Message, _ []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	if p.calls.Add(1) == 1 {
		if p.fail != nil {
			return nil, p.fail
		}
		if p.entered != nil {
			close(p.entered)
		}
	}
	ch := make(chan provider.StreamEvent, 4)
	go func() {
		defer close(ch)
		if ctx.Err() != nil {
			return
		}
		if p.calls.Load() == 1 {
			if p.hold != nil {
				select {
				case <-p.hold:
				case <-ctx.Done():
					return
				}
			}
			args, _ := json.Marshal(map[string]string{"path": p.writeTo, "content": "hello from tool"})
			ch <- provider.StreamEvent{Type: provider.StreamEventText, Text: "Working"}
			ch <- provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "call-1", Name: "write_file", Arguments: args}}
			return
		}
		ch <- provider.StreamEvent{Type: provider.StreamEventText, Text: "Done"}
		ch <- provider.StreamEvent{Type: provider.StreamEventDone}
	}()
	return ch, nil
}

// issue6009Wire drives a Handler through its real request dispatch and keeps
// everything the agent wrote, in wire order.
type issue6009Wire struct {
	t         *testing.T
	buf       *zzSyncBuffer
	h         *Handler
	nextID    int
	consumed  int
	sessionID string
	answered  map[int64]bool // agent-side permission requests already allowed
}

func newIssue6009Wire(t *testing.T, prov *issue6009Provider) *issue6009Wire {
	t.Helper()
	cwd := t.TempDir()
	prov.writeTo = filepath.Join(cwd, "out.txt")

	buf := &zzSyncBuffer{}
	registry := tool.NewRegistry()
	policy := permission.NewConfigPolicyWithMode(nil, nil, permission.AutoMode)
	if err := tool.RegisterBuiltinTools(registry, policy, cwd, nil, nil); err != nil {
		t.Fatalf("register builtin tools: %v", err)
	}
	h := NewHandler(&config.Config{MaxIterations: 5}, registry, NewTransport(strings.NewReader(""), buf), prov)
	// Keep the session store out of the real ~/.ggcode.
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

func (w *issue6009Wire) messages() []map[string]interface{} {
	w.t.Helper()
	var out []map[string]interface{}
	for _, line := range strings.Split(strings.TrimSpace(w.buf.String()), "\n") {
		if line == "" {
			continue
		}
		var msg map[string]interface{}
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			w.t.Fatalf("agent wrote a line that is not JSON: %q", line)
		}
		out = append(out, msg)
	}
	if len(out) < w.consumed {
		w.t.Fatalf("wire shrank: %d messages, %d consumed", len(out), w.consumed)
	}
	return out[w.consumed:]
}

// send dispatches a request and returns its id without waiting for the answer.
func (w *issue6009Wire) send(method string, params interface{}) int {
	w.t.Helper()
	w.nextID++
	raw, err := json.Marshal(params)
	if err != nil {
		w.t.Fatalf("marshal %s params: %v", method, err)
	}
	w.h.handleRequest(context.Background(), &JSONRPCRequest{JSONRPC: "2.0", ID: w.nextID, Method: method, Params: raw})
	return w.nextID
}

// allowPendingPermissions answers the agent's permission requests the way a
// client that approves everything would.
func (w *issue6009Wire) allowPendingPermissions() {
	w.t.Helper()
	for _, msg := range w.messages() {
		if msg["method"] != "session/request_permission" {
			continue
		}
		id, ok := msg["id"].(float64)
		if !ok || w.answered[int64(id)] {
			continue
		}
		w.answered[int64(id)] = true
		// Exactly what a client puts on the wire when the user clicks Allow.
		// RawResult is what the read loop would fill in from the raw message;
		// delivering the response directly bypasses that step.
		raw, err := json.Marshal(map[string]interface{}{
			"outcome": map[string]string{"outcome": "selected", "optionId": "allow"},
		})
		if err != nil {
			w.t.Fatalf("marshal permission response: %v", err)
		}
		w.h.transport.DeliverResponse(&JSONRPCResponse{JSONRPC: "2.0", ID: int64(id), RawResult: raw})
	}
}

// await waits for the response to id and returns it together with every
// message that reached the wire before it.
func (w *issue6009Wire) await(id int) (map[string]interface{}, []map[string]interface{}) {
	w.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		w.allowPendingPermissions()
		msgs := w.messages()
		for i, msg := range msgs {
			// The agent's own requests carry an id too; only a message without
			// a method is the answer to ours.
			if _, hasMethod := msg["method"]; hasMethod {
				continue
			}
			if got, ok := msg["id"].(float64); ok && int(got) == id {
				w.consumed += i + 1
				return msg, msgs[:i]
			}
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("no response to request %d; wire so far:\n%s", id, w.buf.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (w *issue6009Wire) call(method string, params interface{}) (map[string]interface{}, []map[string]interface{}) {
	w.t.Helper()
	return w.await(w.send(method, params))
}

func (w *issue6009Wire) promptParams() map[string]interface{} {
	return map[string]interface{}{
		"sessionId": w.sessionID,
		"prompt":    []map[string]string{{"type": "text", "text": "write it"}},
	}
}

func issue6009StopReason(t *testing.T, resp map[string]interface{}) string {
	t.Helper()
	result, ok := resp["result"].(map[string]interface{})
	if !ok {
		t.Fatalf("session/prompt response has no result object (this is the #6009 wire bug): %v", resp)
	}
	reason, _ := result["stopReason"].(string)
	return reason
}

// issue6009UpdateTypes lists sessionUpdate types of the session/update
// notifications in msgs, in order.
func issue6009UpdateTypes(msgs []map[string]interface{}) []string {
	var types []string
	for _, msg := range msgs {
		if msg["method"] != "session/update" {
			continue
		}
		params, _ := msg["params"].(map[string]interface{})
		update, _ := params["update"].(map[string]interface{})
		kind, _ := update["sessionUpdate"].(string)
		types = append(types, kind)
	}
	return types
}

func issue6009Find(t *testing.T, msgs []map[string]interface{}, updateType string) map[string]interface{} {
	t.Helper()
	for _, msg := range msgs {
		params, _ := msg["params"].(map[string]interface{})
		if params == nil {
			continue
		}
		update, _ := params["update"].(map[string]interface{})
		if update["sessionUpdate"] == updateType {
			return update
		}
	}
	t.Fatalf("no %s update in %v", updateType, msgs)
	return nil
}

// issue6009WithoutUsage drops the usage_update notifications: they report
// context and cost after each model response and are not part of the
// conversation's order.
func issue6009WithoutUsage(types []string) []string {
	var out []string
	for _, kind := range types {
		if kind != UpdateUsage {
			out = append(out, kind)
		}
	}
	return out
}

func TestIssue6009_PromptResponseEndsTheTurn(t *testing.T) {
	w := newIssue6009Wire(t, &issue6009Provider{})

	resp, before := w.call("session/prompt", w.promptParams())

	// A client ends the turn as soon as it reads the response, so everything
	// the turn produced has to be on the wire before it - the title derived
	// from the first user message included, which goes out as soon as the
	// message arrives rather than at the end of the turn.
	want := []string{"session_info_update", "agent_message_chunk", "tool_call", "tool_call_update", "agent_message_chunk"}
	if got := issue6009WithoutUsage(issue6009UpdateTypes(before)); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("updates before the response = %v, want %v", got, want)
	}
	// The response ends the turn. The agent must not announce that with a
	// notification of its own: session/prompt_complete was never in the ACP
	// schema, and official clients report it as an unknown method.
	for _, msg := range before {
		if msg["method"] == "session/prompt_complete" {
			t.Fatalf("the agent still sends session/prompt_complete: %v", msg)
		}
	}
	if got := issue6009StopReason(t, resp); got != "end_turn" {
		t.Errorf("stopReason = %q, want end_turn", got)
	}

	toolCall := issue6009Find(t, before, "tool_call")
	if toolCall["kind"] != "edit" || toolCall["status"] != "pending" {
		t.Errorf("tool_call = %v, want a pending edit", toolCall)
	}
	title, _ := toolCall["title"].(string)
	if !strings.HasPrefix(title, "Write ") {
		t.Errorf("tool_call title = %q, want the human label", title)
	}
	meta, _ := toolCall["_meta"].(map[string]interface{})
	if ggcode, _ := meta["ggcode"].(map[string]interface{}); ggcode["toolName"] != "write_file" {
		t.Errorf("tool_call _meta = %v, want ggcode.toolName write_file", toolCall["_meta"])
	}
	result := issue6009Find(t, before, "tool_call_update")
	if result["status"] != "completed" {
		t.Errorf("tool_call_update status = %v, want completed", result["status"])
	}
	content, _ := result["content"].([]interface{})
	if len(content) == 0 {
		t.Fatalf("tool_call_update carries no content: %v", result)
	}
	if diff, _ := content[0].(map[string]interface{}); diff["type"] != "diff" || diff["newText"] != "hello from tool" {
		t.Errorf("first content entry = %v, want the diff the agent asked for", content[0])
	}
}

func TestIssue6009_PromptResponseReportsCancellation(t *testing.T) {
	prov := &issue6009Provider{hold: make(chan struct{}), entered: make(chan struct{})}
	w := newIssue6009Wire(t, prov)

	promptID := w.send("session/prompt", w.promptParams())
	select {
	case <-prov.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("provider was never called")
	}

	cancelResp, _ := w.call("session/cancel", map[string]string{"sessionId": w.sessionID})
	if cancelResp["error"] != nil {
		t.Fatalf("session/cancel: %v", cancelResp["error"])
	}

	resp, _ := w.await(promptID)
	if got := issue6009StopReason(t, resp); got != "cancelled" {
		t.Errorf("stopReason = %q, want cancelled", got)
	}
}

func TestIssue6009_PromptResponseReportsFailure(t *testing.T) {
	w := newIssue6009Wire(t, &issue6009Provider{fail: errors.New("provider exploded")})

	resp, _ := w.call("session/prompt", w.promptParams())

	// "error" is not a StopReason the ACP schema knows, so a failed turn is
	// reported the JSON-RPC way instead of with an invented stop reason.
	rpcErr, _ := resp["error"].(map[string]interface{})
	if code, _ := rpcErr["code"].(float64); int(code) != ErrCodeInternalError {
		t.Fatalf("failed turn answered with %v, want a JSON-RPC internal error", resp)
	}
	if msg, _ := rpcErr["message"].(string); !strings.Contains(msg, "provider exploded") {
		t.Errorf("error message = %q, want the cause", msg)
	}
}

func TestIssue6009_PromptInFlightIsRejectedAndSlotIsReleased(t *testing.T) {
	prov := &issue6009Provider{hold: make(chan struct{}), entered: make(chan struct{})}
	w := newIssue6009Wire(t, prov)

	firstID := w.send("session/prompt", w.promptParams())
	select {
	case <-prov.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("provider was never called")
	}

	second, _ := w.call("session/prompt", w.promptParams())
	rpcErr, _ := second["error"].(map[string]interface{})
	if msg, _ := rpcErr["message"].(string); !strings.Contains(msg, "already has a prompt in flight") {
		t.Fatalf("second prompt = %v, want it rejected while the first is running", second)
	}

	close(prov.hold)
	first, _ := w.await(firstID)
	if got := issue6009StopReason(t, first); got != "end_turn" {
		t.Fatalf("first prompt stopReason = %q, want end_turn; it must not be disturbed by the rejected one", got)
	}

	// The run slot has to be free by the time the response goes out, or a
	// client that prompts again right away is told the session is still busy.
	third, _ := w.call("session/prompt", w.promptParams())
	if got := issue6009StopReason(t, third); got != "end_turn" {
		t.Errorf("prompt after a finished turn: stopReason = %q, want end_turn; response %v", got, third)
	}
}

func TestIssue6009_LoadAnswersWithModesAndReplaysToolCalls(t *testing.T) {
	w := newIssue6009Wire(t, &issue6009Provider{})
	w.call("session/prompt", w.promptParams())
	closeResp, _ := w.call("session/close", map[string]string{"sessionId": w.sessionID})
	if closeResp["error"] != nil {
		t.Fatalf("session/close: %v", closeResp["error"])
	}

	resp, replay := w.call("session/load", map[string]string{"sessionId": w.sessionID})

	result, ok := resp["result"].(map[string]interface{})
	if !ok {
		t.Fatalf("session/load response has no result object (this is what left the client on \"Loading session…\" forever): %v", resp)
	}
	// The keys are the ACP schema's: currentModeId / availableModes.
	modes, _ := result["modes"].(map[string]interface{})
	list, _ := modes["availableModes"].([]interface{})
	if len(list) == 0 || modes["currentModeId"] == "" {
		t.Errorf("session/load modes = %v, want the session's modes and the current one", modes)
	}
	for _, m := range list {
		mode, ok := m.(map[string]interface{})
		if !ok {
			t.Fatalf("a mode must be an object, got %T", m)
		}
		id, _ := mode["id"].(string)
		if id != "supervised" && id != "bypass" {
			t.Errorf("the picker must offer only canonical switchable modes, got %v", list)
		}
	}
	if opts, _ := result["configOptions"].([]interface{}); len(opts) == 0 {
		t.Error("session/load returned no configOptions")
	}

	// A loaded session must look like the live one: chunks and tool calls,
	// never bare tool_use / tool_result content blocks. (The session store
	// keeps one merged text block per turn, so there is a single agent chunk.)
	want := []string{"user_message_chunk", "agent_message_chunk", "tool_call", "tool_call_update"}
	if got := issue6009UpdateTypes(replay); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("replayed updates = %v, want %v; wire:\n%s", got, want, w.buf.String())
	}
	for _, msg := range replay {
		params, _ := msg["params"].(map[string]interface{})
		update, _ := params["update"].(map[string]interface{})
		if update["sessionUpdate"] == "user_message_chunk" || update["sessionUpdate"] == "agent_message_chunk" {
			content, _ := update["content"].(map[string]interface{})
			if content["type"] == "tool_use" || content["type"] == "tool_result" {
				t.Errorf("replayed a %s block as a message chunk: %v", content["type"], update)
			}
		}
	}
	toolCall := issue6009Find(t, replay, "tool_call")
	if toolCall["status"] != "completed" || toolCall["kind"] != "edit" || toolCall["toolCallId"] != "call-1" {
		t.Errorf("replayed tool_call = %v, want the finished edit", toolCall)
	}
	toolResult := issue6009Find(t, replay, "tool_call_update")
	if toolResult["status"] != "completed" || toolResult["rawOutput"] == nil {
		t.Errorf("replayed tool_call_update = %v, want status and output", toolResult)
	}
}

func TestIssue6009_ReplayKeepsMediaAndSkipsUnknownBlocks(t *testing.T) {
	buf := &zzSyncBuffer{}
	h := NewHandler(&config.Config{}, tool.NewRegistry(), NewTransport(strings.NewReader(""), buf), nil)

	session := NewSession(t.TempDir(), nil)
	session.AddMessage("user", []ContentBlock{
		{Type: "text", Text: "look"},
		{Type: "image", ImageMIME: "image/png", ImageData: "aGk="},
		{Type: "thinking", Text: "not part of the ACP content model"},
	})
	session.AddMessage("assistant", []ContentBlock{
		{Type: "text", Text: "checking"},
		{Type: "tool_use", ToolName: "read_file", ToolID: "t1", Input: json.RawMessage(`{"path":"/w/a.go"}`)},
	})
	session.AddMessage("user", []ContentBlock{
		{Type: "tool_result", ToolID: "t1", ToolName: "read_file", Output: "body", IsError: true},
	})

	h.replaySessionHistory(session)

	var updates []map[string]interface{}
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var msg map[string]interface{}
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("not JSON: %q", line)
		}
		if msg["method"] != "session/update" {
			t.Errorf("unexpected message on the wire: %v", msg)
			continue
		}
		params, _ := msg["params"].(map[string]interface{})
		update, _ := params["update"].(map[string]interface{})
		if params["sessionId"] != session.ID {
			t.Errorf("sessionId = %v, want %s", params["sessionId"], session.ID)
		}
		updates = append(updates, update)
	}
	if len(updates) != 5 {
		t.Fatalf("replayed %d updates, want 5 (two user chunks, one agent chunk, tool call, tool result): %v", len(updates), updates)
	}
	if updates[0]["sessionUpdate"] != "user_message_chunk" || updates[1]["sessionUpdate"] != "user_message_chunk" {
		t.Errorf("user chunks = %v %v", updates[0], updates[1])
	}
	// An image chunk is the schema's {type, mimeType, data}.
	if image, _ := updates[1]["content"].(map[string]interface{}); image["type"] != "image" || image["data"] != "aGk=" || image["mimeType"] != "image/png" {
		t.Errorf("image block = %v, want it replayed as an image chunk", updates[1]["content"])
	}
	if image, _ := updates[1]["content"].(map[string]interface{}); image["imageData"] != nil {
		t.Errorf("image block uses a pre-conformance key: %v", image)
	}
	if strings.Contains(buf.String(), "not part of the ACP content model") {
		t.Error("a block type the ACP schema does not define was replayed")
	}
	call := updates[3]
	if call["sessionUpdate"] != "tool_call" || call["toolCallId"] != "t1" || call["kind"] != "read" || call["status"] != "completed" {
		t.Errorf("tool_call = %v", call)
	}
	if locations, _ := call["locations"].([]interface{}); len(locations) != 1 {
		t.Errorf("tool_call locations = %v, want /w/a.go", call["locations"])
	}
	result := updates[4]
	if result["sessionUpdate"] != "tool_call_update" || result["status"] != "failed" || result["rawOutput"] != "body" {
		t.Errorf("tool_call_update = %v, want the failed call with its output", result)
	}
}

func TestIssue6009_EditResultsCarryTheRequestedDiff(t *testing.T) {
	cases := []struct {
		toolName string
		rawInput string
		wantPath string
		wantOld  string
		wantNew  string
	}{
		{"edit_file", `{"file_path":"/w/a.go","old_text":"old","new_text":"new"}`, "/w/a.go", "old", "new"},
		{"write_file", `{"path":"/w/b.go","content":"fresh"}`, "/w/b.go", "", "fresh"},
		{"multi_edit_file", `{"file_path":"/w/c.go","edits":[{"old_text":"1","new_text":"2"}]}`, "/w/c.go", "1", "2"},
	}
	for _, tc := range cases {
		update := newToolCallResultUpdate(tc.toolName, "c1", json.RawMessage(tc.rawInput), "ok", false)
		content, _ := update.Content.([]ToolCallContentEntry)
		if len(content) != 2 || content[0].Type != "diff" {
			t.Errorf("%s content = %+v, want a diff entry followed by the output", tc.toolName, update.Content)
			continue
		}
		diff := content[0]
		if diff.Path != tc.wantPath || diff.OldText != tc.wantOld || diff.NewText != tc.wantNew {
			t.Errorf("%s diff = %+v", tc.toolName, diff)
		}
		if content[1].Content == nil || content[1].Content.Text != "ok" {
			t.Errorf("%s second entry = %+v, want the tool output as text", tc.toolName, content[1])
		}
	}

	// Tools that change nothing on disk must not pretend to produce a diff.
	read := newToolCallResultUpdate("read_file", "c2", json.RawMessage(`{"path":"/w/a.go"}`), "body", false)
	if entries, _ := read.Content.([]ToolCallContentEntry); len(entries) != 1 || entries[0].Type != "content" {
		t.Errorf("read_file content = %+v, want only the output", read.Content)
	}
}

func TestIssue6009_ToolOutputIsCappedOnTheWire(t *testing.T) {
	big := strings.Repeat("x", toolOutputPreviewCap+50)
	update := newToolCallResultUpdate("run_command", "c1", json.RawMessage(`{"command":"cat big"}`), big, false)
	entries, _ := update.Content.([]ToolCallContentEntry)
	if len(entries) != 1 || entries[0].Content == nil {
		t.Fatalf("content = %+v", update.Content)
	}
	if got := entries[0].Content.Text; len([]rune(got)) >= len(big) || !strings.Contains(got, "more bytes truncated") {
		t.Errorf("preview has %d runes of a %d-byte output and no truncation note", len([]rune(got)), len(big))
	}

	tooBig := strings.Repeat("y", toolOutputRawOutputCap+1)
	update = newToolCallResultUpdate("run_command", "c1", nil, tooBig, false)
	if update.RawOutput != nil {
		t.Error("an output above the rawOutput cap must not be forwarded verbatim")
	}
}

// The human title is for IDEs. ggcode's own client must still get the raw tool
// name, and agents that do not send _meta must keep working as before.
func TestIssue6009_ClientKeepsRawToolNameBesideHumanTitle(t *testing.T) {
	update := newToolCallUpdate("read_file", "c1", json.RawMessage(`{"path":"/w/a.go"}`))
	if got := acpToolName(&update); got != "read_file" {
		t.Errorf("acpToolName = %q, want read_file from _meta", got)
	}
	if got := acpToolTitle(&update, "read_file"); got != "Read /w/a.go" {
		t.Errorf("acpToolTitle = %q, want the agent's title", got)
	}

	foreign := SessionUpdate{Title: "Bash", Kind: ToolKindExecute}
	if got := acpToolName(&foreign); got != "Bash" {
		t.Errorf("acpToolName(other agent) = %q, want its title", got)
	}
	legacy := SessionUpdate{Title: "read_file"}
	if got := acpToolName(&legacy); got != "read_file" {
		t.Errorf("acpToolName(older ggcode) = %q, want read_file", got)
	}
	kindOnly := SessionUpdate{Kind: ToolKindSearch}
	if got := acpToolName(&kindOnly); got != "search" {
		t.Errorf("acpToolName(kind only) = %q, want search", got)
	}
	if got := acpToolName(&SessionUpdate{}); got != "tool" {
		t.Errorf("acpToolName(empty) = %q, want tool", got)
	}
}

func TestIssue6009_NilResponseResultIsJSONNull(t *testing.T) {
	buf := &zzSyncBuffer{}
	transport := NewTransport(strings.NewReader(""), buf)

	if err := transport.WriteResponse(7, nil); err != nil {
		t.Fatalf("WriteResponse: %v", err)
	}

	line := zzWaitReadLine(t, buf)
	if !strings.Contains(line, `"result":null`) {
		t.Errorf("response = %s, want an explicit \"result\":null", strings.TrimSpace(line))
	}
}
