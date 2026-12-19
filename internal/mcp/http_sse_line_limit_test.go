package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/util"
)

const largeResultSize = 2 * 1024 * 1024

// largeResultJSONRPC builds a JSON-RPC response for the request id rawID whose
// text tool result is largeResultSize bytes - a single line well over the
// former 1 MiB scanner cap.
func largeResultJSONRPC(t *testing.T, rawID json.RawMessage) string {
	t.Helper()
	payload, err := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      rawID,
		"result": map[string]interface{}{
			"content": []map[string]string{{"type": "text", "text": strings.Repeat("x", largeResultSize)}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(payload)
}

// decodeRequestID reads the JSON-RPC request body and returns its raw id so
// the fake server can answer with a matching id. Only POSTs carry one; the
// client's OAuth discovery probe and notification stream are routed away by
// newStreamableHTTPClient.
func decodeRequestID(t *testing.T, r *http.Request) json.RawMessage {
	t.Helper()
	var req struct {
		ID json.RawMessage `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		t.Errorf("decode request: %v", err)
	}
	return req.ID
}

func newStreamableHTTPClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			// OAuth discovery probe / standalone GET notification stream.
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	client := NewClientFromConfig(config.MCPServerConfig{Name: "big-line", Type: "http", URL: server.URL})
	if err := client.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func requireLargeTextResult(t *testing.T, result *CallToolResult, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("tools/call must deliver a %d-byte single-line result, got: %v", largeResultSize, err)
	}
	if result == nil || len(result.Content) != 1 || result.Content[0].Text != strings.Repeat("x", largeResultSize) {
		t.Fatalf("result truncated or malformed: %+v", result)
	}
}

// A Streamable HTTP server may answer tools/call with one SSE data: line that
// carries the whole result. The line cap has to match the body limit the
// JSON path already grants, or such a result fails with "token too long".
func TestStreamableHTTPDeliversLargeSingleLineSSEResult(t *testing.T) {
	client := newStreamableHTTPClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: message\ndata: "+largeResultJSONRPC(t, decodeRequestID(t, r))+"\n\n")
	})
	result, err := client.CallTool(context.Background(), "big", nil)
	requireLargeTextResult(t, result, err)
}

// Same for the line scanners that work on an already-read body: the buffered
// SSE extractor (whole-body SSE frames) and the NDJSON fallback (multi-line
// application/json body). Both used to stop at 1 MiB.
func TestStreamableHTTPDeliversLargeSingleLineBufferedSSEAndNDJSONResults(t *testing.T) {
	t.Run("buffered-sse-extractor", func(t *testing.T) {
		resp, err := extractSSEResponse([]byte("event: message\ndata: " + largeResultJSONRPC(t, json.RawMessage("7")) + "\n\n"))
		if err != nil {
			t.Fatalf("buffered SSE extraction must deliver a %d-byte single-line result, got: %v", largeResultSize, err)
		}
		var result CallToolResult
		if err := json.Unmarshal(resp.Result, &result); err != nil {
			t.Fatal(err)
		}
		requireLargeTextResult(t, &result, nil)
	})
	t.Run("ndjson", func(t *testing.T) {
		client := newStreamableHTTPClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			// Two messages: the whole-body parse fails and the NDJSON
			// line scanner has to recover the (large) response line.
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","method":"notifications/progress","params":{}}`+"\n"+largeResultJSONRPC(t, decodeRequestID(t, r))+"\n")
		})
		result, err := client.CallTool(context.Background(), "big", nil)
		requireLargeTextResult(t, result, err)
	})
}

// The cap is real: a line beyond it fails with an error that names the limit
// (never a panic, never a silently truncated result), on the streaming SSE
// path and the NDJSON fallback alike.
func TestStreamableHTTPLineBeyondCapSurfacesLimitError(t *testing.T) {
	oldMax := mcpLineMax
	mcpLineMax = 1024 * 1024
	t.Cleanup(func() { mcpLineMax = oldMax })

	assertLimitError := func(t *testing.T, err error) {
		t.Helper()
		if err == nil {
			t.Fatal("a line beyond the cap must fail the call")
		}
		if !errors.Is(err, bufio.ErrTooLong) {
			t.Fatalf("error must wrap bufio.ErrTooLong, got: %v", err)
		}
		if !strings.Contains(err.Error(), "single line exceeds the 1048576-byte limit") {
			t.Fatalf("error must name the limit in effect, got: %v", err)
		}
	}
	t.Run("streamed-sse", func(t *testing.T) {
		client := newStreamableHTTPClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: message\ndata: "+largeResultJSONRPC(t, decodeRequestID(t, r))+"\n\n")
		})
		_, err := client.CallTool(context.Background(), "big", nil)
		assertLimitError(t, err)
	})
	t.Run("ndjson", func(t *testing.T) {
		client := newStreamableHTTPClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","method":"notifications/progress","params":{}}`+"\n"+largeResultJSONRPC(t, decodeRequestID(t, r))+"\n")
		})
		_, err := client.CallTool(context.Background(), "big", nil)
		assertLimitError(t, err)
	})
}

// The production cap tracks the MCP body limit (a body ReadAll admits is
// always scannable line-wise), while the standalone notification stream keeps
// its small-frame cap instead of inheriting the 100 MiB one.
func TestMCPLineCapsTrackBodyLimit(t *testing.T) {
	if int64(mcpLineMax) <= util.ReadLimitMCP {
		t.Fatalf("mcpLineMax (%d) must cover a body of util.ReadLimitMCP (%d) bytes", mcpLineMax, util.ReadLimitMCP)
	}
	if mcpNotifLineMax >= mcpLineMax {
		t.Fatalf("notification stream cap (%d) must stay below the response line cap (%d)", mcpNotifLineMax, mcpLineMax)
	}
}
