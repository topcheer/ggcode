// failure regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- from issue994_test.go ----

func stdioFakeServer(t *testing.T) (*Client, func()) {
	t.Helper()

	reqRead, reqWrite, err := os.Pipe()
	if err != nil {
		t.Fatalf("request pipe: %v", err)
	}
	respRead, respWrite, err := os.Pipe()
	if err != nil {
		t.Fatalf("response pipe: %v", err)
	}

	client := &Client{
		name:      "stdio-fake",
		transport: "stdio",
		stdin:     reqWrite,
		reader:    bufio.NewReader(respRead),
	}

	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		scanner := bufio.NewScanner(reqRead)
		for scanner.Scan() {
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 {
				continue
			}
			var req struct {
				ID int64 `json:"id"`
			}
			if err := json.Unmarshal(line, &req); err != nil {
				continue
			}
			resp, _ := json.Marshal(map[string]interface{}{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]interface{}{"echo": req.ID},
			})
			respWrite.Write(append(resp, '\n'))
		}
	}()

	cleanup := func() {
		reqWrite.Close()
		reqRead.Close()
		respWrite.Close()
		respRead.Close()
		select {
		case <-serverDone:
		case <-time.After(5 * time.Second):
			t.Error("fake stdio server did not exit")
		}
	}
	return client, cleanup
}

