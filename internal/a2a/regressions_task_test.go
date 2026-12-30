// task regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package a2a

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_issue1110_test.go ----

func TestIssue1110_StopBeforeStartDoesNotBlock(t *testing.T) {
	handler := NewTaskHandler(t.TempDir(), nil, tool.NewRegistry())
	srv := NewServer(ServerConfig{Host: "127.0.0.1", Port: 0}, handler)
	done := make(chan struct{})
	go func() {
		srv.Stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("CONFIRMED: Stop() blocks forever when Start was never called (#1110)")
	}
}

func TestIssue1111_TaskSweptReturnsTaskNotFound(t *testing.T) {
	handler := NewTaskHandler(t.TempDir(), nil, tool.NewRegistry())

	rec := httptest.NewRecorder()
	writeTaskResultOrNotFound(rec, json.RawMessage(`1`), handler, "no-such-task")
	body := rec.Body.String()
	if !strings.Contains(body, "Task not found") || strings.Contains(body, `"result":null`) {
		t.Fatalf("swept task must return TaskNotFound, got: %s", body)
	}

	h := NewTaskHandler(t.TempDir(), nil, tool.NewRegistry())
	tsk := &Task{ID: "t-live"}
	tsk.Status.State = TaskStateCompleted
	h.mu.Lock()
	h.tasks[tsk.ID] = tsk
	h.mu.Unlock()
	rec2 := httptest.NewRecorder()
	writeTaskResultOrNotFound(rec2, json.RawMessage(`2`), h, "t-live")
	if !strings.Contains(rec2.Body.String(), "t-live") {
		t.Fatalf("live task must be serialized, got: %s", rec2.Body.String())
	}
}

// ---- from zz_issue1113_1115_test.go ----

func rawRPC(t *testing.T, url, method string, params interface{}) (string, int) {
	t.Helper()
	body, err := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	resp, err := http.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("post %s: %v", method, err)
	}
	defer resp.Body.Close()
	buf := new(bytes.Buffer)
	if _, err := buf.ReadFrom(resp.Body); err != nil {
		t.Fatalf("read %s body: %v", method, err)
	}
	return buf.String(), resp.StatusCode
}

func TestIssue1115_DedupRetryStreamEmitsSingleFinal(t *testing.T) {
	reg := newStubRegistry()
	a := agent.NewAgent(&scriptProvider{script: [][]provider.StreamEvent{
		{{Type: provider.StreamEventText, Text: "done"}},
	}}, reg, "test", 5)
	h := newHandler(a, reg)
	s := NewServer(ServerConfig{}, h)
	tsURL := startTestServer(t, s)

	msgID := "msg-1115-dedup"
	params := map[string]interface{}{
		"message": map[string]interface{}{
			"role":      "user",
			"messageId": msgID,
			"parts":     []map[string]interface{}{{"kind": "text", "text": "hi"}},
		},
		"skill": SkillFullTask,
	}

	sendBody, code := rawRPC(t, tsURL, "message/send", params)
	if code != 200 || !strings.Contains(sendBody, "completed") {
		t.Fatalf("send: code=%d body=%s", code, sendBody)
	}

	streamBody, code := rawRPC(t, tsURL, "message/stream", params)
	if code != 200 {
		t.Fatalf("stream: code=%d body=%s", code, streamBody)
	}
	if n := strings.Count(streamBody, `"final":true`); n != 1 {
		t.Fatalf("dedup-retry stream must emit exactly ONE final:true, got %d in:\n%s", n, streamBody)
	}
}

func TestIssue1113_SweptTaskStreamEmitsTaskNotFound(t *testing.T) {
	s := NewServer(ServerConfig{}, newHandler(nil, newStubRegistry()))
	rec := httptest.NewRecorder()

	tk, ok := s.getTaskOrSSEError(rec, rec, json.RawMessage("1"), "no-such-task")
	if ok || tk != nil {
		t.Fatalf("swept task must report ok=false with nil task, got %v/%v", tk, ok)
	}
	if !strings.Contains(rec.Body.String(), "Task not found") {
		t.Fatalf("expected TaskNotFound SSE error, got: %s", rec.Body.String())
	}

	h := newHandler(nil, newStubRegistry())
	tsk := &Task{ID: "t-live"}
	tsk.Status.State = TaskStateCompleted
	h.mu.Lock()
	h.tasks[tsk.ID] = tsk
	h.mu.Unlock()
	s2 := NewServer(ServerConfig{}, h)
	rec2 := httptest.NewRecorder()
	tk2, ok2 := s2.getTaskOrSSEError(rec2, rec2, json.RawMessage("2"), "t-live")
	if !ok2 || tk2 == nil || tk2.ID != "t-live" {
		t.Fatalf("live task must be returned, got %v/%v", tk2, ok2)
	}
	if strings.Contains(rec2.Body.String(), "Task not found") {
		t.Fatalf("live task must not emit TaskNotFound, got: %s", rec2.Body.String())
	}
}

