//go:build darwin

package tool

import (
	"context"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/screen/mac"
)

func TestWaitDesktopReactedReturnsEarly(t *testing.T) {
	if !mac.Permissions().ScreenCapture {
		t.Skip("Screen Recording permission not granted")
	}
	if !nativeFrameProbeAvailable() {
		t.Fatal("nativeFrameProbeAvailable: got false with permission granted")
	}
	// A frame that differs from any live screen: the change is "detected" on
	// the first poll and the settle finishes once two live frames match.
	before := make([]byte, desktopStableGridW*desktopStableGridH)
	start := time.Now()
	waitDesktopReacted(context.Background(), before, 3*time.Second)
	elapsed := time.Since(start)
	if elapsed > 1500*time.Millisecond {
		t.Errorf("reacted settle took %v, want it to finish well before the 3s ceiling", elapsed)
	}
	t.Logf("reacted settle returned after %v", elapsed)
}

func TestWaitDesktopReactedNoChangeWaitsTheBudget(t *testing.T) {
	if !mac.Permissions().ScreenCapture {
		t.Skip("Screen Recording permission not granted")
	}
	live, ok := nativeFrameSignature(context.Background())
	if !ok {
		t.Fatal("nativeFrameSignature: ok=false")
	}
	budget := 350 * time.Millisecond
	start := time.Now()
	waitDesktopReacted(context.Background(), live, budget)
	elapsed := time.Since(start)
	if elapsed < budget-10*time.Millisecond {
		t.Errorf("unchanged settle returned after %v, before the %v budget", elapsed, budget)
	}
	// A real change during the wait may legitimately end it after the grace.
	if elapsed > budget+desktopReactSettleGrace+300*time.Millisecond {
		t.Errorf("unchanged settle took %v, want at most budget+grace", elapsed)
	}
	t.Logf("unchanged settle returned after %v (budget %v)", elapsed, budget)
}

func TestSettleDesktopBeforeFramePath(t *testing.T) {
	if !mac.Permissions().ScreenCapture {
		t.Skip("Screen Recording permission not granted")
	}
	p := desktopParams{Action: "click", SettleMs: 300}
	// Without a pre-action frame the legacy fixed wait runs.
	start := time.Now()
	out := settleDesktop(context.Background(), p, nil)
	waited := out.Waited
	if waited < 290*time.Millisecond || time.Since(start) > 900*time.Millisecond {
		t.Errorf("settleDesktop without before: waited %v (wall %v), want ~300ms", waited, time.Since(start))
	}
	// With a pre-action frame the settle can return as soon as the screen
	// changed and re-settled; a mismatching frame forces the early path.
	before := make([]byte, desktopStableGridW*desktopStableGridH)
	start = time.Now()
	out = settleDesktop(context.Background(), p, before)
	waited = out.Waited
	if !out.Tracked || !out.Changed {
		t.Errorf("change-driven settle: tracked=%v changed=%v, want a tracked change with the mismatching frame", out.Tracked, out.Changed)
	}
	if waited > 1500*time.Millisecond {
		t.Errorf("settleDesktop with before: waited %v, want the change-driven early return", waited)
	}
	t.Logf("change-driven settle: waited %v (wall %v)", waited, time.Since(start))
}
