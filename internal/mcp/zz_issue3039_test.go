package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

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
