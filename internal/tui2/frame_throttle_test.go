package tui2

import (
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
)

func TestFrameThrottleScreenSpacesShowCalls(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()
	sim.SetSize(20, 5)

	screen := newFrameThrottleScreen(sim, 25*time.Millisecond)
	start := time.Now()
	screen.Show()
	screen.Show()
	if elapsed := time.Since(start); elapsed < 20*time.Millisecond {
		t.Fatalf("second Show ran after %s, want frame interval spacing", elapsed)
	}
}
