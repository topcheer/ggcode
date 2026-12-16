package screen

import (
	"context"
	"time"
)

// InputBackend posts planned events to the OS. Platform packages implement it
// (internal/screen/mac on macOS); a fake serves tests.
type InputBackend interface {
	Name() string
	Post(e Event) error
}

// PostAll posts events in order, stopping at the first error. Sleep events
// wait with context cancellation. On error the caller is responsible for
// letting go of held state (ReleaseAll) before returning.
func PostAll(ctx context.Context, backend InputBackend, evs []Event) error {
	if ctx == nil {
		ctx = context.Background()
	}
	for _, e := range evs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if e.Kind == EventSleep {
			if e.MS <= 0 {
				continue
			}
			timer := time.NewTimer(time.Duration(e.MS) * time.Millisecond)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			}
			continue
		}
		if err := backend.Post(e); err != nil {
			return err
		}
	}
	return nil
}
