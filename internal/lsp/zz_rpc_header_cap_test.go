package lsp

import (
	"bufio"
	"io"
	"strings"
	"testing"
)

// endlessReader never emits a newline: the old ReadString('\n') header read
// buffered all of it, so a misbehaving server could grow memory without bound.
type endlessReader struct{}

func (endlessReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'A'
	}
	return len(p), nil
}

func TestRPCHeaderLineWithoutNewlineIsRejected(t *testing.T) {
	r := bufio.NewReaderSize(io.LimitReader(endlessReader{}, 64<<20), 64<<10)
	_, err := readRPCMessage(r)
	if err == nil {
		t.Fatal("an endless header line must fail with the header cap error, not buffer forever")
	}
	if !strings.Contains(err.Error(), "header line exceeds") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRPCHeaderBlockTooLargeIsRejected(t *testing.T) {
	// Many short, well-formed header lines that together blow the block cap.
	var sb strings.Builder
	for sb.Len() <= maxRPCHeaderBytes {
		sb.WriteString("X-Pad: 0123456789abcdef0123456789abcdef\r\n")
	}
	sb.WriteString("Content-Length: 2\r\n\r\n{}")
	r := bufio.NewReader(strings.NewReader(sb.String()))
	if _, err := readRPCMessage(r); err == nil || !strings.Contains(err.Error(), "header block exceeds") {
		t.Fatalf("expected header block cap error, got %v", err)
	}
}

func TestRPCHeaderJustUnderCapStillReads(t *testing.T) {
	body := `{"jsonrpc":"2.0","id":1,"result":{}}`
	pad := strings.Repeat("p", maxRPCHeaderBytes-len("X-Pad: \r\n")-len("Content-Length: 34\r\n")-8) // leave room for the second header and the CRLF terminator
	head := "X-Pad: " + pad + "\r\nContent-Length: " + itoa(len(body)) + "\r\n\r\n"
	if len(head) > maxRPCHeaderBytes {
		t.Fatalf("test fixture header %d bytes exceeds cap %d", len(head), maxRPCHeaderBytes)
	}
	msg, err := readRPCMessage(bufio.NewReader(strings.NewReader(head + body)))
	if err != nil {
		t.Fatalf("a header block within the cap must still parse: %v", err)
	}
	if string(msg.ID) != "1" {
		t.Fatalf("unexpected message: %+v", msg)
	}
}
