//go:build goolm

package mcp

import (
	"bufio"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// issue597PinLineMax lowers the SSE/NDJSON line cap for a test whose
// "oversized" fixture is 2 MiB. The production cap is derived from
// util.ReadLimitMCP (a 2 MiB line is a legitimate tool result now), so these
// guards pin the old cap to keep exercising the too-long branch.
func issue597PinLineMax(t *testing.T, max int) {
	t.Helper()
	old := mcpLineMax
	mcpLineMax = max
	t.Cleanup(func() { mcpLineMax = old })
}

func TestIssue597_M1_SSEResponseIDMatching(t *testing.T) {
	stream := "data: " + `{"jsonrpc":"2.0","id":111,"result":{"content":[{"type":"text","text":"foreign"}]}}` + "\n\n" +
		"data: " + `{"jsonrpc":"2.0","id":222,"result":{"content":[{"type":"text","text":"ours"}]}}` + "\n\n"

	ours := NewIntID(222)
	resp, err := extractSSEResponseForID([]byte(stream), &ours)
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	var payload struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	_ = json.Unmarshal(resp.Result, &payload)
	if len(payload.Content) == 0 || payload.Content[0].Text != "ours" {
		t.Fatalf("cross-injection: got %v", string(resp.Result))
	}

	any, err := extractSSEResponse([]byte(stream))
	if err != nil {
		t.Fatalf("legacy extract: %v", err)
	}
	_ = any
}

func TestIssue597_M1_NoMatchingIDReportsError(t *testing.T) {
	stream := "data: " + `{"jsonrpc":"2.0","id":111,"result":{}}` + "\n\n"
	ours := NewIntID(999)
	_, err := extractSSEResponseForID([]byte(stream), &ours)
	if err == nil {
		t.Fatal("expected error when no response carries our id")
	}
}

func TestIssue597_M2_OversizedSSELineSurfacesError(t *testing.T) {
	issue597PinLineMax(t, 1024*1024)
	huge := "data: " + strings.Repeat("x", 2*1024*1024) + "\n\n"
	events, scanErr := extractAllSSEDataChecked([]byte(huge))
	if scanErr == nil {
		t.Fatalf("expected scanner error for 2MB line, got none (%d events)", len(events))
	}
	if len(events) != 0 {
		t.Fatalf("oversized line must not silently truncate into events: %d", len(events))
	}
	if !strings.Contains(scanErr.Error(), "scanning SSE") {
		t.Fatalf("error should carry SSE context: %v", scanErr)
	}
	if !strings.Contains(scanErr.Error(), "single line exceeds the 1048576-byte limit") || !errors.Is(scanErr, bufio.ErrTooLong) {
		t.Fatalf("error must name the cap in effect and wrap ErrTooLong: %v", scanErr)
	}
}

func TestIssue605_G1_MidStreamErrTooLongNotSwallowed(t *testing.T) {
	issue597PinLineMax(t, 1024*1024)
	body := "data: " + `{"jsonrpc":"2.0","method":"notifications/progress","params":{}}` + "\n\n" +
		"data: " + strings.Repeat("x", 2*1024*1024) + "\n\n"
	_, err := extractSSEResponse([]byte(body))
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "scanning SSE") {
		t.Fatalf("truncation cause must outrank count message, got: %v", err)
	}
}
