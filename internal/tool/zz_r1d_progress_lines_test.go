package tool

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// The streaming writer's text window is bounded (5 lines) but the line count
// it reports next to every window is the stream's real length - including
// the writes the 300 ms throttle swallowed - and two writers sharing one
// counter (stdout + stderr) report the sum.
func TestStreamingProgressWriterReportsCumulativeLines(t *testing.T) {
	var mu sync.Mutex
	var windows []string
	var counts []int
	prog := commandProgress{
		text: func(_, _, out string) {
			mu.Lock()
			windows = append(windows, out)
			mu.Unlock()
		},
		lines: func(_ string, n int) {
			mu.Lock()
			counts = append(counts, n)
			mu.Unlock()
		},
	}
	total := new(int64)
	var buf bytes.Buffer
	out := newStreamingProgressWriter(&buf, nil, prog, total)
	errw := newStreamingProgressWriter(&buf, nil, prog, total)

	for i := 1; i <= 300; i++ {
		fmt.Fprintf(out, "line-%03d\n", i) // one burst: only the first write emits
	}
	out.flush()

	// latest returns the newest window and its count.
	latest := func() (string, int) {
		mu.Lock()
		defer mu.Unlock()
		return windows[len(windows)-1], counts[len(counts)-1]
	}
	nEmit := func() (int, int) {
		mu.Lock()
		defer mu.Unlock()
		return len(windows), len(counts)
	}
	w, c := nEmit()
	if w < 2 || w != c {
		t.Fatalf("every window carries its count: %d windows, %d counts", w, c)
	}
	// The first emit happens on the first write (count 1); the flush reports
	// the burst's real length next to a 5-line window.
	mu.Lock()
	first := counts[0]
	mu.Unlock()
	if first != 1 {
		t.Fatalf("first window count = %d, want 1 (the line written so far)", first)
	}
	lastWindow, lastCount := latest()
	if n := strings.Count(lastWindow, "\n"); n > 4 {
		t.Fatalf("a window carries at most 5 lines, got %d newlines: %q", n, lastWindow)
	}
	if lastCount != 300 {
		t.Fatalf("count after 300 throttled lines = %d, want 300", lastCount)
	}
	if !strings.Contains(lastWindow, "line-300") {
		t.Fatalf("window must show the newest line: %q", lastWindow)
	}
	// The second writer shares the counter: its first write emits at once
	// (301), its flush reports both streams after the burst.
	for i := 1; i <= 10; i++ {
		fmt.Fprintf(errw, "warn-%02d\n", i)
	}
	errw.flush()
	mu.Lock()
	prev, last := counts[len(counts)-2], counts[len(counts)-1]
	mu.Unlock()
	if prev != 301 {
		t.Fatalf("stderr's first write reports the shared counter = %d, want 301", prev)
	}
	if last != 310 {
		t.Fatalf("shared counter after stderr burst = %d, want 310", last)
	}
	if got := atomic.LoadInt64(total); got != 310 {
		t.Fatalf("counter = %d, want 310", got)
	}
	// Both writers share that one counter (production wires stdout and stderr
	// through the same linesTotal, run_command.go streamOutput).
	if out.linesTotal != errw.linesTotal {
		t.Fatal("stdout and stderr writers must share one line counter")
	}
	// A window is never empty: emitTailLocked always prefixes the tail.
	mu.Lock()
	defer mu.Unlock()
	for i, w := range windows {
		if !strings.HasPrefix(w, "[...] ") {
			t.Fatalf("window %d = %q, want the [...] tail prefix", i, w)
		}
	}
}

// commandProgressFrom reads both callbacks from the context and emit sends
// the window first, then the count; an empty window or count is skipped.
func TestCommandProgressEmitWindowThenCount(t *testing.T) {
	var order []string
	ctx := context.WithValue(context.Background(), ToolProgressKey{}, ToolProgressFunc(
		func(_, _, out string) { order = append(order, "text:"+out) },
	))
	ctx = context.WithValue(ctx, ToolProgressLinesKey{}, ToolProgressLinesFunc(
		func(_ string, n int) { order = append(order, fmt.Sprintf("lines:%d", n)) },
	))
	prog := commandProgressFrom(ctx)
	prog.emit("run_command", "[...] a\nb", 12)
	if len(order) != 2 || order[0] != "text:[...] a\nb" || order[1] != "lines:12" {
		t.Fatalf("emit order = %v", order)
	}
	order = nil
	prog.emit("run_command", "", 12)
	prog.emit("run_command", "[...] c", 0)
	if len(order) != 2 || order[0] != "lines:12" || order[1] != "text:[...] c" {
		t.Fatalf("empty parts are skipped, got %v", order)
	}
	// Absent keys: nothing to emit through, no panic.
	if p := commandProgressFrom(context.Background()); p.text != nil || p.lines != nil {
		t.Fatalf("no keys must yield no callbacks: %+v", p)
	}
	commandProgressFrom(context.Background()).emit("run_command", "x", 1)
}
