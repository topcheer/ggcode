package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/mcp"
	"github.com/topcheer/ggcode/internal/version"
	"github.com/topcheer/ggcode/internal/webui"
)

// serveType tags the handshake `ggcode serve` hands to its frontend.
const serveType = "ggcode.serve.ready"

// serveExitRestartRequested tells the supervising frontend to start the
// backend again: the WebUI asked for a restart, and a setup-mode process must
// be restarted once onboarding has configured a provider.
const serveExitRestartRequested = 75

// serveReady is the handshake a `ggcode serve` process hands to its frontend
// once its HTTP+WebSocket API is listening. It is printed as one JSON line on
// stdout and, when --ready-file is given, written atomically to that file.
//
// Everything a frontend needs to attach is here: the loopback address, the
// bearer token the API requires, and whether an agent is available at all.
type serveReady struct {
	Type       string `json:"type"`
	Addr       string `json:"addr"`
	URL        string `json:"url"`
	Token      string `json:"token"`
	PID        int    `json:"pid"`
	Version    string `json:"version"`
	Workspace  string `json:"workspace"`
	ConfigPath string `json:"config_path"`
	SessionID  string `json:"session_id,omitempty"`
	Mode       string `json:"mode,omitempty"`

	// Configured is false when no usable provider is selected (fresh machine,
	// or a key that was never entered). The process then serves only the
	// configuration API - "setup" mode - so the frontend can run its
	// first-run onboarding through the same code paths the CLI uses, and must
	// restart the process afterwards to get an agent.
	Configured bool `json:"configured"`

	// FirstRun is true when no config file existed before this start. Together
	// with Configured=false it tells a frontend this is a brand-new machine,
	// where opening the onboarding unasked is expected rather than a nag.
	FirstRun bool `json:"first_run"`

	// Follow is true when the handshake comes from a process that restarted
	// itself on the WebUI's request and came back as `daemon --follow`: same
	// type and fields, but a new port and token the frontend must switch to.
	Follow bool `json:"follow,omitempty"`
}

// serveReadyHook, when set, receives the handshake once runDaemon's WebUI is
// listening and every handler is wired. `ggcode serve` sets it; it stays nil
// for `ggcode daemon`, which only prints the URL and writes the runfile.
var serveReadyHook func(serveReady)

// serveReadyFile is the --ready-file `ggcode serve` was given (empty when
// stdout is the only channel), kept so a restart can hand it to the child.
var serveReadyFile string

// serveReadyFileEnv carries the ready-file path across a serve restart: the
// process comes back as `daemon [--follow] --__daemonized`, which would announce
// nothing and leave the frontend waiting for an address that never arrives. Its
// presence - even with an empty value - tells the child to announce once.
const serveReadyFileEnv = "GGCODE_SERVE_READY_FILE"

// withServeHandshakeEnv marks the environment of a restart that must come back
// with a handshake.
func withServeHandshakeEnv(env []string, readyFile string) []string {
	return append(env, serveReadyFileEnv+"="+readyFile)
}

// serveHandshakeEnv reports the ready-file path when this process was handed
// off by a serve restart, and clears the variable so the daemon's tool
// subprocesses do not inherit it.
func serveHandshakeEnv() (string, bool) {
	path, ok := os.LookupEnv(serveReadyFileEnv)
	if ok {
		_ = os.Unsetenv(serveReadyFileEnv)
	}
	return path, ok
}

// serveHandshakeHook is the hook runDaemon calls once its API is listening:
// base carries what is known before listening, listening carries the endpoint.
func serveHandshakeHook(base serveReady, readyFile string) func(serveReady) {
	return func(listening serveReady) {
		ready := base
		ready.Addr, ready.URL, ready.Token = listening.Addr, listening.URL, listening.Token
		ready.SessionID, ready.Mode = listening.SessionID, listening.Mode
		if err := announceServeReady(ready, readyFile); err != nil {
			debug.Log("serve", "announcing handshake: %v", err)
		}
	}
}

// installServeFollowHandshake arms the handshake for a process that a
// `ggcode serve` restart brought up as a daemonized `daemon` (follow is passed
// only when it was on): the frontend is still attached to the same stdout and
// ready-file and needs the new endpoint.
func installServeFollowHandshake(cfg *config.Config, cfgPath, readyFile, workingDir string) {
	serveReadyFile = readyFile
	serveReadyHook = serveHandshakeHook(serveReady{
		Type:       serveType,
		PID:        os.Getpid(),
		Version:    version.Version,
		Workspace:  workingDir,
		ConfigPath: cfgPath,
		FirstRun:   cfg.FirstRun,
		Configured: cfg.ActiveEndpointUsable(),
		Follow:     true,
	}, readyFile)
}

