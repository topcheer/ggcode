package plugin

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// CommandTool read its stdout pipe through io.LimitReader(1 MiB + 1): once the
// cap was reached it stopped draining, the child blocked on the full pipe and
// Wait() only returned when the context expired (ctx timeout, error result).
func TestCommandToolLargeOutputReturnsPromptlyTruncated(t *testing.T) {
	ct := NewCommandTool("big", "writes 2 MiB", "sh", []string{"-c", "head -c 2097152 /dev/zero | tr '\\0' x"})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	start := time.Now()
	res, err := ct.Execute(ctx, json.RawMessage(`{}`))
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if ctx.Err() != nil {
		t.Fatalf("command ran into the context deadline (deadlock): %v after %s", ctx.Err(), elapsed)
	}
	if elapsed > 10*time.Second {
		t.Fatalf("2 MiB output took %s: pipe is not drained past the cap", elapsed)
	}
	if res.IsError {
		t.Fatalf("unexpected error result: %s", res.Content)
	}
	if !strings.Contains(res.Content, "...[output truncated at 1MB]") {
		t.Fatal("output over the cap must carry the truncation notice")
	}
	if n := len(res.Content); n > (1<<20)+len("\n...[output truncated at 1MB]") {
		t.Fatalf("returned %d bytes, want at most 1 MiB plus the notice", n)
	}
	if !strings.HasPrefix(res.Content, "xxxx") {
		t.Fatalf("output should start with the child's data, got %q", res.Content[:32])
	}
}

func TestCappedOutputKeepsHeadCountsAll(t *testing.T) {
	c := &cappedOutput{max: 4}
	n, err := c.Write([]byte("ab"))
	if n != 2 || err != nil {
		t.Fatalf("write ab: n=%d err=%v", n, err)
	}
	n, err = c.Write([]byte("cdefgh"))
	if n != 6 || err != nil {
		t.Fatalf("short write reported: n=%d err=%v (io.Copy would abort with ErrShortWrite)", n, err)
	}
	if string(c.buf) != "abcd" {
		t.Fatalf("buf = %q, want abcd", c.buf)
	}
	if c.total != 8 {
		t.Fatalf("total = %d, want 8", c.total)
	}
}