func TestIssue994StdioConcurrentFastResponses(t *testing.T) {
	client, cleanup := stdioFakeServer(t)
	defer cleanup()

	const n = 24
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rctx, rcancel := context.WithTimeout(ctx, 10*time.Second)
			defer rcancel()
			var out struct {
				Echo int64 `json:"echo"`
			}
			if err := client.sendRequest(rctx, "test/concurrent", map[string]interface{}{}, &out); err != nil {
				errs <- fmt.Errorf("req %d: %w", i, err)
				return
			}
			if out.Echo == 0 {
				errs <- fmt.Errorf("req %d: response misrouted (echo=0)", i)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

type errStdin struct{}

func (errStdin) Write(p []byte) (int, error) { return 0, errors.New("synthetic stdin failure") }
func (errStdin) Close() error                { return nil }

func TestIssue994StdioWriteFailureNoWaiterLeak(t *testing.T) {
	client := &Client{
		name:      "stdio-write-fail",
		transport: "stdio",
		stdin:     errStdin{},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	id := NewIntID(1)
	req := Request{JSONRPC: "2.0", Method: "test/method", Params: json.RawMessage(`{}`), ID: &id}
	if _, err := client.sendRequestUnlocked(req, ctx); err == nil {
		t.Fatal("expected write error from failing stdin")
	}

	client.mu.Lock()
	leaked := len(client.waiters)
	client.mu.Unlock()
	if leaked != 0 {
		t.Fatalf("waiter leaked after write failure: %d entries remain", leaked)
	}
}

// ---- from zz_g68_tasks_adapter_test.go ----

type g68FakeCaller struct {
	tasks     bool
	taskCalls int
	syncCalls int
	syncRes   *CallToolResult
	taskErr   error
}

func (f *g68FakeCaller) CallTool(ctx context.Context, name string, args map[string]interface{}) (*CallToolResult, error) {
	f.syncCalls++
	if f.syncRes != nil {
		return f.syncRes, nil
	}
	return &CallToolResult{Content: []ToolContent{{Type: "text", Text: "sync-ok"}}}, nil
}

func (f *g68FakeCaller) CallToolAsTask(ctx context.Context, name string, args map[string]interface{}, opts TaskRequestOptions) (*CallToolResult, *Task, error) {
	f.taskCalls++
	if f.taskErr != nil {
		return nil, nil, f.taskErr
	}
	return &CallToolResult{Content: []ToolContent{{Type: "text", Text: "task-ok"}}}, nil, nil
}

func (f *g68FakeCaller) HasTasks() bool { return f.tasks }

func TestG68TasksAdapterUpgradesTasksCapableCaller(t *testing.T) {
	f := &g68FakeCaller{tasks: true}
	mt := &mcpTool{name: "mcp__srv__t", caller: f, toolName: "t", srvName: "srv"}
	res, err := mt.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if f.taskCalls != 1 || f.syncCalls != 0 {
		t.Fatalf("want 1 task call / 0 sync calls, got task=%d sync=%d", f.taskCalls, f.syncCalls)
	}
	if res.IsError || !strings.Contains(res.Content, "task-ok") {
		t.Fatalf("want task-ok result content, got IsError=%v content=%q", res.IsError, res.Content)
	}
}

func TestG68TasksAdapterFallsBackWithoutTasks(t *testing.T) {
	f := &g68FakeCaller{tasks: false}
	mt := &mcpTool{name: "mcp__srv__s", caller: f, toolName: "s", srvName: "srv"}
	res, err := mt.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if f.syncCalls != 1 || f.taskCalls != 0 {
		t.Fatalf("want 1 sync call / 0 task calls, got sync=%d task=%d", f.syncCalls, f.taskCalls)
	}
	if res.IsError || !strings.Contains(res.Content, "sync-ok") {
		t.Fatalf("want sync-ok result content, got IsError=%v content=%q", res.IsError, res.Content)
	}
}

func TestG68TasksTerminalFailureSurfaces(t *testing.T) {
	f := &g68FakeCaller{tasks: true, taskErr: errors.New("task input_required: missing parameter 'q'")}
	mt := &mcpTool{name: "mcp__srv__e", caller: f, toolName: "e", srvName: "srv"}
	res, err := mt.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("execute returned go-level error (want in-band IsError): %v", err)
	}
	if !res.IsError {
		t.Fatalf("want IsError=true for terminal task failure, got content=%q", res.Content)
	}
	if !strings.Contains(res.Content, "input_required") {
		t.Fatalf("failure reason not surfaced: %q", res.Content)
	}
}

// ---- from zz_issue3763_retry_error_test.go ----

func TestRetryFailureAfterNegotiationSurfacesRealError(t *testing.T) {
	discoverCalls := 0
	srv := &scriptedServer{t: t, handler: func(method string, _ json.RawMessage) (any, *scriptError) {
		switch method {
		case "server/discover":
			discoverCalls++
			if discoverCalls == 1 {

				return nil, &scriptError{
					code: ErrorCodeUnsupportedProtocolVersion,
					msg:  "Requested protocol version does not match supported versions",
					data: map[string]any{
						"requested": ProtocolVersion20260728,
						"supported": []string{latestMCPProtocolVersion},
					},
				}
			}

			return nil, &scriptError{code: -32603, msg: "server process crashed mid-retry"}
		default:
			return nil, &scriptError{code: ErrorCodeMethodNotFound, msg: "method not found: " + method}
		}
	}}
	client, cleanup := srv.start()
	client.EnableStateless()
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := client.Initialize(ctx)
	if err == nil {
		t.Fatal("Initialize succeeded; want the retry failure to surface")
	}

	if !strings.Contains(err.Error(), "crashed mid-retry") {
		t.Errorf("error lost the real retry cause: %v", err)
	}
	if !strings.Contains(err.Error(), "retry after -32022") {
		t.Errorf("error lacks the negotiation-context prefix: %v", err)
	}

	if strings.Contains(err.Error(), "method not found: initialize") {
		t.Errorf("Initialize fell back to legacy handshake against a modern server: %v", err)
	}

	var uerr *UnsupportedProtocolVersionError
	if !errors.As(err, &uerr) {
		t.Errorf("typed negotiation error dropped from chain (dual-era gating needs it): %v", err)
	}
	if strings.HasPrefix(err.Error(), "mcp[scripted]: tools/list") || strings.HasPrefix(err.Error(), "mcp: server does not support") {
		t.Errorf("stale version diagnostic still leads the error: %v", err)
	}
	if got := srv.callsOf("server/discover"); got != 2 {
		t.Errorf("server/discover attempts = %d, want exactly 2 (initial + one retry)", got)
	}
}
