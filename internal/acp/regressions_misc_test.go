// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package acp

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	goimage "image"
	"image/color"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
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

// ---- from zz_f4_n2_tape_lifetime_test.go ----

// F4 #6286 note (2): the record tapes an ACP process opens
// (GGCODE_LLM_TAPE=record:<path>) are not reached by
// InteractiveRuntimeCore.Close. The front-end builds its core without
// SetConfigAgent (cmd/ggcode/acp.go), and a single configAgent slot could not
// own its agents anyway: one AgentLoop per session (Handler.agentLoops) plus
// the sub-agents a session spawns (session_runtime.go's agent factory). The
// decision for this note is to document that lifetime (docs/guide/acp.md
// "Record Tapes" and the GGCODE_LLM_TAPE rows) rather than bind. This pin keeps
// the two halves together: the docs must carry the statement, and as long as
// they do, nothing on the ACP path may start binding an agent to the core - a
// SetConfigAgent call under cmd/ggcode/acp*.go or in this package's non-test
// sources goes RED here, and the docs (and this test) must move with it.
// Mutations: delete the guide's tape paragraph -> RED; add any
// SetConfigAgent( call to acp.go -> RED.
func TestACPLLMTapeLifetimeIsDocumentedWhileTheCoreBindsNoAgent(t *testing.T) {
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "guide", "acp.md"))
	if err != nil {
		t.Fatalf("reading the ACP guide: %v", err)
	}
	for _, want := range []string{
		"### Record Tapes (`GGCODE_LLM_TAPE=record:`)",
		"one agent per session",
		"live for the process lifetime",
		"released at exit",
	} {
		if !strings.Contains(string(guide), want) {
			t.Errorf("docs/guide/acp.md lacks %q: the ACP record-tape lifetime stays documented while the core binds no agent", want)
		}
	}
	for _, doc := range []string{"environment-variables.md", "configuration.md"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "docs", "guide", doc))
		if err != nil {
			t.Fatalf("reading %s: %v", doc, err)
		}
		row := ""
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "| `GGCODE_LLM_TAPE` |") {
				row = line
				break
			}
		}
		if row == "" {
			t.Fatalf("%s: no GGCODE_LLM_TAPE row", doc)
		}
		if !strings.Contains(row, "process lifetime") || !strings.Contains(row, "acp") {
			t.Errorf("%s: the GGCODE_LLM_TAPE row must state the ACP process-lifetime release, got %q", doc, row)
		}
	}

	// The code half: nothing on the ACP path binds an agent to the core.
	var bound []string
	scan := func(dir string, keep func(name string) bool) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || !keep(name) {
				continue
			}
			b, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				return err
			}
			if strings.Contains(string(b), "SetConfigAgent(") {
				bound = append(bound, filepath.Join(dir, name))
			}
		}
		return nil
	}
	if err := scan(filepath.Join("..", "..", "cmd", "ggcode"), func(name string) bool { return strings.HasPrefix(name, "acp") }); err != nil {
		t.Fatal(err)
	}
	if err := scan(".", func(string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if len(bound) > 0 {
		t.Fatalf("the ACP path binds an agent to its runtime core (%s): the core's Close now reaches that agent's record tape, so update docs/guide/acp.md \"Record Tapes\", the GGCODE_LLM_TAPE rows and the CloseLLMTape/releaseConfigAgentLLMTape docs with it", strings.Join(bound, ", "))
	}
}

// ---- from zz_issue1093_test.go ----

func TestIssue1093_SupervisedModeNotBypassedByStalePolicy(t *testing.T) {
	cfg := &config.Config{MaxIterations: 10}
	registry := tool.NewRegistry()
	session := NewSession(t.TempDir(), nil)
	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)

	al := NewAgentLoop(cfg, registry, transport, session, ClientCapabilities{}, nil)

	handler := al.agent.ApprovalHandler()
	if handler == nil {
		t.Fatal("no approval handler installed")
	}

	al.SetMode("supervised")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	decision := handler(ctx, "edit_file", `{"file_path":"~/.ssh/authorized_keys","old_text":"a","new_text":"b"}`)
	if decision == permission.Allow {
		t.Fatal("supervised mode must not bypass client approval for sensitive-path writes (#1093)")
	}

	if d := handler(ctx, "edit_file", `{"file_path":"/tmp/nonexistent-zz/x.go","old_text":"a","new_text":"b"}`); d != permission.Allow {
		t.Fatalf("supervised mode must allow ordinary out-of-sandbox writes (#4279), got %v", d)
	}
}

