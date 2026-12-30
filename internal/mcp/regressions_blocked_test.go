// blocked regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/topcheer/ggcode/internal/config"
)

// ---- from issue523_test.go ----

func TestWebSocketConcurrentRequestsRoutedByWaiter(t *testing.T) {
	upgrader := websocket.Upgrader{}
	type pending struct {
		id  *ID
		arg string
	}
	var mu sync.Mutex
	var pendingCalls []pending
	var answered bool

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, payload, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req Request
			if err := json.Unmarshal(payload, &req); err != nil {
				continue
			}
			if req.Method != "tools/call" {
				continue
			}
			var params CallToolParams
			_ = json.Unmarshal(req.Params, &params)
			mu.Lock()
			pendingCalls = append(pendingCalls, pending{id: req.ID, arg: params.Arguments["name"].(string)})
			n := len(pendingCalls)
			calls := append([]pending(nil), pendingCalls...)
			mu.Unlock()
			if n < 2 {

				continue
			}

			mu.Lock()
			if answered {
				mu.Unlock()
				continue
			}
			answered = true
			mu.Unlock()
			for i := len(calls) - 1; i >= 0; i-- {
				_ = conn.WriteJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      calls[i].id,
					"result": map[string]any{
						"content": []map[string]any{{"type": "text", "text": "resp-" + calls[i].arg}},
					},
				})
			}
		}
	}))
	defer server.Close()

	client := NewClientFromConfig(config.MCPServerConfig{
		Name: "ws-523",
		Type: "ws",
		URL:  "ws" + strings.TrimPrefix(server.URL, "http"),
	})
	if err := client.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	type outcome struct {
		text string
		err  error
	}
	done := make(chan outcome, 2)
	for _, arg := range []string{"alpha", "beta"} {
		go func(name string) {
			res, err := client.CallTool(ctx, "echo", map[string]interface{}{"name": name})
			if err != nil {
				done <- outcome{err: err}
				return
			}
			if len(res.Content) != 1 {
				done <- outcome{err: errUnexpectedShape(len(res.Content))}
				return
			}
			done <- outcome{text: res.Content[0].Text}
		}(arg)
	}
	got := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case out := <-done:
			if out.err != nil {
				t.Fatalf("concurrent request failed (dropped-response regression, #523 Bug A): %v", out.err)
			}
			if out.text != "resp-alpha" && out.text != "resp-beta" {
				t.Fatalf("unexpected response text %q", out.text)
			}
			if got[out.text] {
				t.Fatalf("duplicate response text %q — one response was consumed twice", out.text)
			}
			got[out.text] = true
		case <-time.After(30 * time.Second):
			t.Fatal("concurrent WS request did not finish in time — response for one caller was dropped (false 120s timeout, #523 Bug A)")
		}
	}
	if len(got) != 2 {
		t.Fatalf("expected both callers answered, got %v", got)
	}
}

func errUnexpectedShape(n int) error {
	return fmt.Errorf("unexpected content length %d", n)
}

func TestHTTPCloseNotBlockedByInflightRequest(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer server.Close()
	defer close(release)

	client := NewClientFromConfig(config.MCPServerConfig{
		Name: "http-523",
		Type: "http",
		URL:  server.URL,
	})
	if err := client.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	reqCtx, reqCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer reqCancel()
	reqDone := make(chan error, 1)
	go func() {
		_, err := client.CallTool(reqCtx, "hang", nil)
		reqDone <- err
	}()

	time.Sleep(200 * time.Millisecond)

	closed := make(chan error, 1)
	go func() { closed <- client.Close() }()
	select {
	case <-closed:

	case <-time.After(2 * time.Second):
		t.Fatal("Close() blocked behind an in-flight HTTP request (#523 Bug B)")
	}

	select {
	case <-reqDone:
	case <-time.After(5 * time.Second):
		t.Fatal("in-flight request did not unwind after Close()")
	}
}

func TestHTTPConcurrentRequestsRunInParallel(t *testing.T) {
	var inFlight, peak int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := atomic.AddInt32(&inFlight, 1)
		for {
			p := atomic.LoadInt32(&peak)
			if cur <= p || atomic.CompareAndSwapInt32(&peak, p, cur) {
				break
			}
		}
		time.Sleep(300 * time.Millisecond)
		atomic.AddInt32(&inFlight, -1)
		w.Header().Set("Content-Type", "application/json")

		body, _ := io.ReadAll(r.Body)
		var env struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.Unmarshal(body, &env)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(env.ID) + `,"result":{"content":[{"type":"text","text":"ok"}]}}`))
	}))
	defer server.Close()

	client := NewClientFromConfig(config.MCPServerConfig{
		Name: "http-par-523",
		Type: "http",
		URL:  server.URL,
	})
	if err := client.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := client.CallTool(ctx, "slow", nil); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent request failed: %v", err)
	}
	if got := atomic.LoadInt32(&peak); got < 2 {
		t.Fatalf("requests were serialized (peak in-flight=%d, want 2) — c.mu still spans the HTTP roundtrip (#523 Bug B)", got)
	}
}

// ---- from readonly_issue996_test.go ----

func TestIssue996ReadOnlyRootCollisionNotBlocked(t *testing.T) {
	allowed := []string{
		"get_dataset",
		"asset_search",
		"offset_query",
		"get_settings",
		"output_stream_read",
		"search_input",
		"list_products",
		"truncate_rows",
		"current_state",
		"runway_info",
		"truncated_stats",
	}
	for _, name := range allowed {
		if isWriteToolName(name) {
			t.Errorf("read-only tool %q wrongly blocked (root collision)", name)
		}
	}
}

