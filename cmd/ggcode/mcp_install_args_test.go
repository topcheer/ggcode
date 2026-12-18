package main

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

// Regression: sanitizeMCPInstallArgs stripped "--config X" from anywhere in the
// install args, including the server command after the "--" separator, so
// `mcp install srv -- npx -y foo --config X` installed a server whose own
// --config argument was swallowed as ggcode's config path.
func TestMCPInstallKeepsServerArgsAfterDash(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		args []string
		cfg  string
	}{
		{
			name: "server --config after dash is preserved",
			in:   []string{"srv", "stdio", "--", "npx", "-y", "foo", "--config", "X"},
			args: []string{"srv", "stdio", "--", "npx", "-y", "foo", "--config", "X"},
			cfg:  "",
		},
		{
			name: "server --config= after dash is preserved",
			in:   []string{"srv", "stdio", "--", "npx", "-y", "foo", "--config=X"},
			args: []string{"srv", "stdio", "--", "npx", "-y", "foo", "--config=X"},
			cfg:  "",
		},
		{
			name: "ggcode --config before dash still extracted",
			in:   []string{"srv", "stdio", "--config", "/alt.yaml", "--", "npx", "-y", "foo", "--config", "X"},
			args: []string{"srv", "stdio", "--", "npx", "-y", "foo", "--config", "X"},
			cfg:  "/alt.yaml",
		},
		{
			name: "second dash belongs to the server command",
			in:   []string{"srv", "stdio", "--", "run", "--", "--config", "X"},
			args: []string{"srv", "stdio", "--", "run", "--", "--config", "X"},
			cfg:  "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args, cfg := sanitizeMCPInstallArgs(tc.in)
			if cfg != tc.cfg {
				t.Fatalf("config value = %q, want %q", cfg, tc.cfg)
			}
			if !reflect.DeepEqual(args, tc.args) {
				t.Fatalf("args = %v, want %v", args, tc.args)
			}
		})
	}
}

// End-to-end: the server command's own --config must land in the server's
// args in the config file, not be eaten as ggcode's --config override.
func TestMCPInstallCommandKeepsServerConfigArg(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/ggcode.yaml"

	cmd := NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--config", path, "mcp", "install", "srv", "--", "npx", "-y", "foo", "--config", "X"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !strings.Contains(out.String(), "Installed MCP server srv") {
		t.Fatalf("expected install output, got:\n%s", out.String())
	}

	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	var srv *config.MCPServerConfig
	for i := range cfg.MCPServers {
		if cfg.MCPServers[i].Name == "srv" {
			srv = &cfg.MCPServers[i]
		}
	}
	if srv == nil {
		t.Fatalf("expected installed srv server in config, got %+v", cfg.MCPServers)
	}
	if srv.Command != "npx" {
		t.Fatalf("command = %q, want npx", srv.Command)
	}
	if want := []string{"-y", "foo", "--config", "X"}; !reflect.DeepEqual(srv.Args, want) {
		t.Fatalf("server args = %v, want %v", srv.Args, want)
	}
}
