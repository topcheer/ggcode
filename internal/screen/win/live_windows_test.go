//go:build windows

package win

import (
	"context"
	"image/color"
	"testing"

	"github.com/topcheer/ggcode/internal/screen"
)

// These tests need an interactive desktop (WinSta0): a service session has
// no monitor to grab and SendInput lands nowhere. They skip otherwise.

func requireInteractive(t *testing.T) {
	t.Helper()
	if !Interactive() {
		t.Skip("not an interactive session: no desktop to capture")
	}
}

func TestDisplaysMatchVirtualScreen(t *testing.T) {
	requireInteractive(t)
	d, err := MainDisplay()
	if err != nil {
		t.Fatalf("MainDisplay: %v", err)
	}
	if d.WidthPt <= 0 || d.HeightPt <= 0 || d.Scale != 1 {
		t.Fatalf("unexpected main display geometry %+v", d)
	}
	x, y, w, h := VirtualScreen()
	if int(d.X) < x || int(d.Y) < y || int(d.WidthPt) > w || int(d.HeightPt) > h {
		t.Fatalf("main display %+v outside virtual screen (%d,%d %dx%d)", d, x, y, w, h)
	}
}

func TestGrabPrimaryDisplay(t *testing.T) {
	requireInteractive(t)
	d, err := MainDisplay()
	if err != nil {
		t.Fatalf("MainDisplay: %v", err)
	}
	img, err := (&Grabber{}).Grab(context.Background(), d, 0)
	if err != nil {
		t.Fatalf("Grab: %v", err)
	}
	b := img.Bounds()
	if b.Dx() != int(d.WidthPt) || b.Dy() != int(d.HeightPt) {
		t.Fatalf("grabbed %dx%d, display is %dx%d", b.Dx(), b.Dy(), int(d.WidthPt), int(d.HeightPt))
	}
	// A desktop always has more than one colour on it; an all-black grab
	// means the BitBlt read a blank or locked screen.
	distinct := map[color.Color]bool{}
	for y := b.Min.Y; y < b.Max.Y; y += 7 {
		for x := b.Min.X; x < b.Max.X; x += 7 {
			distinct[img.At(x, y)] = true
			if len(distinct) > 8 {
				return
			}
		}
	}
	t.Fatalf("grab produced only %d distinct colours (blank desktop?)", len(distinct))
}

func TestGrabDownscalesToMaxEdge(t *testing.T) {
	requireInteractive(t)
	d, err := MainDisplay()
	if err != nil {
		t.Fatalf("MainDisplay: %v", err)
	}
	img, err := (&Grabber{}).Grab(context.Background(), d, 64)
	if err != nil {
		t.Fatalf("Grab: %v", err)
	}
	b := img.Bounds()
	if long := max(b.Dx(), b.Dy()); long != 64 {
		t.Fatalf("long edge = %d, want 64 (%dx%d)", long, b.Dx(), b.Dy())
	}
}

func TestInputMovesCursor(t *testing.T) {
	requireInteractive(t)
	ox, oy, err := CursorPosition()
	if err != nil {
		t.Fatalf("CursorPosition: %v", err)
	}
	t.Cleanup(func() { _, _, _ = procSetCursorPos.Call(uintptr(uint32(int32(ox))), uintptr(uint32(int32(oy)))) })
	in := NewInput()
	if err := in.Post(screen.Event{Kind: screen.EventMouseMove, HasPos: true, X: 100, Y: 80}); err != nil {
		t.Fatalf("Post mouse_move: %v", err)
	}
	x, y, err := CursorPosition()
	if err != nil {
		t.Fatalf("CursorPosition: %v", err)
	}
	if x != 100 || y != 80 {
		t.Fatalf("cursor at (%v,%v), want (100,80)", x, y)
	}
}

func TestInputRejectsUnknownKey(t *testing.T) {
	err := NewInput().Post(screen.Event{Kind: screen.EventKeyDown, Key: "nostripkey"})
	if err == nil {
		t.Fatal("unknown key should be an error")
	}
}