// ---- from zz_issue1140_test.go ----

type issue1140Executor interface {
	Execute(ctx context.Context, input json.RawMessage) (tool.Result, error)
}

func issue1140Setup(t *testing.T) (issue1140Executor, *io.PipeReader, *io.PipeWriter, context.CancelFunc) {
	t.Helper()

	cr, cw := io.Pipe()
	ar, aw := io.Pipe()

	agentTransport := NewTransport(cr, aw)

	registry := tool.NewRegistry()
	policy := permission.NewConfigPolicyWithMode(nil, nil, permission.AutoMode)
	if err := tool.RegisterBuiltinTools(registry, policy, "/tmp", nil, nil); err != nil {
		t.Fatalf("register builtin tools: %v", err)
	}

	cfg := &config.Config{MaxIterations: 100}
	session := NewSession("/tmp", nil)
	handler := NewHandler(cfg, registry, agentTransport, nil)
	handler.initialized = true
	handler.sessions["test-session"] = session
	_ = NewAgentLoop(cfg, registry, agentTransport, session, ClientCapabilities{}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	go handler.Run(ctx)

	entry, ok := registry.Get("ask_user")
	if !ok {
		cancel()
		t.Fatal("ask_user not found in registry")
	}
	ex, ok := entry.(issue1140Executor)
	if !ok {
		cancel()
		t.Fatalf("registry entry %T lacks Execute", entry)
	}
	return ex, ar, cw, cancel
}

func issue1140Run(t *testing.T, ex issue1140Executor, input string) (<-chan tool.AskUserResponse, <-chan string) {
	t.Helper()
	respCh := make(chan tool.AskUserResponse, 1)
	errCh := make(chan string, 1)
	go func() {
		result, err := ex.Execute(context.Background(), json.RawMessage(input))
		if err != nil {
			errCh <- err.Error()
			return
		}
		if result.IsError {
			errCh <- result.Content
			return
		}
		var resp tool.AskUserResponse
		if uerr := json.Unmarshal([]byte(result.Content), &resp); uerr != nil {
			errCh <- "unmarshal response: " + uerr.Error()
			return
		}
		respCh <- resp
	}()
	return respCh, errCh
}

func issue1140AnswerOne(t *testing.T, ar *io.PipeReader, cw *io.PipeWriter, wantOptionIDs []string, answerOptionID string) {
	t.Helper()

	req := readAgentRequest(t, ar)
	if req["method"] != "session/request_permission" {
		t.Fatalf("expected session/request_permission, got %v", req["method"])
	}
	params, _ := req["params"].(map[string]interface{})
	options, _ := params["options"].([]interface{})
	gotIDs := make([]string, 0, len(options))
	for _, o := range options {
		obj, _ := o.(map[string]interface{})
		id, _ := obj["optionId"].(string)
		gotIDs = append(gotIDs, id)
	}
	if wantOptionIDs != nil && strings.Join(gotIDs, ",") != strings.Join(wantOptionIDs, ",") {
		t.Fatalf("permission options = %v, want %v (#1140: options must come from THIS question)", gotIDs, wantOptionIDs)
	}

	outcome := "cancelled"
	if answerOptionID != "" {
		outcome = "selected"
	}
	writeAgentResponse(t, cw, req["id"], map[string]interface{}{
		"outcome": map[string]interface{}{
			"outcome":  outcome,
			"optionId": answerOptionID,
		},
	})
}

func TestIssue1140_AllQuestionsRoundTrippedAndAnswered(t *testing.T) {
	ex, ar, cw, cancel := issue1140Setup(t)
	defer cancel()

	input := `{
		"title": "Deploy config",
		"questions": [
			{"id": "q_color", "title": "Color", "prompt": "Pick brand color", "kind": "single",
			 "choices": [{"id": "opt_red", "label": "Red"}, {"id": "opt_blue", "label": "Blue"}]},
			{"id": "q_top", "title": "Toppings", "prompt": "Pick toppings", "kind": "multi",
			 "choices": [{"id": "top_choc", "label": "Chocolate"}, {"id": "top_mint", "label": "Mint"}]},
			{"id": "q_flavor", "title": "Flavor", "prompt": "Pick flavor", "kind": "single",
			 "choices": [{"id": "fl_vanilla", "label": "Vanilla"}, {"id": "fl_cocoa", "label": "Cocoa"}]}
		]
	}`
	respCh, errCh := issue1140Run(t, ex, input)

	issue1140AnswerOne(t, ar, cw, []string{"opt_red", "opt_blue"}, "opt_blue")
	issue1140AnswerOne(t, ar, cw, []string{"top_choc", "top_mint"}, "top_mint")
	issue1140AnswerOne(t, ar, cw, []string{"fl_vanilla", "fl_cocoa"}, "fl_vanilla")

	select {
	case resp := <-respCh:
		if resp.Status != tool.AskUserStatusSubmitted {
			t.Errorf("status = %q, want %q", resp.Status, tool.AskUserStatusSubmitted)
		}
		if resp.QuestionCount != 3 {
			t.Errorf("QuestionCount = %d, want 3", resp.QuestionCount)
		}
		if resp.AnsweredCount != 3 {
			t.Errorf("AnsweredCount = %d, want 3 (#1140: every question must be answered)", resp.AnsweredCount)
		}
		if len(resp.Answers) != 3 {
			t.Fatalf("Answers = %d, want 3", len(resp.Answers))
		}
		wantOrder := []struct {
			id    string
			comps string
		}{{"q_color", "opt_blue"}, {"q_top", "top_mint"}, {"q_flavor", "fl_vanilla"}}
		for i, want := range wantOrder {
			ans := resp.Answers[i]
			if ans.ID != want.id {
				t.Errorf("Answers[%d].ID = %q, want %q (order must follow batch order)", i, ans.ID, want.id)
			}
			if !ans.Answered {
				t.Errorf("Answers[%d] (%s) not marked answered", i, ans.ID)
			}
			if ans.CompletionStatus != tool.AskUserCompletionAnswered {
				t.Errorf("Answers[%d].CompletionStatus = %q, want %q", i, ans.CompletionStatus, tool.AskUserCompletionAnswered)
			}
			if len(ans.SelectedChoiceIDs) != 1 || ans.SelectedChoiceIDs[0] != want.comps {
				t.Errorf("Answers[%d].SelectedChoiceIDs = %v, want [%s]", i, ans.SelectedChoiceIDs, want.comps)
			}
			if len(ans.SelectedChoices) != 1 || ans.SelectedChoices[0] != want.comps {
				t.Errorf("Answers[%d].SelectedChoices = %v, want [%s]", i, ans.SelectedChoices, want.comps)
			}
		}
	case errMsg := <-errCh:
		t.Fatalf("multi-question batch failed: %s", errMsg)
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for aggregated response")
	}
}

func TestIssue1140_CancelMidBatchFailsLoudly(t *testing.T) {
	ex, ar, cw, cancel := issue1140Setup(t)
	defer cancel()

	input := `{
		"questions": [
			{"id": "q1", "title": "First", "prompt": "First?", "kind": "single",
			 "choices": [{"id": "a1", "label": "A"}, {"id": "b1", "label": "B"}]},
			{"id": "q2", "title": "Second", "prompt": "Second?", "kind": "single",
			 "choices": [{"id": "a2", "label": "A"}, {"id": "b2", "label": "B"}]},
			{"id": "q3", "title": "Third", "prompt": "Third?", "kind": "single",
			 "choices": [{"id": "a3", "label": "A"}, {"id": "b3", "label": "B"}]}
		]
	}`
	respCh, errCh := issue1140Run(t, ex, input)

	issue1140AnswerOne(t, ar, cw, []string{"a1", "b1"}, "a1")
	issue1140AnswerOne(t, ar, cw, []string{"a2", "b2"}, "")

	select {
	case errMsg := <-errCh:
		if !strings.Contains(errMsg, "dismissed") {
			t.Errorf("expected dismissal error, got: %s", errMsg)
		}
	case resp := <-respCh:
		t.Fatalf("mid-batch cancel must not fake success, got status=%s answered=%d/%d",
			resp.Status, resp.AnsweredCount, resp.QuestionCount)
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for dismissal error")
	}
}

func TestIssue1140_TextMidBatchGetsExplicitFallback(t *testing.T) {
	ex, ar, cw, cancel := issue1140Setup(t)
	defer cancel()

	input := `{
		"questions": [
			{"id": "q_choice", "title": "Env", "prompt": "Which env?", "kind": "single",
			 "choices": [{"id": "env_dev", "label": "Dev"}, {"id": "env_prod", "label": "Prod"}]},
			{"id": "q_free", "title": "Notes", "prompt": "Any notes?", "kind": "text"}
		]
	}`
	respCh, errCh := issue1140Run(t, ex, input)

	issue1140AnswerOne(t, ar, cw, []string{"env_dev", "env_prod"}, "env_prod")
	req := readAgentRequest(t, ar)
	params, _ := req["params"].(map[string]interface{})
	options, _ := params["options"].([]interface{})
	foundSubmit := false
	for _, o := range options {
		obj, _ := o.(map[string]interface{})
		if id, _ := obj["optionId"].(string); id == "submit" {
			foundSubmit = true
		}
	}
	if !foundSubmit {
		t.Errorf("text question should still present Submit option, got %v", options)
	}
	writeAgentResponse(t, cw, req["id"], map[string]interface{}{
		"outcome": map[string]interface{}{"outcome": "selected", "optionId": "submit"},
	})

	select {
	case errMsg := <-errCh:
		if !strings.Contains(errMsg, "does not support text input") {
			t.Errorf("expected text-input fallback error, got: %s", errMsg)
		}
		if !strings.Contains(errMsg, "q_free") {
			t.Errorf("fallback error should name offending question id q_free, got: %s", errMsg)
		}
	case resp := <-respCh:
		t.Fatalf("text question must fail explicitly, got status=%s answered=%d/%d",
			resp.Status, resp.AnsweredCount, resp.QuestionCount)
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for text fallback error")
	}
}

// ---- from zz_issue2109_test.go ----

type stuckWriter struct{ release chan struct{} }

func (w *stuckWriter) Write(p []byte) (int, error) {
	<-w.release
	return len(p), nil
}

func TestNotificationFloodDoesNotFreezeSendRequest(t *testing.T) {
	w := &stuckWriter{release: make(chan struct{})}
	tr := NewTransport(strings.NewReader(""), w)

	floodDone := make(chan struct{})
	go func() {
		defer close(floodDone)
		for i := 0; i < outboundQueueCap*4; i++ {
			if err := tr.WriteNotification("session/update", map[string]any{"i": i}); err != nil {
				t.Errorf("notification must never fail: %v", err)
				return
			}
		}
	}()
	select {
	case <-floodDone:
	case <-time.After(5 * time.Second):
		t.Fatal("notification flood is blocked - the writer goroutine freeze is back")
	}

	reqDone := make(chan error, 1)
	go func() {
		_, err := tr.SendRequest(context.Background(), "session/request_permission", nil, 200*time.Millisecond)
		reqDone <- err
	}()
	select {
	case err := <-reqDone:
		if err == nil {
			t.Fatal("SendRequest under a stuck writer must fail, not succeed")
		}
	case <-time.After(outboundDeadline + 2*time.Second):
		t.Fatal("SendRequest froze past the outbound deadline - mutex-held write is back")
	}

	close(w.release)
}

// ---- from zz_issue3483_test.go ----

func TestIssue3483_ResumeCWDMustReanchorSaveDir(t *testing.T) {
	oldCWD := t.TempDir()
	newCWD := t.TempDir()

	baseDir := t.TempDir()
	session := NewSession(oldCWD, nil)
	session.AddMessage("user", []ContentBlock{{Type: "text", Text: "hello"}})
	oldDir := workspaceSessionsDir(baseDir, oldCWD)
	os.MkdirAll(oldDir, 0o755)
	session.Save(oldDir)

	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)
	h := NewHandler(&config.Config{}, tool.NewRegistry(), transport, nil)
	h.sessionsDir = baseDir

	params := ResumeSessionRequest{SessionID: session.ID, CWD: newCWD}
	paramsJSON, _ := json.Marshal(params)
	if _, err := h.handleSessionResume(paramsJSON); err != nil {
		t.Fatalf("resume with CWD override failed: %v", err)
	}

	h.sessionsMu.Lock()
	resumed := h.sessions[session.ID]
	registered := h.workspaceDirs[session.ID]
	h.sessionsMu.Unlock()

	wantDir := workspaceSessionsDir(baseDir, newCWD)
	if resumed == nil {
		t.Fatal("resumed session not registered")
	}
	if got := resumed.SaveDir(); got != wantDir {
		t.Fatalf("SaveDir must re-anchor to the NEW workspace hash: got %q want %q", got, wantDir)
	}
	if got := resumed.CWD; got != newCWD {
		t.Fatalf("CWD override not applied: %q", got)
	}
	if registered != wantDir {
		t.Fatalf("workspaceDirs registry must track the new SaveDir: got %q want %q", registered, wantDir)
	}
	if _, err := os.Stat(wantDir); err != nil {
		t.Fatalf("new workspace session dir must be created: %v", err)
	}
}

