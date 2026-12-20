//go:build darwin && cgo

package mac

import (
	"errors"
	"image"
	"image/jpeg"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/screen"
)

func axOpts() AXOptions {
	return AXOptions{MaxDepth: 8, MaxNodes: 300, ChildCap: 40, Budget: 1500 * time.Millisecond}
}

// TestAXSnapshotKeepsElementsAddressable walks the frontmost app with a
// snapshot: the reported elements carry their actions, a used-after-close
// snapshot refuses to act instead of touching a stale element.
func TestAXSnapshotKeepsElementsAddressable(t *testing.T) {
	if !Permissions().Accessibility {
		t.Skip("Accessibility permission not granted")
	}
	s, err := AXTreeSnapshot(0, axOpts())
	if err != nil {
		t.Fatalf("AXTreeSnapshot: %v", err)
	}
	defer s.Close()
	t.Logf("app=%q pid=%d window=%q elements=%d", s.Result.App, s.Result.PID, s.Result.Window, len(s.Result.Elements))
	if s.PID() <= 0 || len(s.Result.Elements) == 0 {
		t.Fatalf("snapshot: pid=%d elements=%d", s.PID(), len(s.Result.Elements))
	}
	withActions := 0
	for _, el := range s.Result.Elements {
		if len(el.Actions) > 0 {
			withActions++
		}
	}
	t.Logf("elements with actions: %d", withActions)
	if withActions == 0 {
		t.Error("no element reports an accessibility action; background actions would have nothing to press")
	}
	// Index bounds: an index past the end is refused before any IPC.
	if err := s.Press(len(s.Result.Elements)); err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Errorf("out-of-range press: %v", err)
	}
	if idx := s.FocusedIndex(); idx >= len(s.Result.Elements) {
		t.Errorf("focused index %d beyond %d elements", idx, len(s.Result.Elements))
	}
	// A read-only value read of the first element must not panic whatever it
	// returns (most roles have no value: that is an error, not a crash).
	_, _ = s.Value(0)
	s.Close()
	if err := s.Press(0); !errors.Is(err, ErrAXNoSnapshot) {
		t.Errorf("press after Close: %v want ErrAXNoSnapshot", err)
	}
}

// TestAXSnapshotWalksBackgroundApp walks a process that is not frontmost
// (Finder) by pid: the tree comes back with its own identity, nothing is
// activated.
func TestAXSnapshotWalksBackgroundApp(t *testing.T) {
	if !Permissions().Accessibility {
		t.Skip("Accessibility permission not granted")
	}
	pid := FindPID("Finder")
	if pid <= 0 {
		pid = FindPID("com.apple.finder")
	}
	if pid <= 0 {
		t.Skip("Finder is not running")
	}
	s, err := AXTreeSnapshot(pid, axOpts())
	if err != nil {
		t.Fatalf("AXTreeSnapshot(pid %d): %v", pid, err)
	}
	defer s.Close()
	if s.PID() != pid || s.Result.PID != pid {
		t.Errorf("snapshot pid: got %d/%d want %d", s.PID(), s.Result.PID, pid)
	}
	if len(s.Result.Elements) == 0 {
		t.Errorf("background app %q: no elements", s.Result.App)
	}
	t.Logf("background app=%q elements=%d truncated=%v(%s)", s.Result.App, len(s.Result.Elements), s.Result.Truncated, s.Result.TruncatedReason)
}

func TestFindPID(t *testing.T) {
	if !Permissions().Accessibility {
		t.Skip("Accessibility permission not granted")
	}
	if got := FindPID(""); got != 0 {
		t.Errorf("empty query: got %d want 0", got)
	}
	if got := FindPID("com.apple.finder"); got <= 0 {
		t.Errorf("bundle id lookup: got %d want a pid", got)
	}
	if got := FindPID("no-such-app-xyz-1234"); got != 0 {
		t.Errorf("unknown app: got %d want 0", got)
	}
}

// TestGrabWindowCapturesFrontmostWindow grabs the frontmost app's focused
// window through ScreenCaptureKit's window filter (no raise, no focus change)
// and checks the pixels encode.
func TestGrabWindowCapturesFrontmostWindow(t *testing.T) {
	if !Permissions().ScreenCapture || !Permissions().Accessibility {
		t.Skip("Screen Recording or Accessibility permission not granted")
	}
	s, err := AXTreeSnapshot(0, axOpts())
	if err != nil {
		t.Fatalf("AXTreeSnapshot: %v", err)
	}
	defer s.Close()
	var frame screen.Rect
	for _, el := range s.Result.Elements {
		if el.Role == "AXWindow" && el.W > 50 && el.H > 50 {
			frame = screen.Rect{X: int(el.X), Y: int(el.Y), W: int(el.W), H: int(el.H)}
			break
		}
	}
	if frame.IsEmpty() {
		t.Skip("the frontmost app has no window to grab")
	}
	pix, w, h, stride, used, err := GrabWindow(s.PID(), s.Result.Window, frame, 640)
	if err != nil {
		t.Fatalf("GrabWindow: %v", err)
	}
	if used.W <= 0 || used.H <= 0 {
		t.Errorf("GrabWindow did not report the frame it used: %+v", used)
	}
	if w <= 0 || h <= 0 || stride != w*4 || len(pix) != stride*h {
		t.Fatalf("GrabWindow: %dx%d stride %d len %d", w, h, stride, len(pix))
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	copy(img.Pix, pix)
	if frame.W > 0 && w > frame.W*2 {
		t.Errorf("grab %d px wide for a %d pt window: not bounded by the backing scale", w, frame.W)
	}
	t.Logf("window grab: %dx%d px for a %dx%d pt window", w, h, frame.W, frame.H)
	// GGCODE_AX_DUMP=<file> writes the grab as JPEG for a visual check (the
	// picture holds the user's window content: delete it after looking).
	if path := os.Getenv("GGCODE_AX_DUMP"); path != "" {
		f, _ := os.Create(path)
		if f != nil {
			_ = jpeg.Encode(f, img, &jpeg.Options{Quality: 80})
			_ = f.Close()
		}
	}
}