func TestIssue1114_ExtendedCardConcurrentReadWrite(t *testing.T) {
	s := NewServer(ServerConfig{}, newHandler(nil, newStubRegistry()))
	const writesPerWriter = 2000
	const reads = 4000
	var wg sync.WaitGroup
	var readCount int64

	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := 0; j < writesPerWriter; j++ {
				card := fmt.Sprintf(`{"extra":%d,%d}`, n, j)
				s.SetExtendedCard(json.RawMessage(card))
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < reads; i++ {
			w := httptest.NewRecorder()
			s.handleGetExtendedCard(w, &JSONRPCRequest{ID: json.RawMessage("1")})
			atomic.AddInt64(&readCount, 1)
			if w.Code != http.StatusOK && w.Code != 0 {
				t.Errorf("handleGetExtendedCard status = %d", w.Code)
			}
		}
	}()
	wg.Wait()
	if atomic.LoadInt64(&readCount) != reads {
		t.Fatalf("expected %d reads, got %d", reads, atomic.LoadInt64(&readCount))
	}
}

func startTestServer(t *testing.T, s *Server) string {
	t.Helper()
	ts := httptest.NewServer(s.Mux())
	t.Cleanup(ts.Close)
	return ts.URL
}

// ---- from zz_issue2896_test.go ----

func newInputRequiredTask(h *TaskHandler, taskID string) *Task {
	tk := &Task{
		ID:        taskID,
		Skill:     SkillCodeEdit,
		ContextID: "ctx",
		History:   []Message{{MessageID: "initial", Parts: []Part{{Kind: "text", Text: "edit main.go"}}}},
		Status:    TaskStatus{State: TaskStateInputRequired, Timestamp: time.Now()},
		UpdatedAt: time.Now(),
	}
	h.mu.Lock()
	h.tasks[taskID] = tk
	h.mu.Unlock()
	return tk
}

func newIssue2896Handler(t *testing.T) *TaskHandler {
	t.Helper()
	reg := newStubRegistry()
	a := agent.NewAgent(&scriptProvider{script: [][]provider.StreamEvent{
		{{Type: provider.StreamEventText, Text: "edit done"}},
	}}, reg, "test", 5)
	return newHandler(a, reg)
}

func TestIssue2896ContinueTaskMessageIdIdempotency(t *testing.T) {
	h := newIssue2896Handler(t)
	taskID := "task-2896"
	task := newInputRequiredTask(h, taskID)

	follow := Message{MessageID: "follow-1", Parts: []Part{{Kind: "text", Text: "yes, proceed"}}}

	snap1, err := h.continueTask(context.Background(), taskID, follow)
	if err != nil {
		t.Fatalf("first continueTask: %v", err)
	}
	h.mu.Lock()
	histLen := len(task.History)
	state := task.Status.State
	h.mu.Unlock()
	if histLen != 2 {
		t.Fatalf("expected history length 2 after first continue, got %d", histLen)
	}
	if state != TaskStateWorking {
		t.Fatalf("expected working state after continue, got %s", state)
	}

	snap2, err := h.continueTask(context.Background(), taskID, follow)
	if err != nil {
		t.Fatalf("retry continueTask: %v", err)
	}
	h.mu.Lock()
	histLen = len(task.History)
	h.mu.Unlock()
	if histLen != 2 {
		t.Fatalf("#2896: retry with same MessageID appended again (history=%d) - side effect would double-execute", histLen)
	}
	if snap1.ID != snap2.ID {
		t.Fatalf("retry must return the same task, got %q vs %q", snap1.ID, snap2.ID)
	}

	follow2 := Message{MessageID: "follow-2", Parts: []Part{{Kind: "text", Text: "another"}}}
	h.mu.Lock()
	task.Status = TaskStatus{State: TaskStateInputRequired, Timestamp: time.Now()}
	h.mu.Unlock()
	if _, err := h.continueTask(context.Background(), taskID, follow2); err != nil {
		t.Fatalf("second distinct follow-up: %v", err)
	}
	h.mu.Lock()
	histLen = len(task.History)
	h.mu.Unlock()
	if histLen != 3 {
		t.Fatalf("distinct MessageID follow-up must append, history=%d", histLen)
	}
}

func TestIssue2896ContinueTaskMessageIdCrossTaskRejected(t *testing.T) {
	h := newIssue2896Handler(t)
	newInputRequiredTask(h, "task-A")
	newInputRequiredTask(h, "task-B")

	follow := Message{MessageID: "shared-1", Parts: []Part{{Kind: "text", Text: "yes"}}}
	if _, err := h.continueTask(context.Background(), "task-A", follow); err != nil {
		t.Fatalf("first continue on task-A: %v", err)
	}
	_, err := h.continueTask(context.Background(), "task-B", follow)
	if err == nil {
		t.Fatal("#2896: same MessageID mapped to a different task must be rejected")
	}
	if !strings.Contains(err.Error(), "different task") {
		t.Fatalf("expected cross-task rejection error, got: %v", err)
	}
}
