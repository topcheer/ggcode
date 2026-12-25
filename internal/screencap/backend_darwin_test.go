//go:build darwin && cgo

package screencap

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/screen/mac"
)

// The helper's ping reports the SAME Screen Recording grant its parent
// holds: macOS attributes consent along the responsible-process chain (the
// terminal the seat runs in), not by executable path, so a copy of the
// binary under the app-support directory inherits the seat's grant - no
// second prompt. Verified live before this pin (copy run from /tmp and from
// the helper dir, with stdin on a pipe: preflight true in every case).
func TestHelperPingReportsTheParentsGrant(t *testing.T) {
	w, r, _ := servePipes(t, platformBackend())
	if err := writeRequest(w, &Request{Op: OpPing}); err != nil {
		t.Fatal(err)
	}
	resp, _, err := readMessage(r)
	if err != nil || !resp.OK {
		t.Fatalf("ping = %+v, %v", resp, err)
	}
	if resp.Perms == nil {
		t.Fatal("ping carried no perms")
	}
	want := mac.Permissions()
	if resp.Perms.ScreenCapture != want.ScreenCapture || resp.Perms.Accessibility != want.Accessibility {
		t.Fatalf("helper perms = %+v, parent perms = %+v; want the same (consent follows the responsible process)", resp.Perms, want)
	}
	if resp.Version == "" {
		t.Fatal("ping carried no version")
	}
}

// A real frame over the wire: the helper grabs the main display through
// ScreenCaptureKit and the header matches the payload. Skips without the
// grant.
func TestHelperGrabsARealFrameOverPipes(t *testing.T) {
	if !mac.Permissions().ScreenCapture {
		t.Skip("no Screen Recording grant in this process")
	}
	d, err := mac.MainDisplay()
	if err != nil || d.WidthPt <= 0 {
		t.Skipf("no display geometry: %v", err)
	}
	w, r, _ := servePipes(t, platformBackend())
	var resp *Response
	var payload []byte
	start := time.Now()
	// ScreenCaptureKit occasionally refuses a first frame on a loaded
	// machine (seen once under -race at load 34) although the preflight is
	// granted: retry a few times, and treat a lasting permission refusal as
	// environmental rather than a wiring failure.
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(500 * time.Millisecond)
			start = time.Now()
		}
		if err := writeRequest(w, &Request{Op: OpGrab, DisplayID: d.ID, MaxEdge: 320, TimeoutMs: 15000}); err != nil {
			t.Fatal(err)
		}
		resp, payload, err = readMessage(r)
		if err != nil {
			t.Fatal(err)
		}
		if resp.OK {
			break
		}
	}
	if !resp.OK {
		if strings.Contains(resp.Err, "permission required") {
			t.Skipf("ScreenCaptureKit refused a frame although preflight is granted (environmental): %s", resp.Err)
		}
		t.Fatalf("grab refused: %s", resp.Err)
	}
	if resp.W <= 0 || resp.H <= 0 || resp.Stride < resp.W*4 || len(payload) != resp.Len || resp.Len < resp.Stride*(resp.H-1)+resp.W*4 {
		t.Fatalf("frame header %+v does not match %d payload bytes", resp, len(payload))
	}
	t.Logf("helper SCK frame %dx%d stride %d in %s", resp.W, resp.H, resp.Stride, time.Since(start))
}

// End to end with the REAL binary: GGCODE_HELPER_E2E_BIN names a built
// ggcode; it is copied onto the boot disk under a temp config dir, spawned
// as `ggcode screen-capture-helper`, pinged and asked for a frame. Run it
// with a binary that lives on another disk to prove the owner's setup.
func TestHelperEndToEndFromRealBinary(t *testing.T) {
	bin := os.Getenv("GGCODE_HELPER_E2E_BIN")
	if bin == "" {
		t.Skip("GGCODE_HELPER_E2E_BIN not set")
	}
	oldDir, oldExe, oldBoot := userConfigDirFn, executableFn, bootDiskFn
	t.Cleanup(func() { userConfigDirFn, executableFn, bootDiskFn = oldDir, oldExe, oldBoot })
	resetEnsureForTest()
	userConfigDirFn = func() (string, error) { return t.TempDir(), nil }
	executableFn = func() (string, error) { return bin, nil }
	if !bootDiskFn(t.TempDir()) {
		t.Skip("the temp dir is not on the boot disk; the e2e needs the boot disk")
	}
	path, ok := ensureHelper()
	if !ok {
		t.Fatal("ensureHelper() = false for the real binary")
	}
	c := New(path)
	t.Cleanup(c.Close)
	start := time.Now()
	resp, _, err := c.Call(&Request{Op: OpPing})
	if err != nil || resp == nil || !resp.OK {
		t.Fatalf("ping = %+v, %v (stderr: %s)", resp, err, c.StderrTail())
	}
	t.Logf("spawn + ping in %s (helper %s, perms %+v)", time.Since(start), resp.Version, resp.Perms)
	if !resp.Perms.ScreenCapture {
		t.Skip("the helper holds no Screen Recording grant here")
	}
	d, err := mac.MainDisplay()
	if err != nil {
		t.Fatal(err)
	}
	start = time.Now()
	resp, payload, err := c.Call(&Request{Op: OpGrab, DisplayID: d.ID, MaxEdge: 320, TimeoutMs: 15000})
	if err != nil || !resp.OK {
		t.Fatalf("grab = %+v, %v (stderr: %s)", resp, err, c.StderrTail())
	}
	t.Logf("helper SCK grab %dx%d (%d bytes) in %s", resp.W, resp.H, len(payload), time.Since(start))
}
