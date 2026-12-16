package screen

import (
	"context"
	"testing"
	"time"
)

func TestSettleSeesChangedFrameAfterAction(t *testing.T) {
	ring := NewFrameRing(8)
	postedAt := time.Now()
	// A changed frame from before the action and an unchanged frame after it.
	ring.Push(&Frame{T: postedAt.Add(-time.Second), Changed: true})
	ring.Push(&Frame{T: postedAt.Add(20 * time.Millisecond), Changed: false})

	done := make(chan SettleResult, 1)
	go func() {
		cmd := Command{Verb: "click", X: 412, Y: 88}
		done <- Settle(context.Background(), ring, postedAt, nil, time.Second, &cmd, nil)
	}()
	time.Sleep(30 * time.Millisecond)
	want := ring.Push(&Frame{T: postedAt.Add(80 * time.Millisecond), Changed: true, Seq: 0})
	res := <-done
	if res.Frame == nil || res.Frame.Seq != want.Seq {
		t.Fatalf("settle: got frame %+v want seq %d", res.Frame, want.Seq)
	}
	if res.NoChange || res.TimedOut || res.Waited <= 0 {
		t.Errorf("settle flags: got %+v", res)
	}
	if hint := res.Hint(Command{Verb: "click", X: 412, Y: 88}); hint != "" {
		t.Errorf("hint on change: got %q want empty", hint)
	}
}

func TestSettleNoChangeHint(t *testing.T) {
	ring := NewFrameRing(4)
	postedAt := time.Now()
	click := Command{Verb: "click", X: 412, Y: 88}
	res := Settle(context.Background(), ring, postedAt, nil, 50*time.Millisecond, &click, nil)
	if !res.TimedOut || !res.NoChange || res.Frame != nil {
		t.Fatalf("click no change: got %+v", res)
	}
	want := "No visible screen change after click 412 88. Verify the target position or try a different control."
	if got := res.Hint(click); got != want {
		t.Errorf("click hint: got %q want %q", got, want)
	}

	ret := Command{Verb: "press", Keys: []string{"return"}}
	res = Settle(context.Background(), ring, postedAt, nil, 40*time.Millisecond, &ret, nil)
	if !res.NoChange {
		t.Fatalf("press return no change: got %+v", res)
	}
	want = "No visible screen change after press return. Verify the target position or try a different control."
	if got := res.Hint(ret); got != want {
		t.Errorf("return hint: got %q want %q", got, want)
	}

	// movedSince (focus or window count changed) suppresses the hint.
	res = Settle(context.Background(), ring, postedAt, nil, 40*time.Millisecond, &click, func() bool { return true })
	if res.NoChange || res.TimedOut == false {
		t.Errorf("movedSince: got %+v want timeout without NoChange", res)
	}
	if got := res.Hint(click); got != "" {
		t.Errorf("moved hint: got %q want empty", got)
	}

	// Other commands never claim no-change.
	scroll := Command{Verb: "scroll", X: 10, Y: 10, DY: 120}
	res = Settle(context.Background(), ring, postedAt, nil, 30*time.Millisecond, &scroll, nil)
	if res.NoChange || !res.TimedOut {
		t.Errorf("scroll: got %+v want plain timeout", res)
	}
	if !NoChangeHintEligible(click) || !NoChangeHintEligible(Command{Verb: "double", X: 1, Y: 2}) {
		t.Error("click/double must be hint eligible")
	}
	if !NoChangeHintEligible(Command{Verb: "press", Keys: []string{"return"}}) {
		t.Error("press return must be hint eligible")
	}
	if NoChangeHintEligible(Command{Verb: "press", Keys: []string{"cmd+return"}}) {
		t.Error("press cmd+return must not be hint eligible")
	}
	if NoChangeHintEligible(Command{Verb: "type", Text: "x"}) || NoChangeHintEligible(Command{Verb: "move", X: 1, Y: 1}) {
		t.Error("type/move must not be hint eligible")
	}
}

func TestSettleClientClock(t *testing.T) {
	ring := NewFrameRing(4)
	postedAt := time.Now()
	clientT := postedAt.Add(5 * time.Second) // client clock ahead: its post time
	// Frame captured before the client posted its input: never counts.
	ring.Push(&Frame{T: postedAt.Add(100 * time.Millisecond), Captured: clientT.Add(-time.Second), Changed: true})
	click := Command{Verb: "click", X: 1, Y: 1}
	res := Settle(context.Background(), ring, postedAt, &clientT, 50*time.Millisecond, &click, nil)
	if res.Frame != nil || !res.NoChange {
		t.Fatalf("stale client frame: got %+v want timeout with NoChange", res)
	}
	// A frame captured after the client post counts even if kept earlier than ack.
	ring.Push(&Frame{T: postedAt.Add(10 * time.Millisecond), Captured: clientT.Add(time.Millisecond), Changed: true})
	res = Settle(context.Background(), ring, postedAt, &clientT, 50*time.Millisecond, &click, nil)
	if res.Frame == nil {
		t.Fatalf("fresh client frame: got %+v want frame", res)
	}
}

func TestSettleEdgeCases(t *testing.T) {
	ctx := context.Background()
	if res := Settle(ctx, nil, time.Now(), nil, time.Second, nil, nil); !res.TimedOut || res.Frame != nil {
		t.Errorf("nil ring: got %+v want timeout", res)
	}
	ring := NewFrameRing(4)
	if res := Settle(ctx, ring, time.Now(), nil, 0, nil, nil); !res.TimedOut {
		t.Errorf("zero timeout: got %+v want timeout", res)
	}
	// Cancelled context returns promptly.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	res := Settle(cctx, ring, time.Now(), nil, 5*time.Second, nil, nil)
	if res.Frame != nil || time.Since(start) > time.Second {
		t.Errorf("cancelled settle: got %+v after %v", res, time.Since(start))
	}
	// Wait honours the timeout closely enough.
	start = time.Now()
	res = Settle(ctx, ring, time.Now(), nil, 80*time.Millisecond, nil, nil)
	if waited := time.Since(start); waited < 70*time.Millisecond || waited > 600*time.Millisecond {
		t.Errorf("timeout wait: waited %v want ~80ms", waited)
	}
	if res.NoChange {
		t.Errorf("no command: got NoChange want false")
	}
}