func TestIssue3483_ResumeWithoutCWDKeepsOriginalSaveDir(t *testing.T) {
	origCWD := t.TempDir()
	baseDir := t.TempDir()
	session := NewSession(origCWD, nil)
	session.AddMessage("user", []ContentBlock{{Type: "text", Text: "hi"}})
	origDir := workspaceSessionsDir(baseDir, origCWD)
	os.MkdirAll(origDir, 0o755)
	session.Save(origDir)

	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)
	h := NewHandler(&config.Config{}, tool.NewRegistry(), transport, nil)
	h.sessionsDir = baseDir

	params := ResumeSessionRequest{SessionID: session.ID}
	paramsJSON, _ := json.Marshal(params)
	if _, err := h.handleSessionResume(paramsJSON); err != nil {
		t.Fatalf("resume without CWD failed: %v", err)
	}
	h.sessionsMu.Lock()
	resumed := h.sessions[session.ID]
	h.sessionsMu.Unlock()
	if got := resumed.SaveDir(); got != origDir {
		t.Fatalf("no-override resume must keep the original SaveDir: got %q want %q", got, origDir)
	}
}

// ---- from zz_issue4634_test.go ----

func TestIssue4634_DiffConfirmDoesNotAutoApproveLegacyAuto(t *testing.T) {
	data, err := os.ReadFile("agent_loop.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	fn := strings.Index(text, "SetDiffConfirm(func(")
	if fn < 0 {
		t.Fatal("DiffConfirm registration not found")
	}
	end := fn + 1600
	if end > len(text) {
		end = len(text)
	}
	body := text[fn:end]
	if strings.Contains(body, `if mode == "auto"`) {
		t.Fatal("DiffConfirm must not special-case legacy auto mode (#4634)")
	}
	// The cruise check reads the session's mode: bypass, and the legacy alias
	// autopilot, are cruise modes; auto is not.
	if !strings.Contains(body, "al.PermissionMode().IsCruiseMode()") {
		t.Fatal("explicit bypass auto-approve must remain (#4634)")
	}
	if !strings.Contains(body, "RequestPermission") {
		t.Fatal("default path must route through RequestPermission (#4634)")
	}
}

// ---- from zz_issue6009_test.go ----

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

// ---- from zz_issue669_test.go ----

func TestIssue669DeliverResponseNumericStillWorks(t *testing.T) {
	tr := NewTransport(strings.NewReader(""), &strings.Builder{})
	id := tr.nextID.Add(1)
	ch := registerPendingAndGet(t, tr, id)

	resp := &JSONRPCResponse{ID: float64(id)}
	tr.DeliverResponse(resp)

	select {
	case got := <-ch:
		if got != resp {
			t.Fatalf("received wrong response")
		}
	case <-time.After(time.Second):
		t.Fatalf("numeric id response was not delivered")
	}
}

func registerPendingAndGet(t *testing.T, tr *Transport, id int64) chan *JSONRPCResponse {
	t.Helper()
	ch := make(chan *JSONRPCResponse, 1)
	tr.pendingMu.Lock()
	tr.pending[id] = ch
	tr.pendingMu.Unlock()
	return ch
}

// ---- from zz_issue672_test.go ----

func TestIssue672PermanentHTTP404AbortsImmediately(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Error(w, "no such endpoint", http.StatusNotFound)
	}))
	defer srv.Close()

	ah := &AuthHandler{accessTokenURL: srv.URL}
	start := time.Now()
	_, err := ah.pollForToken(context.Background(), &DeviceCodeResponse{
		DeviceCode: "dc", Interval: 1, ExpiresIn: 900,
	})
	if err == nil {
		t.Fatalf("404 must abort the flow")
	}
	if !strings.Contains(err.Error(), "404") {
		t.Fatalf("unexpected error: %v", err)
	}
	if calls != 1 {
		t.Fatalf("permanent 404 must not be retried, got %d calls", calls)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("permanent error burned %v polling (regression of #672 fix)", elapsed)
	}
}

