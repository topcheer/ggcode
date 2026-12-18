package tui2

import (
	"time"

	"github.com/gdamore/tcell/v2"
)

// frameThrottleScreen caps how often the terminal is actually repainted.
// opentui coalesces dirty notifications into a single channel token, but a
// mouse wheel can still deliver hundreds of scroll events per second; each
// one otherwise produces a full layout/draw/blit/Show cycle and saturates a
// core. Sleeping until the next frame keeps the event loop simple and
// guarantees the final state is flushed after scrolling stops.
type frameThrottleScreen struct {
	tcell.Screen
	interval time.Duration
	last     time.Time
}

func newFrameThrottleScreen(screen tcell.Screen, interval time.Duration) tcell.Screen {
	if screen == nil || interval <= 0 {
		return screen
	}
	return &frameThrottleScreen{Screen: screen, interval: interval}
}

func (s *frameThrottleScreen) Show() {
	if delay := s.interval - time.Since(s.last); delay > 0 {
		time.Sleep(delay)
	}
	s.last = time.Now()
	s.Screen.Show()
}
