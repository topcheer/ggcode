package main

import (
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeTimers drives the coalescer's flush timer by hand.
type fakeTimers struct {
	mu    sync.Mutex
	queue []func()
}

func (f *fakeTimers) after(_ time.Duration, fn func()) *time.Timer {
	f.mu.Lock()
	f.queue = append(f.queue, fn)
	f.mu.Unlock()
	return time.NewTimer(time.Hour) // never fires; the test runs fn itself
}

func (f *fakeTimers) fire() {
	f.mu.Lock()
	fns := f.queue
	f.queue = nil
	f.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

func (f *fakeTimers) pending() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.queue)
}

// Staging keeps the latest output per tool and flushes one batch per
// interval: three updates for two tools cost one flush with two entries.
func TestToolProgressCoalescerBatchesLatestPerTool(t *testing.T) {
	timers := &fakeTimers{}
	var batches [][]toolProgressUpdate
	c := newToolProgressCoalescer(func(b []toolProgressUpdate) { batches = append(batches, b) })
	c.after = timers.after

	c.stage("t1", "bash", "a")
	c.stage("t1", "bash", "a\nb")
	c.stage("t2", "run_command", "x")
	c.stage("", "ignored", "no id")
	if got := timers.pending(); got != 1 {
		t.Fatalf("one flush must be scheduled, got %d", got)
	}
	if len(batches) != 0 {
		t.Fatalf("nothing flushes before the interval, got %d batch(es)", len(batches))
	}
	timers.fire()
	if len(batches) != 1 {
		t.Fatalf("one batch expected after the interval, got %d", len(batches))
	}
	if len(batches[0]) != 2 {
		t.Fatalf("one batch with two tools expected, got %d", len(batches[0]))
	}
	latest := map[string]string{}
	for _, u := range batches[0] {
		latest[u.toolID] = u.output
	}
	if latest["t1"] != "a\nb" || latest["t2"] != "x" {
		t.Fatalf("latest output per tool expected, got %v", latest)
	}
	if timers.pending() != 0 {
		t.Fatalf("no flush may stay scheduled after draining, got %d", timers.pending())
	}
}

// Output staged while a flush is in flight schedules the next flush.
func TestToolProgressCoalescerRearmsWhileFlushing(t *testing.T) {
	timers := &fakeTimers{}
	var batches int
	var c *toolProgressCoalescer
	c = newToolProgressCoalescer(func([]toolProgressUpdate) {
		batches++
		if batches == 1 {
			// New output arrives while the first batch is being delivered.
			c.stage("t1", "bash", "during flush")
		}
	})
	c.after = timers.after
	c.stage("t1", "bash", "first")
	timers.fire()
	if batches != 1 {
		t.Fatalf("first flush ran %d time(s)", batches)
	}
	if timers.pending() != 1 {
		t.Fatalf("staging during a flush must schedule the next one, pending = %d", timers.pending())
	}
	timers.fire()
	if batches != 2 {
		t.Fatalf("second flush ran %d time(s)", batches)
	}
	if timers.pending() != 0 {
		t.Fatalf("nothing may stay scheduled, pending = %d", timers.pending())
	}
}

// A producer reports its cumulative line count right after its window; one
// flush delivers both for the tool, whichever order they were staged in, and
// a count without a window is still delivered.
func TestToolProgressCoalescerMergesLinesWithWindow(t *testing.T) {
	timers := &fakeTimers{}
	var batches [][]toolProgressUpdate
	c := newToolProgressCoalescer(func(b []toolProgressUpdate) { batches = append(batches, b) })
	c.after = timers.after

	c.stage("t1", "run_command", "[...] a\nb")
	c.stageLines("t1", 120)
	c.stageLines("t2", 7)
	c.stage("", "ignored", "x")
	c.stageLines("", 9)
	if got := timers.pending(); got != 1 {
		t.Fatalf("one flush must be scheduled, got %d", got)
	}
	timers.fire()
	if len(batches) != 1 || len(batches[0]) != 2 {
		t.Fatalf("one batch with two tools expected, got %d batches / %d entries", len(batches), len(batches[0]))
	}
	byID := map[string]toolProgressUpdate{}
	for _, u := range batches[0] {
		byID[u.toolID] = u
	}
	if u := byID["t1"]; u.toolName != "run_command" || u.output != "[...] a\nb" || u.lines != 120 {
		t.Fatalf("window and count must travel together: %+v", u)
	}
	if u := byID["t2"]; u.output != "" || u.lines != 7 {
		t.Fatalf("a count without a window must still be delivered: %+v", u)
	}
	// Within one pending entry the count survives a newer window, and a count
	// staged first is kept for the window that follows (either order).
	c.stageLines("t1", 120)
	c.stage("t1", "run_command", "[...] c")
	if u := c.pending["t1"]; u.output != "[...] c" || u.lines != 120 {
		t.Fatalf("a newer window must keep the pending count: %+v", u)
	}
	c.stage("t3", "wait_command", "[...] d")
	c.stageLines("t3", 5)
	if u := c.pending["t3"]; u.output != "[...] d" || u.lines != 5 {
		t.Fatalf("a count staged after its window must land on it: %+v", u)
	}
	timers.fire()
	if len(batches) != 2 || len(batches[1]) != 2 {
		t.Fatalf("second batch with two tools expected, got %d batches / %d entries", len(batches), len(batches[len(batches)-1]))
	}
	for _, u := range batches[1] {
		if (u.toolID == "t1" && (u.output != "[...] c" || u.lines != 120)) || (u.toolID == "t3" && (u.output != "[...] d" || u.lines != 5)) {
			t.Fatalf("window and count must travel together: %+v", u)
		}
	}
	var nilCoalescer *toolProgressCoalescer
	nilCoalescer.stageLines("t1", 1) // must not panic
}

func TestToolProgressCoalescerNilAndEmptyIgnored(t *testing.T) {
	var nilCoalescer *toolProgressCoalescer
	nilCoalescer.stage("t1", "bash", "x") // must not panic
	timers := &fakeTimers{}
	c := newToolProgressCoalescer(nil)
	c.after = timers.after
	c.stage("", "bash", "x")
	if timers.pending() != 0 {
		t.Fatalf("an update without a call id must be dropped, pending = %d", timers.pending())
	}
	c.drain() // nil flush is fine
	if got := len(c.pending); got != 0 {
		t.Fatalf("nothing may be pending, got %d", got)
	}
}

// The wiring must run where the shell and the agent both exist, and set
// both callbacks.
func TestOpenTUIWiresToolProgressAndVerify(t *testing.T) {
	src, err := os.ReadFile("tui2_open.go")
	if err != nil {
		t.Fatalf("read tui2_open.go: %v", err)
	}
	wire := strings.Index(string(src), "func wireOpenTUIRuntime(")
	call := strings.Index(string(src), "wireOpenTUIToolProgress(ag, sh)")
	if wire < 0 || call < wire {
		t.Fatal("wireOpenTUIRuntime must call wireOpenTUIToolProgress(ag, sh)")
	}
	impl, err := os.ReadFile("tui2_tool_progress.go")
	if err != nil {
		t.Fatalf("read tui2_tool_progress.go: %v", err)
	}
	for _, want := range []string{"ag.SetToolProgressCallback(coalescer.stage)", "ag.SetToolProgressLinesCallback(coalescer.stageLines)", "ag.SetVerifyCallbacks(sh.VerifyProgress, sh.VerifyResult)"} {
		if !strings.Contains(string(impl), want) {
			t.Fatalf("tui2_tool_progress.go must contain %q", want)
		}
	}
}
