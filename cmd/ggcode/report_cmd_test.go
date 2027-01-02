package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/restart"
)

// TestBrowserLauncherHelperProcess is the stand-in launcher: a copy of the test
// binary that runs only this test and exits at once, the way `open` /
// `xdg-open` / `cmd /c start` return once the URL is handed over.
func TestBrowserLauncherHelperProcess(t *testing.T) {}

// openBrowserOut used to Start() the launcher and never Wait() for it, so every
// call left a zombie for the life of the process. The reap is injected so the
// test can see the Wait actually happen on the started process.
func TestOpenBrowserLauncherIsReaped(t *testing.T) {
	c := exec.Command(os.Args[0], "-test.run=^TestBrowserLauncherHelperProcess$")

	reaped := make(chan *restart.Child, 1)
	orig := waitBrowserLauncher
	waitBrowserLauncher = func(c *restart.Child) {
		_ = c.Wait()
		reaped <- c
	}
	t.Cleanup(func() { waitBrowserLauncher = orig })

	startBrowserLauncher(c)
	select {
	case done := <-reaped:
		if done.Cmd() != c {
			t.Fatalf("reaped %p, want the launcher %p", done.Cmd(), c)
		}
		if done.Cmd().ProcessState == nil {
			t.Fatal("launcher was not Wait()ed: ProcessState is nil")
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("launcher started but never waited on (pid %d left as a zombie)", c.Process.Pid)
	}
}

// A nil launcher (unknown platform) is a no-op, and a Start failure must not
// reach the reap path.
func TestOpenBrowserLauncherStartFailure(t *testing.T) {
	startBrowserLauncher(nil)

	reaped := make(chan *restart.Child, 1)
	orig := waitBrowserLauncher
	waitBrowserLauncher = func(c *restart.Child) { reaped <- c }
	t.Cleanup(func() { waitBrowserLauncher = orig })

	startBrowserLauncher(exec.Command(filepath.Join(t.TempDir(), "missing-launcher")))
	select {
	case c := <-reaped:
		t.Fatalf("a launcher that failed to Start must not be waited on: %v", c)
	case <-time.After(200 * time.Millisecond):
	}
}
