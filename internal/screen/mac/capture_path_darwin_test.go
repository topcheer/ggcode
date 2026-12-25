//go:build darwin && cgo

package mac

import (
	"context"
	"errors"
	"regexp"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/screen"
)

// resetCapturePathSafe clears the once-per-process memo and swaps the disk
// lookup, restoring both when the test ends.
func resetCapturePathSafe(t *testing.T, boot, exec string, bootOK, execOK bool) {
	t.Helper()
	old := volumeIDFn
	volumeIDFn = func(path string) (string, bool) {
		if path == "/" {
			return boot, bootOK
		}
		return exec, execOK
	}
	capturePathOnce, capturePathSafe = sync.Once{}, false
	t.Cleanup(func() {
		volumeIDFn = old
		capturePathOnce, capturePathSafe = sync.Once{}, false
	})
}

// The executable on another disk (an external drive, a second volume) keeps
// every ScreenCaptureKit entry point off: the ReplayKit proxy they would
// create leaks on every reconnect attempt after replayd restarts.
func TestCapturePathSafeOutsideBootDiskDisablesCapture(t *testing.T) {
	resetCapturePathSafe(t, "disk3", "disk11", true, true)
	if CapturePathSafe() {
		t.Fatal("CapturePathSafe() = true for an executable on another disk, want false")
	}
	d := screen.DisplayGeometry{ID: 1, WidthPt: 100, HeightPt: 100, Scale: 1}
	if _, err := (&Grabber{}).Grab(context.Background(), d, 64); !errors.Is(err, ErrCapturePathUnsafe) {
		t.Fatalf("Grabber.Grab error = %v, want ErrCapturePathUnsafe", err)
	}
	g := &StreamGrabber{HideCursor: true, FPS: 4}
	defer g.Close()
	if _, err := g.Grab(context.Background(), d, 64); !errors.Is(err, ErrCapturePathUnsafe) {
		t.Fatalf("StreamGrabber.Grab error = %v, want ErrCapturePathUnsafe", err)
	}
	if _, _, _, _, _, err := GrabWindow(1, "Finder", screen.Rect{W: 100, H: 100}, 64); !errors.Is(err, ErrCapturePathUnsafe) {
		t.Fatalf("GrabWindow error = %v, want ErrCapturePathUnsafe", err)
	}
}

// Same disk as the boot volume: the native path runs as before.
func TestCapturePathSafeOnBootDisk(t *testing.T) {
	resetCapturePathSafe(t, "disk3", "disk3", true, true)
	if !CapturePathSafe() {
		t.Fatal("CapturePathSafe() = false on the boot disk, want true")
	}
}

// GGCODE_SCREEN_SCK=1 is the escape hatch for a user who granted the
// terminal Removable Volumes access; GGCODE_SCREEN_SCK=0 forces the CLI path.
func TestCapturePathSafeEnvOverrides(t *testing.T) {
	t.Run("force on", func(t *testing.T) {
		resetCapturePathSafe(t, "disk3", "disk11", true, true)
		t.Setenv("GGCODE_SCREEN_SCK", "1")
		if !CapturePathSafe() {
			t.Fatal("GGCODE_SCREEN_SCK=1 did not enable the native path")
		}
	})
	t.Run("force off", func(t *testing.T) {
		resetCapturePathSafe(t, "disk3", "disk3", true, true)
		t.Setenv("GGCODE_SCREEN_SCK", "0")
		if CapturePathSafe() {
			t.Fatal("GGCODE_SCREEN_SCK=0 did not disable the native path")
		}
	})
}

// A lookup that fails fails closed: no native capture.
func TestCapturePathSafeLookupFailureFailsClosed(t *testing.T) {
	t.Run("executable disk unknown", func(t *testing.T) {
		resetCapturePathSafe(t, "disk3", "", true, false)
		if CapturePathSafe() {
			t.Fatal("unknown executable disk enabled the native path, want off")
		}
	})
	t.Run("boot disk unknown", func(t *testing.T) {
		resetCapturePathSafe(t, "", "disk3", false, true)
		if CapturePathSafe() {
			t.Fatal("unknown boot disk enabled the native path, want off")
		}
	})
}

// The real lookup names the boot disk's device and strips the slice suffix.
func TestVolumeIDNamesTheBootDisk(t *testing.T) {
	id, ok := volumeID("/")
	if !ok || !bootDiskID.MatchString(id) {
		t.Fatalf("volumeID(\"/\") = %q, %v; want the boot disk's device without its slice", id, ok)
	}
}

// bootDiskID is the shape diskID yields for a real disk: the disk number only.
var bootDiskID = regexp.MustCompile(`^disk[0-9]+$`)

// Every APFS volume of one disk shares an id; other mounts keep their name.
func TestDiskID(t *testing.T) {
	for in, want := range map[string]string{
		"/dev/disk3s5":  "disk3",
		"/dev/disk3s1":  "disk3",
		"/dev/disk11s1": "disk11",
		"/dev/disk11":   "disk11",
		"devfs":         "devfs",
		"map auto_home": "map auto_home",
		"":              "",
	} {
		if got := diskID(in); got != want {
			t.Errorf("diskID(%q) = %q, want %q", in, got, want)
		}
	}
}
