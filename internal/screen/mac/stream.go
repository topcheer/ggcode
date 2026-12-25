//go:build darwin && cgo

package mac

/*
#include <stdlib.h>
#include "bridge.h"
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"image"
	"sync"
	"time"
	"unsafe"

	"github.com/topcheer/ggcode/internal/screen"
)

// Continuous capture through a ScreenCaptureKit SCStream: the compositor
// pushes frames as the screen changes (bounded by the stream's frame
// interval), the bridge swizzles them to RGBA and ggGoStreamFrame stores the
// newest one. StreamGrabber turns that into the screen.Grabber the capture
// ring polls, so a frame that arrives right after a click is handed to the
// gate and the settle immediately instead of being polled for.

// streamFrame is one pushed frame, copied out of the ScreenCaptureKit buffer.
type streamFrame struct {
	rgba []byte
	w, h int
	t    time.Time // arrival time (wall clock, same clock as posted actions)
	seq  uint64
}

// streamState is the Go half of a running SCStream: the newest frame and the
// channel every waiter parks on (replaced on each frame).
type streamState struct {
	mu      sync.Mutex
	latest  streamFrame
	updated chan struct{}
	stopped bool

	id      uint32
	maxEdge int
	fps     float64
}

// C may only be handed a C-allocated pointer (cgo rejects Go pointers that
// lead to Go memory), so the stream's ctx is an opaque C address and the Go
// state is looked up by it.
var (
	streamMu      sync.Mutex
	streamMap     = map[uint32]*streamState{} // displayID -> state
	streamHandles = map[unsafe.Pointer]*streamState{}
)

//export ggGoStreamFrame
func ggGoStreamFrame(ctx unsafe.Pointer, rgba *C.uint8_t, w, h, stride C.int, _ C.double, seq C.longlong) {
	if ctx == nil || rgba == nil || w <= 0 || h <= 0 || stride < w*4 {
		return
	}
	streamMu.Lock()
	st := streamHandles[ctx]
	streamMu.Unlock()
	if st == nil {
		return
	}
	buf := make([]byte, int(stride)*int(h))
	copy(buf, unsafe.Slice((*byte)(unsafe.Pointer(rgba)), len(buf)))
	st.mu.Lock()
	st.latest = streamFrame{rgba: buf, w: int(w), h: int(h), t: time.Now(), seq: uint64(seq)}
	if st.updated != nil {
		close(st.updated)
	}
	st.updated = make(chan struct{})
	st.mu.Unlock()
}

// startStream starts the SCStream for displayID and returns its state. The
// caller must call stopStream.
func startStream(displayID uint32, maxEdge int, fps float64, showCursor bool) (*streamState, error) {
	streamMu.Lock()
	if st := streamMap[displayID]; st != nil {
		streamMu.Unlock()
		if st.maxEdge == maxEdge && st.fps == fps {
			return st, nil
		}
		stopStream(displayID)
		streamMu.Lock()
	}
	st := &streamState{id: displayID, maxEdge: maxEdge, fps: fps, updated: make(chan struct{})}
	handle := C.malloc(C.size_t(8))
	if handle == nil {
		streamMu.Unlock()
		return nil, errors.New("screen/mac: stream handle allocation failed")
	}
	streamMap[displayID] = st
	streamHandles[handle] = st
	streamMu.Unlock()

	var errStr *C.char
	rc := C.gg_stream_start(C.uint32_t(displayID), C.int(maxEdge), C.double(fps), boolToInt(showCursor),
		handle, &errStr)
	if rc != 0 {
		msg := "stream start failed"
		if errStr != nil {
			msg = C.GoString(errStr)
			C.gg_free_string(errStr)
		}
		streamMu.Lock()
		delete(streamMap, displayID)
		delete(streamHandles, handle)
		streamMu.Unlock()
		C.free(handle)
		return nil, fmt.Errorf("screen/mac: %s", msg)
	}
	return st, nil
}

func stopStream(displayID uint32) {
	streamMu.Lock()
	st := streamMap[displayID]
	delete(streamMap, displayID)
	var handle unsafe.Pointer
	for h, s := range streamHandles {
		if s == st {
			delete(streamHandles, h)
			handle = h
		}
	}
	streamMu.Unlock()
	C.gg_stream_stop(C.uint32_t(displayID))
	// The handle is freed only after the stream ended: a late callback with
	// this address would otherwise find whatever reused the memory.
	if handle != nil {
		C.free(handle)
	}
	if st != nil {
		st.mu.Lock()
		st.stopped = true
		if st.updated != nil {
			close(st.updated)
			st.updated = nil
		}
		st.mu.Unlock()
	}
}

func boolToInt(b bool) C.int {
	if b {
		return 1
	}
	return 0
}

// StreamsRunning reports how many ScreenCaptureKit streams this process
// holds (tests use it to prove a stopped ring released its stream).
func StreamsRunning() int {
	streamMu.Lock()
	defer streamMu.Unlock()
	return len(streamMap)
}

// StreamGrabber serves screen.Grabber from a running ScreenCaptureKit stream.
// Grab returns the next frame pushed after the previous Grab (or the newest
// one on the first call); when none arrives before ctx's deadline it returns
// screen.ErrNoFrame so the capture ring treats the screen as unchanged.
type StreamGrabber struct {
	// HideCursor excludes the pointer from the stream.
	HideCursor bool
	// FPS caps the stream's frame rate (0 = screen.DefaultFPS).
	FPS float64

	mu      sync.Mutex
	st      *streamState
	lastSeq uint64
	lastT   time.Time
	closed  bool
}

// Name implements screen.Grabber.
func (g *StreamGrabber) Name() string { return "mac-stream" }

// LastFrameTime reports when the stream delivered the frame returned by the
// last Grab; the capture ring stamps it on the frame so a change is judged
// by when the pixels arrived, not when the loop got to them.
func (g *StreamGrabber) LastFrameTime() time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.lastT
}

// Close stops the stream (screen.StreamGrabber). It never blocks on a Grab
// that is still starting the stream: the start is checked for Close when it
// finishes.
func (g *StreamGrabber) Close() {
	g.mu.Lock()
	g.closed = true
	st := g.st
	g.st = nil
	g.mu.Unlock()
	if st != nil {
		stopStream(st.id)
	}
}

// streamParams returns the stream the next Grab needs, starting it when
// there is none or the display, size or rate changed.
func (g *StreamGrabber) streamParams(d screen.DisplayGeometry, maxEdge int) (*streamState, error) {
	if !CapturePathSafe() {
		return nil, ErrCapturePathUnsafe
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil, errors.New("screen/mac: stream grabber closed")
	}
	fps := g.FPS
	if fps <= 0 {
		fps = screen.DefaultFPS
	}
	if g.st != nil && g.st.id == d.ID && g.st.maxEdge == maxEdge && g.st.fps == fps {
		st := g.st
		g.mu.Unlock()
		return st, nil
	}
	old := g.st
	g.st = nil
	g.mu.Unlock()
	if old != nil {
		stopStream(old.id)
	}
	st, err := startStream(d.ID, maxEdge, fps, !g.HideCursor)
	if err != nil {
		return nil, err
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		stopStream(d.ID)
		return nil, errors.New("screen/mac: stream grabber closed")
	}
	g.st = st
	g.lastSeq = 0
	g.mu.Unlock()
	return st, nil
}

// Grab implements screen.Grabber.
func (g *StreamGrabber) Grab(ctx context.Context, d screen.DisplayGeometry, maxEdge int) (image.Image, error) {
	st, err := g.streamParams(d, maxEdge)
	if err != nil {
		return nil, err
	}
	g.mu.Lock()
	last := g.lastSeq
	g.mu.Unlock()

	for {
		if err := ctx.Err(); err != nil {
			return nil, noFrameOrErr(ctx, err)
		}
		st.mu.Lock()
		fr := st.latest
		updated := st.updated
		stopped := st.stopped
		st.mu.Unlock()
		if stopped {
			return nil, errors.New("screen/mac: capture stream stopped")
		}
		if fr.seq > last && fr.seq > 0 {
			g.mu.Lock()
			g.lastSeq = fr.seq
			g.lastT = fr.t
			g.mu.Unlock()
			return &image.NRGBA{
				Pix:    fr.rgba,
				Stride: fr.w * 4,
				Rect:   image.Rect(0, 0, fr.w, fr.h),
			}, nil
		}
		if updated == nil {
			return nil, screen.ErrNoFrame
		}
		select {
		case <-ctx.Done():
			return nil, noFrameOrErr(ctx, ctx.Err())
		case <-updated:
		}
	}
}

// noFrameOrErr maps a context deadline to screen.ErrNoFrame (the stream saw
// no change in time, which is not an error) and keeps real cancellations.
func noFrameOrErr(ctx context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return screen.ErrNoFrame
	}
	return err
}
