package screen

// Frame ring, ported from freefall (MIT): src/freefall/capture/ring.py.

import (
	"context"
	"sync"
	"time"
)

// DefaultRingSize is how many recent frames the ring keeps.
const DefaultRingSize = 8

// FrameRing is a thread-safe ring buffer of timestamped frames with
// asynchronous waiting. Capture can run on its own goroutine while a planner
// or a settle waits for a matching frame. Frames are stored and returned by
// value copies, so readers never race the capture loop updating VerifiedT.
type FrameRing struct {
	mu          sync.Mutex
	frames      []Frame
	size        int
	seq         uint64
	changes     int
	lastChanged time.Time
	wake        chan struct{}
}

// NewFrameRing returns a ring keeping the newest size frames (default 8).
func NewFrameRing(size int) *FrameRing {
	if size <= 0 {
		size = DefaultRingSize
	}
	return &FrameRing{size: size, wake: make(chan struct{})}
}

// Push appends a copy of f, assigns it the next sequence number, wakes
// waiters and counts it when it is marked changed.
func (r *FrameRing) Push(f *Frame) *Frame {
	if f == nil {
		return nil
	}
	r.mu.Lock()
	r.seq++
	cp := *f
	cp.Seq = r.seq
	r.frames = append(r.frames, cp)
	if len(r.frames) > r.size {
		r.frames = append([]Frame(nil), r.frames[len(r.frames)-r.size:]...)
	}
	if cp.Changed {
		r.lastChanged = cp.T
		r.changes++
	}
	r.broadcastLocked()
	r.mu.Unlock()
	out := cp
	return &out
}

func (r *FrameRing) broadcastLocked() {
	close(r.wake)
	r.wake = make(chan struct{})
}

// Notify wakes readers after a kept frame changed in place (its metadata
// arrived after the pixels): a predicate may match it now without a new push.
func (r *FrameRing) Notify() {
	r.mu.Lock()
	r.broadcastLocked()
	r.mu.Unlock()
}

// Verify stamps the newest kept frame as still matching the screen at t.
func (r *FrameRing) Verify(t time.Time) {
	r.mu.Lock()
	if n := len(r.frames); n > 0 {
		r.frames[n-1].VerifiedT = t
	}
	r.mu.Unlock()
}

// Latest returns up to n newest frames, oldest first.
func (r *FrameRing) Latest(n int) []*Frame {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n <= 0 || len(r.frames) == 0 {
		return nil
	}
	start := len(r.frames) - n
	if start < 0 {
		start = 0
	}
	out := make([]*Frame, 0, len(r.frames)-start)
	for i := start; i < len(r.frames); i++ {
		cp := r.frames[i]
		out = append(out, &cp)
	}
	return out
}

// Newest returns a copy of the newest frame, or nil.
func (r *FrameRing) Newest() *Frame {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.frames) == 0 {
		return nil
	}
	cp := r.frames[len(r.frames)-1]
	return &cp
}

// Seq returns the last assigned sequence number.
func (r *FrameRing) Seq() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seq
}

// Changes counts kept frames marked changed. Unlike a timestamp it never
// ties with a clock reading taken just before (coarse clocks on Windows).
func (r *FrameRing) Changes() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.changes
}

// LastChangedT returns the keep time of the newest changed frame.
func (r *FrameRing) LastChangedT() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastChanged
}

// ChangedAfter returns the first kept frame marked changed with T after t.
func (r *FrameRing) ChangedAfter(t time.Time) *Frame {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.frames {
		if r.frames[i].Changed && r.frames[i].T.After(t) {
			cp := r.frames[i]
			return &cp
		}
	}
	return nil
}

// WaitFor waits until pred matches a frame in the ring, or timeout/ctx
// elapses. It returns a copy of the first matching frame, or nil.
func (r *FrameRing) WaitFor(ctx context.Context, pred func(*Frame) bool, timeout time.Duration) *Frame {
	if r == nil || pred == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	deadline := time.Now().Add(timeout)
	for {
		r.mu.Lock()
		for i := range r.frames {
			if pred(&r.frames[i]) {
				cp := r.frames[i]
				r.mu.Unlock()
				return &cp
			}
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			r.mu.Unlock()
			return nil
		}
		wake := r.wake
		r.mu.Unlock()
		timer := time.NewTimer(remaining)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		case <-wake:
			timer.Stop()
		}
	}
}

// WaitChangeAfter waits for the first changed frame showing the screen after
// an action (see ShowsAfter).
func (r *FrameRing) WaitChangeAfter(ctx context.Context, t time.Time, clientT *time.Time, timeout time.Duration) *Frame {
	return r.WaitFor(ctx, func(f *Frame) bool { return f.Changed && ShowsAfter(f, t, clientT) }, timeout)
}

// ShowsAfter reports whether f shows the screen after an action. t is the
// session time when the action was posted. With clientT (when a remote client
// posted the input on its own clock) a frame carrying Captured is judged by
// that instead: such a frame can arrive before the acknowledgement, and one
// captured before the input never counts, however late it arrives.
func ShowsAfter(f *Frame, t time.Time, clientT *time.Time) bool {
	if f == nil {
		return false
	}
	if clientT != nil && !f.Captured.IsZero() {
		return f.Captured.After(*clientT)
	}
	return f.T.After(t)
}
