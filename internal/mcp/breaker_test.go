package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestIsInfraErrorClassification(t *testing.T) {
	infra := []string{
		"mcp[srv]: tools/call x: dial tcp 127.0.0.1:9999: connect: connection refused",
		"mcp[srv]: connection closed",
		"mcp[srv]: tools/call x: EOF",
		"mcp[srv]: tools/call x: read tcp ...: i/o timeout",
		"mcp[srv]: tools/call x: context deadline exceeded",
		"mcp[srv]: read goroutine did not return after abort: context canceled",
		"mcp[srv]: caller not connected (server may have crashed or not started)",
	}
	for _, m := range infra {
		if !isInfraError(errors.New(m)) {
			t.Errorf("expected INFRA: %q", m)
		}
	}
	semantic := []string{
		"mcp[srv]: tools/call query: Tool not found: query",
		"mcp[srv]: tools/call x: invalid arguments: missing param p",
		"mcp[srv]: context cancelled: context canceled",
		"mcp[srv]: tools/call x: permission denied for path /etc",
	}
	for _, m := range semantic {
		if isInfraError(errors.New(m)) {
			t.Errorf("expected SEMANTIC: %q", m)
		}
	}
	if isInfraError(nil) {
		t.Error("nil error must not be infra")
	}
}

func TestBreakerOpensAfterThresholdAndFastFails(t *testing.T) {
	b := newServerBreaker("srv")
	for i := 0; i < b.threshold; i++ {
		blocked, _ := b.gate()
		if blocked {
			t.Fatalf("iteration %d: circuit must be closed", i)
		}
		b.recordFailure(errors.New("connection refused"))
	}
	blocked, msg := b.gate()
	if !blocked {
		t.Fatal("circuit must be OPEN after threshold failures")
	}
	if !strings.Contains(msg, `"srv"`) || !strings.Contains(msg, "Do NOT retry") {
		t.Errorf("fast-fail message missing actionable guidance: %q", msg)
	}
}

func TestBreakerProbeFailureReopens(t *testing.T) {
	b := newServerBreaker("srv")
	b.cooldown = 5 * time.Millisecond
	for i := 0; i < b.threshold; i++ {
		b.recordFailure(errors.New("connection reset"))
	}
	time.Sleep(10 * time.Millisecond)
	if blocked, _ := b.gate(); blocked {
		t.Fatal("probe must be allowed after cooldown")
	}
	b.recordFailure(errors.New("connection reset"))
	blocked, _ := b.gate()
	if !blocked {
		t.Fatal("failed probe must reopen the circuit")
	}

	b.cooldown = 50 * time.Millisecond
	time.Sleep(10 * time.Millisecond)
	blocked, msg := b.gate()
	if !blocked || !strings.Contains(msg, "OPEN") {
		t.Fatalf("reopened circuit must block until a fresh cooldown; got blocked=%v msg=%q", blocked, msg)
	}
}

func TestBreakerSuccessResetsCounter(t *testing.T) {
	b := newServerBreaker("srv")
	b.recordFailure(errors.New("connection refused"))
	b.recordFailure(errors.New("connection refused"))
	b.recordSuccess()
	b.recordFailure(errors.New("connection refused"))
	b.recordFailure(errors.New("connection refused"))
	if blocked, _ := b.gate(); blocked {
		t.Fatal("success must reset the consecutive-failure counter")
	}
}

func TestMCPTripWireAcrossSiblingTools(t *testing.T) {

	var calls atomic.Int32
	failing := &countingCaller{calls: &calls, err: errors.New("connection refused")}
	ok := &countingCaller{calls: &calls}
	br := newServerBreaker("srv")

	ta := &mcpTool{name: "mcp__srv__a", caller: failing, toolName: "a", srvName: "srv", breaker: br}
	tb := &mcpTool{name: "mcp__srv__b", caller: ok, toolName: "b", srvName: "srv", breaker: br}

	for i := 0; i < br.threshold; i++ {
		res, _ := ta.Execute(context.Background(), json.RawMessage(`{}`))
		if !res.IsError {
			t.Fatalf("call %d must fail", i)
		}
	}
	if got := calls.Load(); got != int32(br.threshold) {
		t.Fatalf("expected exactly %d transport calls, got %d", br.threshold, got)
	}
	res, _ := tb.Execute(context.Background(), json.RawMessage(`{}`))
	if !res.IsError {
		t.Fatal("sibling tool must be fast-failed by the open breaker")
	}
	if calls.Load() != int32(br.threshold) {
		t.Fatalf("sibling fast-fail must NOT attempt transport; calls=%d", calls.Load())
	}
	if !strings.Contains(res.Content, "circuit breaker is OPEN") {
		t.Errorf("sibling fast-fail must carry breaker message, got: %q", res.Content)
	}
}

func TestAdapterSharesBreakerAcrossRegisteredTools(t *testing.T) {
	adapter := NewAdapter("srv", nil, []ToolDefinition{
		{Name: "a"}, {Name: "b"},
	})
	if adapter.breaker == nil {
		t.Fatal("NewAdapter must create the per-server breaker")
	}
	adapter.breaker.threshold = 1
	adapter.breaker.recordFailure(errNotConnected{server: "srv"})
	blocked, msg := adapter.breaker.gate()
	if !blocked || !strings.Contains(msg, "OPEN") {
		t.Fatalf("expected open circuit, blocked=%v msg=%q", blocked, msg)
	}
}

type countingCaller struct {
	calls  *atomic.Int32
	err    error
	result *CallToolResult
	onCall func()
}

func (c *countingCaller) CallTool(ctx context.Context, name string, args map[string]interface{}) (*CallToolResult, error) {
	c.calls.Add(1)
	if c.onCall != nil {
		c.onCall()
	}
	if c.err != nil {
		return nil, c.err
	}
	if c.result != nil {
		return c.result, nil
	}
	return &CallToolResult{}, nil
}