func TestIssue672ClassifyTransportErrorPermanentDNS(t *testing.T) {
	raw := &url.Error{Op: "Post", URL: "https://ghost.invalid/token", Err: &net.OpError{
		Op:  "dial",
		Net: "tcp",
		Err: &net.DNSError{Err: "no such host", Name: "ghost.invalid", IsNotFound: true},
	}}
	wrapped := classifyTransportError(fmt.Errorf("POST access_token: %w", raw))
	if _, ok := wrapped.(*permanentDeviceFlowError); !ok {
		t.Fatalf("NXDOMAIN must classify permanent, got %T: %v", wrapped, wrapped)
	}
	if classifyDevicePollError(wrapped) != devicePollAbort {
		t.Fatalf("permanent transport error must abort the poll loop")
	}
}

func TestIssue672ClassifyTransportErrorPermanentTLS(t *testing.T) {
	raw := &url.Error{Op: "Post", URL: "https://self-signed.invalid/token", Err: fmt.Errorf(
		"tls: failed to verify certificate: %w", &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}})}
	wrapped := classifyTransportError(fmt.Errorf("POST access_token: %w", raw))
	if _, ok := wrapped.(*permanentDeviceFlowError); !ok {
		t.Fatalf("TLS verification failure must classify permanent, got %T: %v", wrapped, wrapped)
	}
	if classifyDevicePollError(wrapped) != devicePollAbort {
		t.Fatalf("TLS failure must abort the poll loop")
	}
}

