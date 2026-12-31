// shell regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package util

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
)

// ---- from zz_issue4787_test.go ----

func TestIssue4787_ShellAvailableTrueOnHealthyHost(t *testing.T) {

	if !ShellAvailable() {
		t.Fatal("ShellAvailable must be true on a healthy host")
	}
}

func TestIssue4787_ShellHealthProbeCommandMarker(t *testing.T) {

	cmd, _, err := NewShellCommandContext(context.Background(), ShellHealthProbeCommand)
	if err != nil {
		t.Fatalf("probe command must build: %v", err)
	}
	if err := cmd.Run(); err != nil {
		t.Fatalf("probe command must run successfully: %v", err)
	}
}

// ---- from zz_powershell_utf8_test.go ----

func TestPowerShellPrefixPinsUTF8(t *testing.T) {
	cmd, spec, err := NewShellCommandContext(context.Background(), "Write-Output hi")
	if err != nil {
		t.Fatal(err)
	}
	if spec.Name != "powershell" && spec.Name != "sh" {
		t.Fatalf("unexpected shell %q", spec.Name)
	}

	full := strings.Join(cmd.Args, " ")
	if spec.Name == "powershell" {
		for _, want := range []string{
			"[Console]::OutputEncoding=[Text.Encoding]::UTF8",
			"[Console]::InputEncoding=[Text.Encoding]::UTF8",
			"$OutputEncoding=[Text.Encoding]::UTF8",
			"$PSDefaultParameterValues['*:Encoding']='utf8'",
			"$ErrorActionPreference='Continue'",
		} {
			if !strings.Contains(full, want) {
				t.Errorf("powershell prefix missing %q in %q", want, full)
			}
		}
	}
}

// ---- from zz_shell_probe_test.go ----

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
