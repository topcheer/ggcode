//go:build darwin && cgo

package mac

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/topcheer/ggcode/internal/debug"
)

// CapturePathSafe reports whether in-process ScreenCaptureKit may be used
// from this executable's location.
//
// ScreenCaptureKit's ReplayKit daemon proxy is created by the first capture
// and then lives for the rest of the process. When replayd restarts (it does
// on screen-recording state changes, display changes and idle reaping), the
// proxy re-connects and replayd re-identifies the client by its executable
// path. For an executable on another disk - an external drive, a second
// volume - the sandboxed daemon is denied that read (the Removable Volumes
// policy), so it drops the connection, ReplayKit re-initializes and retries
// forever: 30-60 attempts/s, each leaking ~150 native allocations (the
// NSXPCConnection, its xpc dictionaries and the sandbox-extension strings).
// A seat that took one screenshot grew by 13 GB of malloc nodes in three
// days (macOS 27, binary on a USB disk; `log show --predicate 'process ==
// "kernel"'` shows `Sandbox: replayd deny(1) file-read-data <executable dir>`).
//
// So the native capture paths stay off unless the executable sits on the
// boot disk (any of its APFS volumes: the sealed system volume and Data
// share one disk); the desktop tools then keep the screencapture CLI
// fallback, which never creates the proxy. GGCODE_SCREEN_SCK=1 forces the
// native path on (a user who granted the terminal Removable Volumes access),
// GGCODE_SCREEN_SCK=0 forces it off. The answer is computed once per process
// (the executable does not move) and a failed lookup fails closed.
func CapturePathSafe() bool {
	capturePathOnce.Do(func() { capturePathSafe = computeCapturePathSafe() })
	return capturePathSafe
}

var (
	capturePathOnce sync.Once
	capturePathSafe bool
	// volumeIDFn names the disk under a path; executableFn returns the running
	// binary's path. Both are seams for the pin tests.
	volumeIDFn   = volumeID
	executableFn = os.Executable
)

// sckEnvOverride reads GGCODE_SCREEN_SCK: on (1/true/on/force) keeps the
// in-process path even off the boot disk, off (0/false/off) disables
// ScreenCaptureKit everywhere - in-process and the capture helper - so the
// desktop tools use the screencapture CLI only.
func sckEnvOverride() (on, off bool) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("GGCODE_SCREEN_SCK"))) {
	case "1", "true", "on", "force":
		return true, false
	case "0", "false", "off":
		return false, true
	}
	return false, false
}

// SCKForcedOff reports whether GGCODE_SCREEN_SCK turned ScreenCaptureKit off
// everywhere (see sckEnvOverride).
func SCKForcedOff() bool {
	_, off := sckEnvOverride()
	return off
}

// BootDiskPath reports whether path sits on the boot disk - the rule
// CapturePathSafe applies to the executable. The capture helper (internal/
// screencap) is placed only where this holds, because replayd's sandbox
// denies reading an executable path on another disk.
func BootDiskPath(path string) bool {
	boot, ok := volumeIDFn("/")
	if !ok {
		return false
	}
	id, ok := volumeIDFn(path)
	return ok && id == boot
}

func computeCapturePathSafe() bool {
	on, off := sckEnvOverride()
	switch {
	case on:
		debug.Log("screen", "in-process ScreenCaptureKit forced on by GGCODE_SCREEN_SCK")
		return true
	case off:
		debug.Log("screen", "in-process ScreenCaptureKit forced off by GGCODE_SCREEN_SCK")
		return false
	}
	exe, err := executableFn()
	if err != nil {
		debug.Log("screen", "executable path unknown; in-process ScreenCaptureKit off: %v", err)
		return false
	}
	// The kernel's executable path is not symlink-resolved: an install as a
	// symlink (/usr/local/bin/ggcode -> the real binary) is judged by the file
	// it points at. A link that cannot be resolved keeps its own path.
	if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
		exe = resolved
	} else {
		debug.Log("screen", "executable path %s not resolved: %v", exe, rerr)
	}
	boot, ok := volumeIDFn("/")
	if !ok {
		debug.Log("screen", "boot disk unknown; in-process ScreenCaptureKit off")
		return false
	}
	exec, ok := volumeIDFn(filepath.Dir(exe))
	if !ok || exec != boot {
		debug.Log("screen", "executable %s is outside the boot disk (%s vs %s); in-process ScreenCaptureKit off, screencapture CLI fallback", exe, exec, boot)
		return false
	}
	return true
}

// volumeID names the physical disk holding path through diskID. ok=false when
// statfs fails.
func volumeID(path string) (string, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return "", false
	}
	buf := make([]byte, 0, len(st.Mntfromname))
	for _, c := range st.Mntfromname {
		if c == 0 {
			break
		}
		buf = append(buf, byte(c))
	}
	id := diskID(string(buf))
	return id, id != ""
}

// diskID reduces a mount's device name to its physical disk: /dev/disk3s5
// (the Data volume) and /dev/disk3s1 (the sealed system volume) both give
// disk3, so every APFS volume of the boot disk shares one id. A mount without
// a /dev/diskN device keeps its full name, so it never matches the boot disk
// by accident.
func diskID(mntfrom string) string {
	dev := strings.TrimPrefix(mntfrom, "/dev/")
	if strings.HasPrefix(dev, "disk") {
		i := len("disk")
		for i < len(dev) && dev[i] >= '0' && dev[i] <= '9' {
			i++
		}
		if i > len("disk") && i < len(dev) && dev[i] == 's' {
			dev = dev[:i]
		}
	}
	return dev
}