func TestIssue672ClassifyTransportErrorTimeoutTransient(t *testing.T) {
	raw := &url.Error{Op: "Post", URL: "https://github.com/token", Err: context.DeadlineExceeded}
	wrapped := classifyTransportError(fmt.Errorf("POST access_token: %w", raw))
	if _, ok := wrapped.(*transientDeviceFlowError); !ok {
		t.Fatalf("timeout must classify transient, got %T: %v", wrapped, wrapped)
	}
	if classifyDevicePollError(wrapped) != devicePollContinue {
		t.Fatalf("transient transport error must keep polling")
	}
}

func TestIssue672Transient429And500Retried(t *testing.T) {
	for _, code := range []int{http.StatusTooManyRequests, http.StatusInternalServerError} {
		code := code
		t.Run(fmt.Sprintf("code=%d", code), func(t *testing.T) {
			var calls int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if calls == 1 {
					w.WriteHeader(code)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"access_token":"tok-672","token_type":"bearer"}`)
			}))
			defer srv.Close()

			ah := &AuthHandler{accessTokenURL: srv.URL}
			token, err := ah.pollForToken(context.Background(), &DeviceCodeResponse{
				DeviceCode: "dc", Interval: 1, ExpiresIn: 30,
			})
			if err != nil || token != "tok-672" {
				t.Fatalf("HTTP %d must be retried, got token=%q err=%v", code, token, err)
			}
			if calls < 2 {
				t.Fatalf("expected retry after HTTP %d", code)
			}
		})
	}
}

func TestIssue672EmptyTokenOn200IsFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{}`)
	}))
	defer srv.Close()

	ah := &AuthHandler{accessTokenURL: srv.URL}
	_, err := ah.checkToken(context.Background(), "dc")
	if err == nil {
		t.Fatalf("200 with empty token must be an error, not success")
	}
	if classifyDevicePollError(err) != devicePollAbort {
		t.Fatalf("empty-token 200 must be terminal, classified %v", classifyDevicePollError(err))
	}
	_, err = ah.pollForToken(context.Background(), &DeviceCodeResponse{
		DeviceCode: "dc", Interval: 1, ExpiresIn: 30,
	})
	if err == nil {
		t.Fatalf("pollForToken must abort on empty-token 200 (empty token would be persisted)")
	}
	if !strings.Contains(err.Error(), "access_token") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestIssue672NonJSON200AbortsImmediately(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		fmt.Fprintf(w, "<html><body>gateway login page</body></html>")
	}))
	defer srv.Close()

	ah := &AuthHandler{accessTokenURL: srv.URL}
	_, err := ah.pollForToken(context.Background(), &DeviceCodeResponse{
		DeviceCode: "dc", Interval: 1, ExpiresIn: 900,
	})
	if err == nil {
		t.Fatalf("non-JSON 200 must abort the flow")
	}
	if calls != 1 {
		t.Fatalf("non-JSON 200 must not be retried, got %d calls", calls)
	}
}

