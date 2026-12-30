package im

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

// gatedSink blocks every send until release is closed, then records the event.
// entered is closed on the first Send, so tests can tell when the dispatcher
// is actually parked inside the gated send rather than still about to pick
// its first event off the channel.
type gatedSink struct {
	name      string
	release   chan struct{}
	entered   chan struct{}
	enterOnce sync.Once

	mu     sync.Mutex
	events []OutboundEvent
}

func newGatedSink(name string) *gatedSink {
	return &gatedSink{name: name, release: make(chan struct{}), entered: make(chan struct{})}
}

func (s *gatedSink) Name() string { return s.name }

func (s *gatedSink) Send(ctx context.Context, _ ChannelBinding, event OutboundEvent) error {
	s.enterOnce.Do(func() { close(s.entered) })
	select {
	case <-s.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	s.mu.Lock()
	s.events = append(s.events, event)
	s.mu.Unlock()
	return nil
}

func (s *gatedSink) texts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.events))
	for _, ev := range s.events {
		out = append(out, ev.Text)
	}
	return out
}

var _ Sink = (*gatedSink)(nil)

func emitterBuffered(e *IMEmitter) int {
	e.mu.Lock()
	st := e.state
	e.mu.Unlock()
	if st == nil {
		return 0
	}
	st.mu.RLock()
	defer st.mu.RUnlock()
	return len(st.ch)
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func containsText(texts []string, want string) bool {
	for _, got := range texts {
		if got == want {
			return true
		}
	}
	return false
}

// parkDispatcherAndRefill waits until the dispatcher is inside the gated send
// and then tops the buffer back up. A full buffer alone does not guarantee
// that the next enqueue blocks: on a loaded runner the dispatcher may not have
// taken its first event yet, and when it does the freed slot lets the critical
// emit through at once (the test then failed as "returned while the buffer was
// still full"). Once the dispatcher is parked in the sink nothing drains the
// channel, so the refill stays in place.
func parkDispatcherAndRefill(t *testing.T, e *IMEmitter, sink *gatedSink) {
	t.Helper()
	select {
	case <-sink.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("dispatcher never reached the sink")
	}
	for emitterBuffered(e) < cap(e.state.ch) {
		_ = e.EmitText("refill")
	}
	if got := emitterBuffered(e); got != cap(e.state.ch) {
		t.Fatalf("buffer not full after refill: %d/%d", got, cap(e.state.ch))
	}
}

// A full dispatch buffer used to drop everything, including the approval or
// ask_user prompt the agent was blocked on. Critical prompts now wait for room.
func TestIMEmitter_CriticalTextSurvivesFullBuffer(t *testing.T) {
	mgr := NewManager()
	sink := newGatedSink("qq")
	mgr.RegisterSink(sink)
	mgr.currentBindings["qq"] = &ChannelBinding{Adapter: "qq", ChannelID: "ch1"}
	e := NewIMEmitter(mgr, "en", "/tmp")
	defer e.Close()

	// The dispatcher gets stuck on the first gated send, the next 256 events
	// fill the channel and everything after that is dropped. Whether the
	// dispatcher already took the first event before the buffer saturated
	// depends on scheduling, so the "full" state is asserted by
	// parkDispatcherAndRefill, which waits for the park and tops the buffer
	// up; polling for it here timed out on a loaded runner when the dispatcher
	// popped one event right after saturation (255/256 forever).
	for i := 0; i < 300; i++ {
		_ = e.EmitText(fmt.Sprintf("noise-%d", i))
	}
	parkDispatcherAndRefill(t, e, sink)

	// Ordinary events stay non-blocking and are dropped while the buffer is full.
	start := time.Now()
	_ = e.EmitText("dropped-normal")
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("EmitText blocked for %s on a full buffer", elapsed)
	}

	// The critical prompt waits instead of being dropped...
	delivered := make(chan struct{})
	go func() {
		defer close(delivered)
		_ = e.EmitCriticalText("approve run_command?")
	}()
	select {
	case <-delivered:
		t.Fatal("EmitCriticalText returned while the buffer was still full")
	case <-time.After(200 * time.Millisecond):
	}

	// ...and goes out as soon as room appears, well inside the timeout.
	close(sink.release)
	select {
	case <-delivered:
	case <-time.After(imEmitterEnqueueTimeout):
		t.Fatal("EmitCriticalText did not return after the buffer drained")
	}
	waitUntil(t, "critical prompt delivery", func() bool { return containsText(sink.texts(), "approve run_command?") })
	if containsText(sink.texts(), "dropped-normal") {
		t.Fatal("a dropped ordinary event must not be resurrected")
	}
}

