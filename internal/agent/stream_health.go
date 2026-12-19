package agent

import (
	"context"
	"fmt"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/safego"
)

const streamStallThreshold = 30 * time.Second

// streamWithStallDetection forwards stream to the returned channel, emitting a
// system notice when no event arrives for stallThreshold. The goroutine exits
// on ctx.Done as well as on the source closing: the consumer in stream_chat
// returns early on cancellation or a policy stop, and a detector blocked on
// `out <- event` would otherwise never observe the source closing.
func streamWithStallDetection(ctx context.Context, stream <-chan provider.StreamEvent, stallThreshold time.Duration) <-chan provider.StreamEvent {
	out := make(chan provider.StreamEvent)
	safego.Go("stream.stall_detection", func() {
		defer close(out)
		timer := time.NewTimer(stallThreshold)
		defer timer.Stop()
		warned := false
		for {
			select {
			case <-ctx.Done():
				return
			case event, ok := <-stream:
				if !ok {
					return
				}
				warned = false

				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				select {
				case out <- event:
				case <-ctx.Done():
					return
				}
				timer.Reset(stallThreshold)
			case <-timer.C:
				if !warned {
					warned = true
					select {
					case out <- provider.StreamEvent{
						Type: provider.StreamEventSystem,
						Text: fmt.Sprintf("stream stall: no data for %s, connection may be degraded", stallThreshold),
					}:
					case <-ctx.Done():
						return
					}
				}
				timer.Reset(stallThreshold)
			}
		}
	})
	return out
}