func newServeCmd(cfgFile *string) *cobra.Command {
	var readyFile, resumeID string

	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the backend for GUI frontends headlessly and announce it on stdout",
		Long: `Run ggcode as a backend process for GUI frontends such as the VS Code extension.

The same HTTP+WebSocket API the daemon hosts is bound to 127.0.0.1 on an ephemeral port and
protected by a random bearer token. Once it is listening, one JSON line is printed on stdout:

    {"type":"ggcode.serve.ready","addr":"127.0.0.1:52341","token":"...","configured":true,...}

and, when --ready-file is given, the same object is written atomically to that file.

With no usable provider configured the process still starts, serving only the configuration
API ("configured": false): a frontend onboards a fresh machine through /api/vendors,
/api/vendors/{vendor}/endpoints/{endpoint}/apikey and /api/config - the exact code paths the
CLI uses - and then restarts this process, which comes up with an agent.

The process exits with code 75 when the API requested a restart.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			resolvedCfg := *cfgFile
			if resolvedCfg == "" {
				r, err := resolveConfigFilePath()
				if err != nil {
					return fmt.Errorf("resolving config path: %w", err)
				}
				resolvedCfg = r
			}

			debug.Init()
			workingDir, _ := os.Getwd()
			cfg, err := config.LoadWithInstance(resolvedCfg, workingDir)
			if err != nil {
				return fmt.Errorf("loading config: %w", err)
			}
			if persistWarnings, _, err := mcp.PersistUserClaudeServers(cfg); err != nil {
				return fmt.Errorf("persisting Claude MCP servers: %w", err)
			} else {
				for _, w := range persistWarnings {
					fmt.Fprintln(os.Stderr, "warning:", w)
				}
			}

			ready := serveReady{
				Type:       serveType,
				PID:        os.Getpid(),
				Version:    version.Version,
				Workspace:  workingDir,
				ConfigPath: resolvedCfg,
				FirstRun:   cfg.FirstRun,
			}
			if !cfg.ActiveEndpointUsable() {
				debug.Log("serve", "no usable provider; starting in setup mode (config %s)", resolvedCfg)
				return runServeSetup(cfg, ready, readyFile, nil)
			}

			ready.Configured = true
			serveReadyFile = readyFile
			serveReadyHook = serveHandshakeHook(ready, readyFile)
			return runDaemon(cfg, resolvedCfg, false, false, resumeID, false, true, false, false, false, false)
		},
	}

	cmd.Flags().StringVar(&readyFile, "ready-file", "", "write the JSON handshake to this file once the API is listening")
	cmd.Flags().StringVar(&resumeID, "resume", "", "resume a previous session by ID (full mode only)")
	_ = cmd.MarkFlagFilename("ready-file", "json")
	return cmd
}

// runServeSetup hosts the API without an agent. The selected provider is
// missing or unusable, so there is nothing to chat with yet; only the
// configuration surface matters. The config writes go through the regular
// handlers (SaveScoped, secret fields into keys.env), which is what makes a
// frontend-driven onboarding indistinguishable from `ggcode onboard` for
// every other ggcode entrypoint reading the same files.
func runServeSetup(cfg *config.Config, ready serveReady, readyFile string, stop <-chan struct{}) error {
	srv := webui.NewServer(cfg)
	addr, err := srv.Start("127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("starting setup API: %w", err)
	}
	defer srv.Close()

	ready.Addr, ready.URL, ready.Token = addr, "http://"+addr, srv.Token()
	ready.Configured = false

	srv.SetStatusFn(func() webui.RuntimeStatus {
		return webui.RuntimeStatus{
			PID:            os.Getpid(),
			Workspace:      ready.Workspace,
			PermissionMode: "setup",
			Vendor:         cfg.Vendor,
			Endpoint:       cfg.Endpoint,
			Model:          cfg.Model,
			Language:       cfg.Language,
		}
	})
	// The WebUI's restart request has no TUI to re-exec here: hand the
	// decision back to the frontend through the exit code.
	srv.SetRestartFn(func() { os.Exit(serveExitRestartRequested) })

	if err := announceServeReady(ready, readyFile); err != nil {
		return err
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	if stop == nil {
		<-sigCh
		return nil
	}
	select {
	case <-sigCh:
	case <-stop:
	}
	return nil
}

// announceServeReady prints the handshake on stdout and mirrors it to the
// ready file. stdout is the scriptable channel; the file is what a parent
// process reads, immune to anything else a library might print.
func announceServeReady(ready serveReady, readyFile string) error {
	if ready.URL == "" && ready.Addr != "" {
		ready.URL = "http://" + ready.Addr
	}
	line, err := json.Marshal(ready)
	if err != nil {
		return fmt.Errorf("encoding handshake: %w", err)
	}
	fmt.Println(string(line))
	if readyFile == "" {
		return nil
	}
	return writeServeReadyFile(readyFile, line)
}

// writeServeReadyFile publishes the handshake atomically: the token inside
// must never be observed half-written, and must not be readable by other
// users.
func writeServeReadyFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating ready-file dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".ggcode-ready-*")
	if err != nil {
		return fmt.Errorf("creating ready file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("writing ready file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing ready file: %w", err)
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return fmt.Errorf("chmod ready file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("publishing ready file: %w", err)
	}
	return nil
}
