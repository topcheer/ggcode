package stream

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ffmpeg exiting on its own (crash, EOF, OOM) used to leave the manager
// reporting IsRunning()=true with the frame loop ticking at a dead encoder
// until an explicit Stop(). The broadcaster sees the encoder's stdout close and
// must transition the manager to stopped.
func TestManagerStopsWhenEncoderExits(t *testing.T) {
	mgr := NewManager(StreamConfig{Width: 10, Height: 10, FPS: 1})
	mgr.running = true
	// A spent encoder: stdout at EOF and the exit monitor already reaped
	// (exitCh nil), exactly what the broadcaster sees after ffmpeg is gone.
	mgr.encoder = &Encoder{stdout: io.NopCloser(strings.NewReader(""))}

	done := make(chan struct{})
	go func() {
		mgr.fanOutBroadcaster()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("broadcaster did not return on encoder EOF")
	}
	if mgr.IsRunning() {
		t.Fatal("IsRunning() = true after the encoder exited on its own, want false")
	}
	select {
	case <-mgr.stopCh:
	default:
		t.Fatal("stopCh not closed: frameLoop would keep ticking at a dead encoder")
	}
	// An explicit Stop() afterwards must be a harmless no-op (no double close).
	mgr.Stop()
}

// writeFakeFFmpeg installs a script named ffmpeg first on PATH. It hangs when
// asked for the encoder list (the probe), dropping a marker file first so a
// test can tell the probe has started, and otherwise acts as a sink that
// exits as soon as its stdin closes (the encoder role). sleep/cat are resolved
// up front because PATH is replaced wholesale.
func writeFakeFFmpeg(t *testing.T) (dir, probeMarker string) {
	t.Helper()
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skipf("no sleep binary on PATH: %v", err)
	}
	cat, err := exec.LookPath("cat")
	if err != nil {
		t.Skipf("no cat binary on PATH: %v", err)
	}
	dir = t.TempDir()
	probeMarker = filepath.Join(dir, "probe-started")
	script := fmt.Sprintf("#!/bin/sh\ncase \"$*\" in\n\t*-encoders*) : > %s; exec %s 60 ;;\n\t*) exec %s >/dev/null ;;\nesac\n", probeMarker, sleep, cat)
	if err := os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return dir, probeMarker
}

// waitForFile polls until path exists; false on timeout.
func waitForFile(t *testing.T, path string, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func setProbeTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	old := encoderProbeTimeout
	encoderProbeTimeout = d
	t.Cleanup(func() { encoderProbeTimeout = old })
}

// probeEncoder had no timeout: a hung `ffmpeg -encoders` parked the caller
// forever (up to six times in detectHWEncoder).
func TestProbeEncoderTimesOutOnHungFFmpeg(t *testing.T) {
	writeFakeFFmpeg(t)
	setProbeTimeout(t, 300*time.Millisecond)
	start := time.Now()
	if probeEncoder("h264_videotoolbox") {
		t.Fatal("a hung ffmpeg must not be reported as supporting the encoder")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("probeEncoder took %v, want it bounded by the timeout", elapsed)
	}
}

// Encoder.Start used to probe hardware encoders while holding e.mu, so a slow
// ffmpeg blocked IsRunning/WriteFrame/Stop for the whole probe.
func TestEncoderStartDoesNotHoldLockWhileProbing(t *testing.T) {
	_, probeMarker := writeFakeFFmpeg(t)
	setProbeTimeout(t, 700*time.Millisecond)

	e := NewEncoder(16, 16, 20, 1, "")
	startDone := make(chan error, 1)
	go func() { startDone <- e.Start() }()

	// Wait until Start is parked inside the hung probe, then prove e.mu is free.
	if !waitForFile(t, probeMarker, 5*time.Second) {
		t.Fatal("probe never started; test setup invalid")
	}
	lockFree := make(chan struct{})
	go func() {
		e.IsRunning()
		close(lockFree)
	}()
	select {
	case <-lockFree:
	case err := <-startDone:
		t.Fatalf("Start returned (%v) while the probe is parked; test setup invalid", err)
	case <-time.After(500 * time.Millisecond):
		t.Fatal("IsRunning blocked behind the encoder probe: Start must not hold e.mu while probing")
	}

	select {
	case err := <-startDone:
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Start did not finish after the probes timed out")
	}
	if !e.IsRunning() {
		t.Fatal("fake ffmpeg should be running as the encoder after Start returned nil")
	}
	stopped := make(chan struct{})
	go func() {
		_ = e.Stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("Stop did not return after closing the fake encoder's stdin")
	}
	if e.IsRunning() {
		t.Fatal("IsRunning() = true after Stop")
	}
}
