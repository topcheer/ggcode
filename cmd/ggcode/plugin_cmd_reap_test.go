package main

import (
	"io"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

func startPluginHandshakeHelper(t *testing.T, script string) (*exec.Cmd, io.ReadCloser) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses /bin/sh")
	}

	cmd := exec.Command("/bin/sh", "-c", script)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	return cmd, stdout
}

func TestReadPluginHandshakeReapsAfterLine(t *testing.T) {
	cmd, stdout := startPluginHandshakeHelper(t, "printf '1|2|unix|/tmp/plugin.sock|grpc\\n'")

	line, err := readPluginHandshake(cmd, stdout)
	if err != nil {
		t.Fatalf("readPluginHandshake: %v", err)
	}
	if got := strings.TrimSpace(line); got != "1|2|unix|/tmp/plugin.sock|grpc" {
		t.Fatalf("handshake line = %q", got)
	}
	if cmd.ProcessState == nil {
		t.Fatal("plugin child was not Wait()ed: ProcessState is nil")
	}
}

func TestReadPluginHandshakeReapsAfterMissingLine(t *testing.T) {
	cmd, stdout := startPluginHandshakeHelper(t, "exit 0")

	if _, err := readPluginHandshake(cmd, stdout); err == nil {
		t.Fatal("expected EOF from a plugin that exits without a handshake")
	}
	if cmd.ProcessState == nil {
		t.Fatal("plugin child was not Wait()ed on the error path: ProcessState is nil")
	}
}
