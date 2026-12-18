package main

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestShouldRedirectStderr(t *testing.T) {
	root := NewRootCmd()
	tests := []struct {
		name string
		args []string
		want bool
	}{
		{"TUI launch (no args)", nil, true},
		{"TUI launch with flags", []string{"--bypass"}, true},
		{"short pipe flag", []string{"-p", "do work"}, false},
		{"long pipe flag", []string{"--prompt", "do work"}, false},
		{"long pipe flag with value", []string{"--prompt=do work"}, false},
		{"pipe flag after other flags", []string{"--bypass", "-p", "hi"}, false},
		{"version subcommand", []string{"version"}, false},
		{"daemon subcommand", []string{"daemon", "start"}, false},
		{"unknown-but-subcommand-shaped arg", []string{"mcp"}, false},
		{"flag before TUI", []string{"-c", "/tmp/x.yaml"}, true},
		{"config before TUI", []string{"--config", "/tmp/x.yaml"}, true},
		{"config= before TUI", []string{"--config=/tmp/x.yaml", "--bypass"}, true},
		// A persistent flag in front of a subcommand must not turn the
		// subcommand's real stderr into debug-ring output.
		{"config before daemon", []string{"--config", "/tmp/x.yaml", "daemon"}, false},
		{"config= before serve", []string{"--config=/tmp/x.yaml", "serve"}, false},
		{"config before daemon flags", []string{"--config", "/tmp/x.yaml", "daemon", "--follow"}, false},
		{"config before pipe", []string{"--config", "/tmp/x.yaml", "-p", "hi"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldRedirectStderr(root, tt.args); got != tt.want {
				t.Errorf("shouldRedirectStderr(%v) = %v, want %v", tt.args, got, tt.want)
			}
		})
	}
}

// TestStderrRedirectHelperProcess is the child of
// TestConfigBeforeSubcommandKeepsStderrReal: it applies main()'s redirect
// decision to GGCODE_TEST_STDERR_ARGS and writes a probe to os.Stderr.
func TestStderrRedirectHelperProcess(t *testing.T) {
	if os.Getenv("GGCODE_TEST_STDERR_HELPER") != "1" {
		t.Skip("helper process for TestConfigBeforeSubcommandKeepsStderrReal")
	}
	args := strings.Split(os.Getenv("GGCODE_TEST_STDERR_ARGS"), " ")
	if shouldRedirectStderr(NewRootCmd(), args) {
		redirectStderr()
	}
	_, _ = os.Stderr.WriteString("probe: real stderr\n")
	os.Exit(0)
}

// `ggcode --config x.yaml daemon` used to have its stderr captured into the
// debug ring because the first token is a flag: the daemon's real errors (port
// in use, bad config) never reached the terminal. A bare TUI launch must still
// be captured.
func TestConfigBeforeSubcommandKeepsStderrReal(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		args string
		want bool
	}{
		{"config before daemon reaches the terminal", "--config /tmp/x.yaml daemon", true},
		{"config= before serve reaches the terminal", "--config=/tmp/x.yaml serve", true},
		{"bare TUI launch stays captured", "--config /tmp/x.yaml", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cmd := exec.Command(exe, "-test.run=^TestStderrRedirectHelperProcess$")
			cmd.Env = append(os.Environ(),
				"GGCODE_TEST_STDERR_HELPER=1",
				"GGCODE_TEST_STDERR_ARGS="+c.args,
			)
			var stderr bytes.Buffer
			cmd.Stdout = &bytes.Buffer{}
			cmd.Stderr = &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("helper process: %v (stderr=%q)", err, stderr.String())
			}
			if got := strings.Contains(stderr.String(), "probe: real stderr"); got != c.want {
				t.Fatalf("args %q: probe on real stderr = %v, want %v (stderr=%q)", c.args, got, c.want, stderr.String())
			}
		})
	}
}
