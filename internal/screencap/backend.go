package screencap

import (
	"context"
	"errors"
	"runtime/debug"
	"time"
)

// Backend is what the helper process serves: the platform's capture calls.
// Every method runs inside the helper, never in the seat.
type Backend interface {
	// Ping reports the helper's permissions and build.
	Ping() *Response
	// Grab returns one display frame as RGBA8 (alpha 255), top-down, with
	// Stride bytes per row.
	Grab(ctx context.Context, req *Request) (pix []byte, w, h, stride int, err error)
	// GrabWindow returns one window of a process plus the frame (points)
	// the capture used.
	GrabWindow(req *Request) (pix []byte, w, h, stride int, used [4]int, err error)
}

// buildVersion names the helper's build for ping.
func buildVersion() string {
	v := "?"
	if bi, ok := debug.ReadBuildInfo(); ok {
		if bi.Main.Version != "" {
			v = bi.Main.Version
		} else if len(bi.Settings) > 0 {
			v = "dev"
		}
	}
	return v
}

// defaultTimeout bounds a request that names none.
const defaultTimeout = 5 * time.Second

// requestTimeout turns TimeoutMs into a context deadline (defaultTimeout).
func requestTimeout(ctx context.Context, ms int) (context.Context, context.CancelFunc) {
	if ms <= 0 {
		return context.WithTimeout(ctx, defaultTimeout)
	}
	return context.WithTimeout(ctx, time.Duration(ms)*time.Millisecond)
}

// errResponse is the response for a failed call.
func errResponse(err error) *Response {
	return &Response{Err: err.Error()}
}

// isUnsupported reports whether err is the stub build's answer.
func isUnsupported(err error) bool { return errors.Is(err, ErrUnsupported) }
