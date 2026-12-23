package sessionidx

import (
	"context"
	"net"
	"time"
)

// dialContextFor adapts a Transport to net/http's DialContext so the
// standard HTTP client can talk over the leader transport without
// knowing its address scheme. It is platform-neutral and shared by the
// loopback-election pins, so it lives outside transport_test.go (which is
// !windows because of its unix-socket cases) to keep those pins compiling
// on Windows.
func dialContextFor(tr Transport, timeout time.Duration) func(context.Context, string, string) (net.Conn, error) {
	return func(context.Context, string, string) (net.Conn, error) {
		return tr.Dial(timeout)
	}
}
