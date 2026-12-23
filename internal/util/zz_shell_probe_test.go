package util

import (
	"context"
	"errors"
	"os/exec"
	"testing"
)

// TestShellProbeCommandByGOOS pins the per-OS probe string: it has to be a
// builtin of every shell detectShell can pick on that OS ("true" is not a
// PowerShell cmdlet, which made ShellAvailable always false on Windows).
func TestShellProbeCommandByGOOS(t *testing.T) {
	cases := map[string]string{
		"windows": "exit 0",
		"darwin":  "sh -c exit 0",
		"linux":   "sh -c exit 0",
		"freebsd": "sh -c exit 0",
	}
	for goos, want := range cases {
		if got := shellProbeCommand(goos); got != want {
			t.Errorf("shellProbeCommand(%q) = %q, want %q", goos, got, want)
		}
	}
}

var errShellProbeStop = errors.New("stop: probe command captured")

// TestShellAvailablePassesOSProbeToShell checks, without spawning anything,
// that ShellAvailable hands the OS-specific probe to the detected shell and
// reports "unavailable" when the probe does not run.
func TestShellAvailablePassesOSProbeToShell(t *testing.T) {
	for _, goos := range []string{"windows", "darwin", "linux"} {
		t.Run(goos, func(t *testing.T) {
			var got string
			build := func(_ context.Context, command string) (*exec.Cmd, ShellSpec, error) {
				got = command
				return nil, ShellSpec{}, errShellProbeStop
			}
			detect := func() (ShellSpec, error) { return ShellSpec{Name: "any"}, nil }
			if shellAvailable(goos, detect, build) {
				t.Fatal("a probe that cannot run must report the shell as unavailable")
			}
			if want := shellProbeCommand(goos); got != want {
				t.Fatalf("probe command = %q, want %q", got, want)
			}
		})
	}
}

// TestShellAvailableDetectFailureShortCircuits: no detected shell means no
// probe is built at all.
func TestShellAvailableDetectFailureShortCircuits(t *testing.T) {
	called := false
	build := func(_ context.Context, command string) (*exec.Cmd, ShellSpec, error) {
		called = true
		return nil, ShellSpec{}, nil
	}
	detect := func() (ShellSpec, error) { return ShellSpec{}, errors.New("no shell") }
	if shellAvailable("darwin", detect, build) {
		t.Fatal("a failed shell detection must report the shell as unavailable")
	}
	if called {
		t.Fatal("the probe must not be built when shell detection fails")
	}
}
