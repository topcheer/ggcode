// exit regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package stream

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// ---- from issue1292_test.go ----

func fakeFFmpegDir(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake ffmpeg is unix-only")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "ffmpeg")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

func TestIssue1292_StopWaitsForGracefulExit(t *testing.T) {
	fakeFFmpegDir(t, "cat > /dev/null\nexit 0\n")
	enc := NewEncoder(4, 4, 26, 1, "")
	if err := enc.Start(); err != nil {
		t.Skipf("fake ffmpeg start failed: %v", err)
	}
	if !enc.IsRunning() {
		t.Fatal("encoder must be running right after Start")
	}
	if err := enc.WriteFrame(make([]byte, 4*4*4)); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	start := time.Now()
	if err := enc.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if elapsed := time.Since(start); elapsed > ffmpegGracefulExitTimeout {
		t.Fatalf("Stop took %v - exceeded graceful timeout, fell back to Kill", elapsed)
	}

	enc.mu.Lock()
	reaped := enc.exitCh == nil && !enc.running && enc.stdout == nil
	enc.mu.Unlock()
	if !reaped {
		t.Fatal("#1292: Stop returned before the monitor reaped ffmpeg (tail flush not guaranteed)")
	}

	if err := enc.Stop(); err != nil {
		t.Fatalf("double Stop: %v", err)
	}
}

func TestIssue1292_CrashClearsRunning(t *testing.T) {
	fakeFFmpegDir(t, "exit 1\n")
	enc := NewEncoder(4, 4, 26, 1, "")
	if err := enc.Start(); err != nil {
		t.Skipf("fake ffmpeg start failed: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !enc.IsRunning() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if enc.IsRunning() {
		t.Fatal("#1292: crashed ffmpeg still reported running (zombie + fake-alive)")
	}
	if err := enc.WriteFrame(make([]byte, 4*4*4)); err == nil {
		t.Fatal("WriteFrame on a crashed encoder must error, not write to a dead pipe")
	}

	if err := enc.Stop(); err != nil {
		t.Fatalf("Stop after crash: %v", err)
	}
}

// A fake ffmpeg that exits while a child keeps stderr open must still be
// Wait()ed by the monitor. The old monitor waited for stderr EOF first, so the
// direct ffmpeg child stayed a zombie for the life of the host.
func TestEncoderReapsWhenDescendantHoldsStderr(t *testing.T) {
	fakeFFmpegDir(t, "sleep 30 >&2 & exit 0\n")
	enc := NewEncoder(4, 4, 26, 1, "libx264")
	if err := enc.Start(); err != nil {
		t.Skipf("fake ffmpeg start failed: %v", err)
	}
	t.Cleanup(func() { _ = enc.Stop() })

	enc.mu.Lock()
	exitCh := enc.exitCh
	enc.mu.Unlock()
	select {
	case <-exitCh:
	case <-time.After(5 * time.Second):
		t.Fatal("encoder monitor did not reap ffmpeg while a descendant held stderr")
	}

	enc.mu.Lock()
	cmd := enc.cmd
	reaped := enc.exitCh == nil && !enc.running && enc.stdout == nil
	enc.mu.Unlock()
	if !reaped {
		t.Fatal("encoder monitor did not clear its exit state after Wait")
	}
	if cmd == nil || cmd.ProcessState == nil {
		t.Fatal("ffmpeg child has no ProcessState: cmd.Wait did not run")
	}
}

// ---- from zz_issue3154_test.go ----

func TestIssue3154_ReadErrorExitStopsTargets(t *testing.T) {

	fakeFFmpegDir(t, "sleep 0.05\nexit 1\n")
	enc := NewEncoder(4, 4, 26, 1, "")
	if err := enc.Start(); err != nil {
		t.Skipf("fake ffmpeg start failed: %v", err)
	}
	t.Cleanup(func() { _ = enc.Stop() })

	m := NewManager(StreamConfig{})
	tgt := NewTarget("probe3154", "rtmp://127.0.0.1:1/live/probe")

	_, _ = tgt.Connect()

	deadline := time.Now().Add(3 * time.Second)
	for {
		st := tgt.Status().State
		if st == TargetError {
			break
		}
		if time.Now().After(deadline) {
			t.Skipf("fake pusher did not surface an error state (state=%v); environment cannot exercise the probe", st)
		}
		time.Sleep(10 * time.Millisecond)
	}

	m.mu.Lock()
	m.targets[tgt.Name()] = tgt
	m.mu.Unlock()
	m.encoderMu.Lock()
	m.encoder = enc
	m.encoderMu.Unlock()

	done := make(chan struct{})
	go func() {
		m.fanOutBroadcaster()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("broadcaster did not exit after the encoder read error")
	}

	if st := tgt.Status().State; st != TargetStopped {
		t.Fatalf("read-error exit must Stop its own targets (#3094 contract, #3154); target state = %v", st)
	}
}

// ---- from zz_review_encoder_exit_test.go ----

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
