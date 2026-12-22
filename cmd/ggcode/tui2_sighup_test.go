//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// Real-signal proof of the SIGHUP wiring (tui2-retirement S2#109/S6#75): a
// child process installs startTUI2SignalQuit and sends itself SIGHUP. Without
// the notifier the default disposition kills the child (exit status hangup)
// and the marker never appears; with it the quit callback runs exactly once
// and a second signal is harmless while the notifier is still attached.
func TestSIGHUPGracefulQuitSubprocess(t *testing.T) {
	if os.Getenv("GGCODE_TEST_SIGHUP_CHILD") == "1" {
		runSIGHUPChild()
		return
	}
	marker := filepath.Join(t.TempDir(), "fired")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestSIGHUPGracefulQuitSubprocess$", "-test.v")
	cmd.Env = append(os.Environ(), "GGCODE_TEST_SIGHUP_CHILD=1", "GGCODE_TEST_SIGHUP_MARKER="+marker)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child did not survive its own SIGHUP: %v\n%s", err, out)
	}
	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("quit callback never ran in the child: %v\n%s", err, out)
	}
	if got := string(data); got != "1" {
		t.Fatalf("quit fired %s time(s), want exactly 1\n%s", got, out)
	}
}

func runSIGHUPChild() {
	marker := os.Getenv("GGCODE_TEST_SIGHUP_MARKER")
	var fired int32
	stop := startTUI2SignalQuit(func() {
		n := atomic.AddInt32(&fired, 1)
		_ = os.WriteFile(marker, []byte(strconv.Itoa(int(n))), 0o644)
	})
	defer stop()
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		os.Exit(2)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(marker); err == nil {
			// The loop already returned; the still-attached notifier keeps the
			// second signal from killing the process, and quit stays at one.
			_ = syscall.Kill(os.Getpid(), syscall.SIGHUP)
			time.Sleep(200 * time.Millisecond)
			if n := atomic.LoadInt32(&fired); n != 1 {
				os.Exit(4)
			}
			os.Exit(0)
		}
		time.Sleep(10 * time.Millisecond)
	}
	os.Exit(3)
}
