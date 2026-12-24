package main

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/util"
)

// The Signal form's signal-cli daemon step at the host (S4#10): the probe
// against the entered base_url, the docker lookup and the legacy install
// command (internal/tui/signal_panel.go at 850ae9aea).

const (
	// openTUISignalDaemonProbeTimeout bounds the probe below the im client's
	// own 5 s timeout, so a hung daemon does not hold the "Checking..." line.
	openTUISignalDaemonProbeTimeout = 3 * time.Second
	// openTUISignalDaemonInstallTimeout is the legacy panel's install bound.
	openTUISignalDaemonInstallTimeout = 120 * time.Second
)

// signalDaemonCheckOpenTUI is the shell's OnIMSignalDaemonCheck:
// im.CheckSignalDaemonContext (GET {base}/v1/about) under a 3 s deadline; ""
// means the adapter's default base URL.
func signalDaemonCheckOpenTUI(baseURL string) error {
	ctx, cancel := context.WithTimeout(context.Background(), openTUISignalDaemonProbeTimeout)
	defer cancel()
	return im.CheckSignalDaemonContext(ctx, baseURL)
}

// signalDaemonDockerAvailableOpenTUI is the shell's OnIMSignalDockerAvailable:
// exec.LookPath("docker") - the one place tui2's Signal form needs os/exec,
// kept here so tui2 never imports it.
func signalDaemonDockerAvailableOpenTUI() bool {
	return dockerAvailable(exec.LookPath)
}

// dockerAvailable is signalDaemonDockerAvailableOpenTUI with the lookup
// exposed, so the name it asks for and its error handling are testable
// without a PATH fixture (the real-PATH test still covers LookPath itself,
// per OS).
func dockerAvailable(lookPath func(string) (string, error)) bool {
	_, err := lookPath("docker")
	return err == nil
}

// signalDaemonRunner runs the install command and returns its combined
// output; the legacy panel used util.NewShellCommandContext. A package var so
// tests inject a recorder instead of running docker.
var signalDaemonRunner = func(ctx context.Context, command string) (string, error) {
	cmd, _, err := util.NewShellCommandContext(ctx, command)
	if err != nil {
		return "", fmt.Errorf("shell not found: %w", err)
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// signalDaemonInstallOpenTUI is the shell's OnIMSignalDaemonInstall: the
// legacy command under a 120 s context; the combined output goes to the
// transcript, a failure is reported with it ("install failed: ..." like the
// legacy panel).
func signalDaemonInstallOpenTUI() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), openTUISignalDaemonInstallTimeout)
	defer cancel()
	out, err := signalDaemonRunner(ctx, im.SignalDaemonInstallCommand())
	if err != nil {
		return string(out), fmt.Errorf("install failed: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}
