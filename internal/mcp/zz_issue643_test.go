package mcp

import (
	"bufio"
	"context"
	"io"
	"strings"
	"testing"
)

func TestIssue643_NDJSONLineLengthBounded(t *testing.T) {

	huge := strings.NewReader("{" + strings.Repeat("a", maxNDJSONLineLength+1024) + "}\n")
	r := bufio.NewReaderSize(huge, 4096)
	_, err := readBoundedLine(r, maxNDJSONLineLength)
	if err == nil {
		t.Fatal("expected error for line exceeding maxNDJSONLineLength")
	}
	if !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("unexpected error: %v", err)
	}

	legit := bufio.NewReader(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{}}` + "\n"))
	line, err := readBoundedLine(legit, maxNDJSONLineLength)
	if err != nil {
		t.Fatalf("legit line failed: %v", err)
	}
	if !strings.HasSuffix(string(line), "\n") {
		t.Fatal("line should retain its trailing newline")
	}
}

func TestIssue643_ReadMessageUsesBoundedNDJSON(t *testing.T) {
	c := &Client{name: "ndjson"}
	c.reader = bufio.NewReader(strings.NewReader(`{"jsonrpc":"2.0","id":7,"result":{"ok":true}}` + "\n"))
	msg, err := c.readMessage(context.Background())
	if err != nil {
		t.Fatalf("readMessage failed: %v", err)
	}
	resp, ok := msg.(*Response)
	if !ok {
		t.Fatalf("expected *Response, got %T", msg)
	}
	if string(resp.ID) != "7" {
		t.Fatalf("unexpected id %s", resp.ID)
	}
}

var _ io.Reader = (*strings.Reader)(nil)