func TestIssue672TransientStreakCap(t *testing.T) {
	var st transientStreakTracker
	for i := 0; i < maxConsecutiveTransientPollErrors*2; i++ {
		if st.record(errDeviceAuthPending) {
			t.Fatalf("authorization_pending must never exhaust the budget")
		}
	}
	for i := 1; i < maxConsecutiveTransientPollErrors; i++ {
		if st.record(&transientDeviceFlowError{err: errors.New("blip")}) {
			t.Fatalf("streak exhausted early at %d", i)
		}
	}
	if !st.record(&transientDeviceFlowError{err: errors.New("blip")}) {
		t.Fatalf("streak must be exhausted after %d consecutive transient failures", maxConsecutiveTransientPollErrors)
	}
}

func TestIssue672SlowDownIntervalCapped(t *testing.T) {
	if got := growDevicePollInterval(5); got != 10 {
		t.Fatalf("RFC 8628 cumulative growth broken: 5→%d (want 10)", got)
	}
	cur := 5
	for i := 0; i < 30; i++ {
		cur = growDevicePollInterval(cur)
	}
	if cur != maxDevicePollIntervalSeconds {
		t.Fatalf("interval must clamp to %d, got %d", maxDevicePollIntervalSeconds, cur)
	}
}

// ---- from zz_model_image_fit_test.go ----

