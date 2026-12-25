//go:build darwin && cgo

package mac

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/screen"
)

// resetCapturePathSafe clears the once-per-process memo and swaps the disk
// lookup, restoring both when the test ends.
func resetCapturePathSafe(t *testing.T, boot, exec string, bootOK, execOK bool) {
	t.Helper()
	oldVolume, oldExe := volumeIDFn, executableFn
	volumeIDFn = func(path string) (string, bool) {
		if path == "/" {
			return boot, bootOK
		}
		return exec, execOK
	}
	capturePathOnce, capturePathSafe = sync.Once{}, false
	t.Cleanup(func() {
		volumeIDFn, executableFn = oldVolume, oldExe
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
	if n := StreamsRunning(); n != 0 {
		t.Fatalf("StreamsRunning() = %d after a refused Grab, want 0 (no SCK stream may exist)", n)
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

// A symlinked install (the common /usr/local/bin/ggcode -> the real binary)
// is judged by the file it points at, on either side.
func TestCapturePathSafeJudgesTheRealFileBehindASymlink(t *testing.T) {
	realDir, linkDir := filepath.Join(t.TempDir(), "real"), filepath.Join(t.TempDir(), "link")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(linkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// macOS hands out /var/folders paths behind the /var -> /private/var link;
	// compare the resolved forms, which is what EvalSymlinks yields.
	if r, err := filepath.EvalSymlinks(realDir); err == nil {
		realDir = r
	}
	if r, err := filepath.EvalSymlinks(linkDir); err == nil {
		linkDir = r
	}
	if err := os.WriteFile(filepath.Join(realDir, "ggcode"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(realDir, "ggcode"), filepath.Join(linkDir, "ggcode")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, exe string
		linkBoot  bool // the link's own directory is on the boot disk
		realBoot  bool // the real file's directory is on the boot disk
		want      bool
	}{
		{name: "link on boot, real file external", exe: "ggcode", linkBoot: true, realBoot: false, want: false},
		{name: "link external, real file on boot", exe: "ggcode", linkBoot: false, realBoot: true, want: true},
		{name: "both on boot", exe: "ggcode", linkBoot: true, realBoot: true, want: true},
		{name: "dangling link judged by its own directory", exe: "dangling", linkBoot: true, realBoot: false, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			oldVolume, oldExe := volumeIDFn, executableFn
			volumeIDFn = func(path string) (string, bool) {
				switch filepath.Clean(path) {
				case "/":
					return "disk3", true
				case realDir:
					return diskName(tc.realBoot), true
				default: // the link's own directory
					return diskName(tc.linkBoot), true
				}
			}
			exe := filepath.Join(linkDir, tc.exe)
			if tc.exe == "dangling" {
				if err := os.Symlink(filepath.Join(linkDir, "missing"), exe); err != nil {
					t.Fatal(err)
				}
			}
			executableFn = func() (string, error) { return exe, nil }
			capturePathOnce, capturePathSafe = sync.Once{}, false
			t.Cleanup(func() {
				volumeIDFn, executableFn = oldVolume, oldExe
				capturePathOnce, capturePathSafe = sync.Once{}, false
			})
			if got := CapturePathSafe(); got != tc.want {
				t.Fatalf("CapturePathSafe() = %v, want %v", got, tc.want)
			}
		})
	}
}

func diskName(boot bool) string {
	if boot {
		return "disk3"
	}
	return "disk11"
}

// A path statfs cannot see is an unknown disk, never the boot disk.
func TestVolumeIDFailsClosedOnMissingPath(t *testing.T) {
	if id, ok := volumeID(filepath.Join(t.TempDir(), "nonexistent", "zz")); ok || id != "" {
		t.Fatalf("volumeID(missing) = %q, %v; want (\"\", false)", id, ok)
	}
}

// Every APFS volume of one disk shares an id; other mounts keep their name.
func TestDiskID(t *testing.T) {
	for in, want := range map[string]string{
		"/dev/disk3s1s1": "disk3",
		"/dev/disk3s5":   "disk3",
		"/dev/disk3s1":   "disk3",
		"/dev/disk11s1":  "disk11",
		"/dev/disk11":    "disk11",
		"devfs":          "devfs",
		"map auto_home":  "map auto_home",
		"":               "",
	} {
		if got := diskID(in); got != want {
			t.Errorf("diskID(%q) = %q, want %q", in, got, want)
		}
	}
}
