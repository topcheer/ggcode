package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/topcheer/ggcode/internal/acp"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/config"
)

func newACPCommand(cfgFile *string) *cobra.Command {
	var acpVendor string
	var acpEndpoint string
	var acpModel string

	cmd := &cobra.Command{
		Use:   "acp",
		Short: "Start ggcode as an ACP agent (stdio JSON-RPC)",
		Long: "Start ggcode in Agent Client Protocol mode, communicating via stdin/stdout JSON-RPC 2.0.\n" +
			"All log output goes to stderr; stdout is reserved exclusively for JSON-RPC messages.\n\n" +
			"Multiple instances can run simultaneously — each IDE window starts its own process.\n" +
			"Use --config to specify per-workspace configuration files.",
		RunE: func(cmd *cobra.Command, args []string) error {

			resolvedCfg := *cfgFile
			if resolvedCfg == "" {
				path, err := resolveConfigFilePath()
				if err != nil {
					return fmt.Errorf("resolving config path: %w", err)
				}
				resolvedCfg = path
			}

			cfg, err := config.Load(resolvedCfg)
			if err != nil {
				return fmt.Errorf("loading config: %w", err)
			}

			if acpVendor != "" {
				cfg.Vendor = acpVendor
			}
			if acpEndpoint != "" {
				cfg.Endpoint = acpEndpoint
			}
			if acpModel != "" {
				cfg.Model = acpModel
			}

			_, prov, err := agentruntime.ResolveCurrentSelection(cfg)
			if err != nil {
				return fmt.Errorf("resolving endpoint: %w", err)
			}

			workingDir, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("resolving working directory: %w", err)
			}

			// The tools' own policy is the application's interactive one for
			// this directory, as in the TUI: configured rules and expanded
			// allowed dirs. Per-call decisions come from the session's policy
			// (see acp.NewAgentLoop); this one is what a tool consults
			// directly, such as its path checks.
			policy := agentruntime.BuildInteractivePermissionPolicy(cfg, workingDir, false)
			// An ACP process runs on the application's runtime core: the same
			// tools, the MCP servers of its configuration, plugins, memory
			// stores and skills the interactive app starts with. It only stays
			// out of the session-index host election - one agent process serves
			// one editor window and goes away with it - and keeps the project
			// sections of its prompts current, as the interactive app does.
			core, err := agentruntime.BuildInteractiveRuntimeCore(cfg, workingDir, policy, agentruntime.WithoutSessionIndexHost())
			if err != nil {
				return fmt.Errorf("building runtime: %w", err)
			}
			core.StartBackgroundServices()
			defer core.Close()
			agentruntime.InitGlobalSectionCollector(workingDir)
			defer agentruntime.StopGlobalSectionCollector()

			transport := acp.NewTransport(os.Stdin, os.Stdout)
			handler := acp.NewHandler(cfg, core.Registry, transport, prov)
			handler.SetRuntime(core, workingDir)

			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()

			// SIGTERM/SIGINT cancels ctx and Run returns at once: it does not sit
			// in the read on stdin (see Transport.Messages).
			runErr := handler.Run(ctx)
			if jm := core.Registry.JobManager(); jm != nil {
				jm.ShutdownAll(2 * time.Second)
			}
			return runErr
		},
	}

	cmd.Flags().StringVar(&acpVendor, "vendor", "", "override vendor (e.g., openai, anthropic)")
	cmd.Flags().StringVar(&acpEndpoint, "endpoint", "", "override endpoint name")
	cmd.Flags().StringVar(&acpModel, "model", "", "override model name")

	return cmd
}
