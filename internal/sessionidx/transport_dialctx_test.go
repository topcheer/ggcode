package sessionidx

import (
	"context"
	"net"
	"time"
)

// dialContextFor adapts a Transport to net/http's DialContext so the
// standard HTTP client can talk over the leader transport without
// knowing its address scheme. It is platform-neutral and shared by the
// loopback pins (transport_test.go) and the unix pins
// (transport_unix_test.go, !windows), so it lives in its own untagged
// file that both can see on every platform.
func dialContextFor(tr Transport, timeout time.Duration) func(context.Context, string, string) (net.Conn, error) {
	return func(context.Context, string, string) (net.Conn, error) {
		return tr.Dial(timeout)
	}
}
