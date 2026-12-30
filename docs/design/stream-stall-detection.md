# Stream stall detection

Code: `internal/agent/stream_health.go`; wrapped around every provider stream in
`internal/agent/stream_chat.go` (`streamWithStallDetection(streamCtx, rawStream, streamStallThreshold)`).

`streamStallThreshold = 30s`. The wrapper goroutine forwards events from the provider channel
to a new channel and resets a timer on every event. When no event arrives for 30 s it emits
one advisory per gap:

```
stream stall: no data for 30s, connection may be degraded
```

as a `provider.StreamEventSystem` event (text as shown, threshold formatted with `%s`). The
flag resets as soon as a real event arrives, so a long stall produces one notice per 30 s
window. The stream is never cancelled; the user keeps Ctrl+C, and the wrapper exits on
`ctx.Done()` or when the source closes. Delivery is back-pressure-safe: the timer branch
blocks on `out <- event` like the forward branch, so a slow consumer suppresses the warning
rather than racing the stream.

Every frontend renders `StreamEventSystem` text as a system notice; the TUI does so in
`internal/tui2/shell.go`, the tunnel/daemon relays in `cmd/ggcode/tui2_tunnel_status.go` and
`cmd/ggcode/daemon_tunnel.go` forward the same event type.

Tests: `internal/agent/stream_health_test.go`.
