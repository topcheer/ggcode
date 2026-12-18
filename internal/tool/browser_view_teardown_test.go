package tool

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/page"
)

// Regression: runBinding used to close the frame queue before canceling the
// chromedp listener. The listener (chromedp's read goroutine, which has no
// recover) could still run once more after that and panic with "send on
// closed channel". The queue is never closed now: the listener drops on
// ctx.Done() and the pump leaves on ctx.Done(), in that order (cancel, then
// wait for the pump), so the race window is gone.

func TestBrowserViewQueueTeardownRace(t *testing.T) {
	for i := 0; i < 300; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		q := newScreencastQueue(ctx)
		var acked, delivered int32
		done := make(chan struct{})
		go func() {
			defer close(done)
			q.run(
				func(context.Context, *page.EventScreencastFrame) { atomic.AddInt32(&acked, 1) },
				func([]byte) { atomic.AddInt32(&delivered, 1) },
			)
		}()
		stop := make(chan struct{})
		for w := 0; w < 4; w++ {
			go func() {
				for {
					select {
					case <-stop:
						return
					default:
						q.push(&page.EventScreencastFrame{Data: []byte("x")})
					}
				}
			}()
		}
		// Let the pump drain a few frames, then tear down in runBinding's
		// order: cancel (listener stops), then wait for the pump.
		time.Sleep(200 * time.Microsecond)
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("iteration %d: pump did not leave after cancel", i)
		}
		close(stop)
		// A late listener callback (runListeners checks Done, then calls fn)
		// must be harmless.
		q.push(&page.EventScreencastFrame{Data: []byte("late")})
		cancel()
		if atomic.LoadInt32(&acked) < atomic.LoadInt32(&delivered) {
			t.Fatalf("iteration %d: delivered=%d acked=%d", i, delivered, acked)
		}
	}
}

func TestBrowserViewQueuePushAfterCancelDropsInsteadOfBlocking(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	q := newScreencastQueue(ctx)
	for i := 0; i < cap(q.frames); i++ {
		q.push(&page.EventScreencastFrame{})
	}
	cancel() // binding torn down while the queue is full
	done := make(chan struct{})
	go func() {
		q.push(&page.EventScreencastFrame{})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("push blocked on a full queue after the binding was canceled")
	}
	if got := len(q.frames); got != cap(q.frames) {
		t.Errorf("push after cancel must drop, queue len=%d", got)
	}
	q.push("not a screencast frame") // non-frame events are ignored
}

func TestBrowserViewQueueDeliversThenLeavesOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := newScreencastQueue(ctx)
	var acked, delivered int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		q.run(
			func(context.Context, *page.EventScreencastFrame) { atomic.AddInt32(&acked, 1) },
			func(jpeg []byte) {
				if string(jpeg) == "frame" {
					atomic.AddInt32(&delivered, 1)
				}
			},
		)
	}()
	q.push(&page.EventScreencastFrame{Data: []byte("frame")})
	deadline := time.Now().Add(2 * time.Second)
	for atomic.LoadInt32(&delivered) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if atomic.LoadInt32(&delivered) != 1 || atomic.LoadInt32(&acked) != 1 {
		t.Fatalf("delivered=%d acked=%d, want 1/1", delivered, acked)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("pump did not leave on ctx.Done()")
	}
}
