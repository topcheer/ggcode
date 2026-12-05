package util

import (
	"context"
	"testing"
)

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
