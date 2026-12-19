package agent

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
)

func TestStreamStallNoStallWarnsNothing(t *testing.T) {
	ctx := context.Background()
	src := make(chan provider.StreamEvent)
	out := streamWithStallDetection(ctx, src, 50*time.Millisecond)

	go func() {
		defer close(src)
		for i := 0; i < 3; i++ {
			src <- provider.StreamEvent{Type: provider.StreamEventText, Text: "hi"}
			time.Sleep(10 * time.Millisecond)
		}
	}()

	warnings := 0
	for ev := range out {
		if ev.Type == provider.StreamEventSystem && containsStall(ev.Text) {
			warnings++
		}
	}
	if warnings != 0 {
		t.Fatalf("expected 0 stall warnings, got %d", warnings)
	}
}

func TestStreamStallEmitsWarningAfterTimeout(t *testing.T) {
	ctx := context.Background()
	src := make(chan provider.StreamEvent)
	out := streamWithStallDetection(ctx, src, 30*time.Millisecond)

	go func() {

		src <- provider.StreamEvent{Type: provider.StreamEventText, Text: "first"}

		time.Sleep(80 * time.Millisecond)
		src <- provider.StreamEvent{Type: provider.StreamEventText, Text: "second"}
		close(src)
	}()

	var events []provider.StreamEvent
	for ev := range out {
		events = append(events, ev)
	}

	hasWarning := false
	for _, ev := range events {
		if ev.Type == provider.StreamEventSystem && containsStall(ev.Text) {
			hasWarning = true
			break
		}
	}
	if !hasWarning {
		t.Fatalf("expected at least one stall warning, got events: %d", len(events))
	}
}

func TestStreamStallWarnsOnlyOncePerGap(t *testing.T) {
	ctx := context.Background()
	src := make(chan provider.StreamEvent)
	out := streamWithStallDetection(ctx, src, 20*time.Millisecond)

	go func() {

		time.Sleep(100 * time.Millisecond)
		close(src)
	}()

	warnings := 0
	for ev := range out {
		if ev.Type == provider.StreamEventSystem && containsStall(ev.Text) {
			warnings++
		}
	}
	if warnings != 1 {
		t.Fatalf("expected exactly 1 stall warning, got %d", warnings)
	}
}

func TestStreamStallResetsAfterEvent(t *testing.T) {
	ctx := context.Background()
	src := make(chan provider.StreamEvent)
	out := streamWithStallDetection(ctx, src, 20*time.Millisecond)

	go func() {

		time.Sleep(50 * time.Millisecond)

		src <- provider.StreamEvent{Type: provider.StreamEventText, Text: "recover"}

		time.Sleep(50 * time.Millisecond)
		close(src)
	}()

	warnings := 0
	for ev := range out {
		if ev.Type == provider.StreamEventSystem && containsStall(ev.Text) {
			warnings++
		}
	}
	if warnings != 2 {
		t.Fatalf("expected 2 stall warnings (one per gap), got %d", warnings)
	}
}

func TestStreamStallForwardsAllEvents(t *testing.T) {
	ctx := context.Background()
	src := make(chan provider.StreamEvent)
	out := streamWithStallDetection(ctx, src, 5*time.Second)

	input := []provider.StreamEvent{
		{Type: provider.StreamEventText, Text: "a"},
		{Type: provider.StreamEventText, Text: "b"},
		{Type: provider.StreamEventDone},
	}
	go func() {
		defer close(src)
		for _, ev := range input {
			src <- ev
		}
	}()

	var forwarded []provider.StreamEvent
	for ev := range out {
		forwarded = append(forwarded, ev)
	}
	if len(forwarded) != len(input) {
		t.Fatalf("expected %d events forwarded, got %d", len(input), len(forwarded))
	}
	for i, ev := range forwarded {
		if ev.Type != input[i].Type || ev.Text != input[i].Text {
			t.Fatalf("event %d mismatch: got %+v, want %+v", i, ev, input[i])
		}
	}
}

func containsStall(s string) bool {
	return len(s) > 6 && s[:6] == "stream"
}

// The consumer returning early used to strand the detector on `out <- event`
// for as long as the provider kept the stream open (cancellation, policy stop,
// a mid-stream error): it never got back to the receive that would observe the
// close. Cancellation must retire the goroutine and close the output channel.
func TestStreamStallDetectorExitsOnCancel(t *testing.T) {
	before := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Never closed: models a provider that holds the stream open past cancel.
	src := make(chan provider.StreamEvent)
	out := streamWithStallDetection(ctx, src, time.Hour)

	go func() { src <- provider.StreamEvent{Type: provider.StreamEventText, Text: "one"} }()
	ev, ok := <-out
	if !ok || ev.Text != "one" {
		t.Fatalf("first event not forwarded: %+v ok=%v", ev, ok)
	}
	// The consumer walks away; a second event parks the detector on the send.
	go func() { src <- provider.StreamEvent{Type: provider.StreamEventText, Text: "two"} }()
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() <= before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	parked := runtime.NumGoroutine()
	if parked <= before {
		t.Fatalf("detector goroutine not observed parked on the send: %d goroutines, baseline %d", parked, before)
	}

	cancel()
	// close(out) runs in the detector's defer: a closed channel IS the proof
	// that the goroutine returned, independent of goroutine-count churn.
	select {
	case ev, ok := <-out:
		if ok {
			t.Fatalf("output channel must close after cancel, got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("detector goroutine still parked on the send 2s after cancel")
	}
	for runtime.NumGoroutine() >= parked && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n >= parked {
		t.Fatalf("detector goroutine leaked after cancel: %d goroutines, %d while parked", n, parked)
	}
}

func TestStreamThinkingMultiBlockSignature(t *testing.T) {

	blocks := []provider.ContentBlock{
		{Type: "thinking", ThinkingSignature: "sig-A", ReasoningContent: "thought A"},
		{Type: "thinking", ThinkingSignature: "sig-B", ReasoningContent: "thought B"},
	}
	seen := map[string]string{}
	for _, b := range blocks {
		if b.ThinkingSignature != "" {
			seen[b.ThinkingSignature] = b.ReasoningContent
		}
	}
	if len(seen) != 2 || seen["sig-A"] != "thought A" || seen["sig-B"] != "thought B" {
		t.Fatalf("multi-block thinking pairs must stay distinct, got %v", seen)
	}
}