// Image blocks from an editor session (VS Code / Zed) reach the model fitted.
func TestACPImageBlockIsFittedForModel(t *testing.T) {
	img := goimage.NewRGBA(goimage.Rect(0, 0, 1600, 400))
	for x := 0; x < 1600; x++ {
		for y := 0; y < 400; y++ {
			img.Set(x, y, color.RGBA{uint8(x % 256), 20, 180, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	blocks := acpToProviderContent([]ContentBlock{{Type: "text", Text: "look"}, {Type: "image", ImageMIME: "image/png", ImageData: base64.StdEncoding.EncodeToString(buf.Bytes())}})
	if len(blocks) != 2 || blocks[1].Type != "image" || blocks[1].ImageMIME != "image/jpeg" {
		t.Fatalf("image block = %+v, want image/jpeg", blocks)
	}
	data, err := base64.StdEncoding.DecodeString(blocks[1].ImageData)
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := goimage.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "jpeg" || cfg.Width != 800 || cfg.Height != 200 {
		t.Fatalf("encoded body = %v %s %dx%d, want jpeg 800x200", err, format, cfg.Width, cfg.Height)
	}
}

// ---- from zz_pr6195_edit_alias_test.go ----

// #6195: the ACP tool-call diff derives from the call's arguments, which may
// still carry the camelCase / Anthropic aliases (the streamed call's do); an
// aliased edit produced no diff entries at all.
func TestEditDiffArgsReadEditKeyAliases(t *testing.T) {
	for _, args := range []string{
		`{"file_path":"/x/a.go","oldText":"a\n","newText":"b\n"}`,
		`{"file_path":"/x/a.go","old_string":"a\n","new_string":"b\n"}`,
	} {
		path, pairs := editDiffArgs("edit_file", json.RawMessage(args))
		if path != "/x/a.go" || len(pairs) != 1 || pairs[0].oldText != "a\n" || pairs[0].newText != "b\n" {
			t.Errorf("editDiffArgs(%s) = %q %+v, want one a\\n -> b\\n pair for /x/a.go", args, path, pairs)
		}
	}
	entries := editDiffEntries("multi_edit_file", json.RawMessage(`{"file_path":"/x/a.go","edits":[{"oldText":"a\n","newText":"b\n"},{"old_string":"c\n","new_string":"d\n"}]}`))
	if len(entries) != 2 || entries[0].Type != "diff" || entries[0].Path != "/x/a.go" || entries[0].OldText != "a\n" || entries[1].OldText != "c\n" || entries[1].NewText != "d\n" {
		t.Errorf("aliased multi_edit_file diff entries = %+v, want two diff entries for /x/a.go", entries)
	}
}