func TestIssue996RealWriteToolsStillBlocked(t *testing.T) {
	blocked := []string{
		"set_value",
		"put_record",
		"run_command",
		"exec_query",
		"post_data",
		"delete_row",
		"create_user",
		"update_settings",
		"upsert_record",
		"execute_script",
		"deploy_service",
		"install_package",
		"write_file",
	}
	for _, name := range blocked {
		if !isWriteToolName(name) {
			t.Errorf("write tool %q NOT blocked in read-only mode (fail-open regression)", name)
		}
	}
}

// ---- from readonly_issue997_test.go ----

func TestIssue997CamelCaseWriteToolsBlocked(t *testing.T) {
	blocked := []string{
		"setValue",
		"runJob",
		"editFile",
		"moveItem",
		"postTweet",
		"execScript",
		"putRecord",
		"upsertRecord",
		"HTTPExec",
	}
	for _, name := range blocked {
		if !isWriteToolName(name) {
			t.Errorf("camelCase write tool %q NOT blocked (escape regression)", name)
		}
	}
}

func TestIssue997CamelCaseReadToolsNotBlocked(t *testing.T) {
	allowed := []string{
		"getDataset",
		"searchInput",
		"PostgresQuery",
		"outputStream",
		"truncateRows",
		"assetSearch",
		"offsetQuery",
		"listProducts",
		"getSettings",
		"runwayInfo",
	}
	for _, name := range allowed {
		if isWriteToolName(name) {
			t.Errorf("camelCase read tool %q wrongly blocked (false positive regression)", name)
		}
	}
}

// ---- from readonly_issue998_test.go ----

func TestIssue998AllCapsWriteToolsBlocked(t *testing.T) {
	blocked := []string{
		"DELETE_FILE",
		"DELETE",
		"SET_VALUE",
		"RUN_JOB",
		"PUT_RECORD",
		"EXEC_CMD",
		"POST_TWEET",
		"MOVE_ITEM",
		"EDIT_FILE",
		"EXECUTE_QUERY",
		"EXECUTE_SCRIPT",
		"CREATE_USER",
		"UPDATE_PROFILE",
		"UPLOAD_BLOB",
		"INSTALL_PACKAGE",
		"DEPLOY_APP",
		"WRITE_FILE",
		"RENAME_DIR",
		"UPSERT_RECORD",
	}
	for _, name := range blocked {
		if !isWriteToolName(name) {
			t.Errorf("ALL-CAPS write tool %q NOT blocked (case-only bypass)", name)
		}
	}

	t.Log("note: SETVALUE (no-underscore ALL-CAPS short root) known gap, see comment")
}

func TestIssue998AllCapsReadToolsNotBlocked(t *testing.T) {
	allowed := []string{
		"GET_DATASET",
		"LIST_PRODUCTS",
		"SEARCH_INPUT",
		"FETCH_STATS",
		"QUERY_ROWS",
		"GET_SETTINGS",
		"TRUNCATED_ROWS",
		"ASSET_SEARCH",
		"OUTPUT_STREAM",
	}
	for _, name := range allowed {
		if isWriteToolName(name) {
			t.Errorf("ALL-CAPS read tool %q wrongly blocked (false positive)", name)
		}
	}
}

// ---- from zz_issue3039_test.go ----

func newTestBreakerOpen(t *testing.T, cooldown time.Duration) *serverBreaker {
	t.Helper()
	b := newServerBreaker("srv-probe")
	b.recordFailure(errors.New("connection refused"))
	b.recordFailure(errors.New("connection refused"))
	b.recordFailure(errors.New("connection refused"))
	return b
}

func TestIssue3039_B1_BlockedToolReleasesProbe(t *testing.T) {
	b := newTestBreakerOpen(t, 50*time.Millisecond)
	blocked := &mcpTool{srvName: "s", toolName: "write_thing", breaker: b, blocked: true}

	time.Sleep(100 * time.Millisecond)
	res, err := blocked.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatal("blocked tool must return an error result")
	}

	if blockedNow, msg := b.gate(); blockedNow {
		t.Fatalf("#3039-B1: probe leaked - next call blocked: %s", msg)
	}
}

func TestIssue3039_B1_InvalidArgumentsReleaseProbe(t *testing.T) {
	b := newTestBreakerOpen(t, 50*time.Millisecond)
	m := &mcpTool{srvName: "s", toolName: "thing", breaker: b, caller: nil}
	time.Sleep(100 * time.Millisecond)
	res, err := m.Execute(context.Background(), json.RawMessage(`{not-json`))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content, "parsing tool arguments") {
		t.Fatalf("expected parse error result, got %+v", res)
	}
	if blockedNow, msg := b.gate(); blockedNow {
		t.Fatalf("#3039-B1: probe leaked via parse early-return: %s", msg)
	}
}

type cancelingCaller struct{}

func init() { breakerCooldown = 80 * time.Millisecond }

// ---- from zz_issue3807_test.go ----

func TestIssue3807_NounPostRunAllowed(t *testing.T) {
	allowed := []string{
		"get_post",
		"get_run_status",
		"list_runs",
		"fetch_run_logs",
		"query_posts",
		"getRunStatus",
		"read_run_history",
		"GET_RUN_STATUS",
		"get.run.status",
	}
	for _, name := range allowed {
		if isWriteToolName(name) {
			t.Errorf("read-only noun form %q wrongly blocked", name)
		}
	}
}

func TestIssue3807_WritePostRunStillBlocked(t *testing.T) {
	blocked := []string{
		"post_data",
		"run_command",
		"create_post",
		"delete_run",
		"update_post",
		"trigger_run",
		"start_post",
		"PostData",
		"POST_DATA",
		"post.data",
		"run.query",
		"execute_run",
	}
	for _, name := range blocked {
		if !isWriteToolName(name) {
			t.Errorf("write form %q wrongly allowed", name)
		}
	}
}