// Close() must not close the channel under a sender that is blocked on the
// full buffer; it waits for the sender and both return once the sink drains.
func TestIMEmitter_CloseWhileCriticalSendBlocked(t *testing.T) {
	mgr := NewManager()
	sink := newGatedSink("qq")
	mgr.RegisterSink(sink)
	mgr.currentBindings["qq"] = &ChannelBinding{Adapter: "qq", ChannelID: "ch1"}
	e := NewIMEmitter(mgr, "en", "/tmp")

	for i := 0; i < 300; i++ {
		_ = e.EmitText(fmt.Sprintf("noise-%d", i))
	}
	waitUntil(t, "full buffer", func() bool { return emitterBuffered(e) == cap(e.state.ch) })
	parkDispatcherAndRefill(t, e, sink)

	delivered := make(chan struct{})
	go func() {
		defer close(delivered)
		_ = e.EmitCriticalText("approve run_command?")
	}()
	time.Sleep(100 * time.Millisecond)

	closed := make(chan struct{})
	go func() {
		defer close(closed)
		e.Close()
	}()

	close(sink.release)
	select {
	case <-closed:
	case <-time.After(imEmitterEnqueueTimeout + 2*time.Second):
		t.Fatal("Close() did not return after the blocked send completed")
	}
	select {
	case <-delivered:
	case <-time.After(time.Second):
		t.Fatal("blocked EmitCriticalText did not return")
	}
}

// The bounded wait really is bounded: while the dispatcher is stuck and the
// buffer stays full, a timed enqueue gives up after the timeout instead of
// blocking forever.
func TestIMEmitterState_EnqueueTimeout(t *testing.T) {
	mgr := NewManager()
	sink := newGatedSink("qq")
	mgr.RegisterSink(sink)
	mgr.currentBindings["qq"] = &ChannelBinding{Adapter: "qq", ChannelID: "ch1"}

	st := newIMEmitterState()
	defer st.close()
	// Fill the buffer exactly: cap(st.ch) events always fit. Pushing cap+1
	// relied on the dispatcher having already taken one event out, which is
	// not guaranteed on a loaded CI runner (it failed there as "event 256 not
	// queued").
	for i := 0; i < cap(st.ch); i++ {
		if !st.enqueueWithTimeout(mgr, OutboundEvent{Kind: OutboundEventText, Text: "x"}, "", 0) {
			t.Fatalf("fill: event %d not queued", i)
		}
	}
	// The dispatcher takes one event and blocks on the gated sink, freeing
	// exactly one slot; refill it so the buffer is full again before the
	// timed enqueue is exercised.
	waitUntil(t, "dispatcher stuck on the gated sink", func() bool { return len(st.ch) == cap(st.ch)-1 })
	if !st.enqueueWithTimeout(mgr, OutboundEvent{Kind: OutboundEventText, Text: "refill"}, "", 0) {
		t.Fatal("refill: the slot the dispatcher freed must take one more event")
	}
	if got := len(st.ch); got != cap(st.ch) {
		t.Fatalf("buffer len=%d, want %d (full) before the timed enqueue", got, cap(st.ch))
	}

	start := time.Now()
	if st.enqueueWithTimeout(mgr, OutboundEvent{Kind: OutboundEventText, Text: "late"}, "", 50*time.Millisecond) {
		t.Fatal("a full buffer must reject the event after the timeout")
	}
	if elapsed := time.Since(start); elapsed < 50*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("timed enqueue returned after %s, want ~50ms", elapsed)
	}

	close(sink.release)
	st.close()
	if st.enqueueWithTimeout(mgr, OutboundEvent{Kind: OutboundEventText, Text: "after close"}, "", time.Second) {
		t.Fatal("a closed emitter must reject events immediately")
	}
}
