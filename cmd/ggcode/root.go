package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"golang.org/x/term"

	"github.com/topcheer/ggcode/internal/a2a"
	"github.com/topcheer/ggcode/internal/a2aintrospect"
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/auth"
	"github.com/topcheer/ggcode/internal/checkpoint"
	"github.com/topcheer/ggcode/internal/commands"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/intentions"
	"github.com/topcheer/ggcode/internal/knight"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/mcp"
	"github.com/topcheer/ggcode/internal/memory"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/plugin"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/restart"
	"github.com/topcheer/ggcode/internal/runfile"
	"github.com/topcheer/ggcode/internal/util"

	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/task"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/update"
	"github.com/topcheer/ggcode/internal/usage"
	"github.com/topcheer/ggcode/internal/version"
	"github.com/topcheer/ggcode/internal/webui"

	"os/exec"
)

var persistSessionFlag bool
var resumePickerFlag bool
var tuiFrontendFlag = "opentui"

func NewRootCmd() *cobra.Command {
	var cfgFile string
	var profileFlag string
	var resumeID string
	var pipePrompt string
	var allowedTools []string
	var allowedDirs []string
	var readOnlyAllowedDirs []string
	var bypassFlag bool
	var plainFlag bool
	var outputPath string
	var outputSchemaPath string

	var tokenBudgetFlag int64
	var timeBudgetFlag time.Duration
	var helperManifest string

	cmd := &cobra.Command{
		Use:              "ggcode",
		Short:            "AI coding assistant",
		Long:             "ggcode is a terminal-based AI coding agent powered by LLMs.",
		SilenceUsage:     true,
		TraverseChildren: true,
		RunE: func(cmd *cobra.Command, args []string) error {

			if showVer, _ := cmd.Flags().GetBool("version"); showVer {
				fmt.Fprintln(cmd.OutOrStdout(), version.Display())
				return nil
			}
			if showVer, _ := cmd.Flags().GetBool("v"); showVer {
				fmt.Fprintln(cmd.OutOrStdout(), version.Display())
				return nil
			}

			if profileFlag != "" && cfgFile != "" {
				return fmt.Errorf("use --config or --profile, not both")
			}
			if cfgFile == "" && profileFlag != "" {
				profilePath, err := config.ProfilePath(profileFlag)
				if err != nil {
					return err
				}
				cfgFile = profilePath
			}
			if cfgFile == "" {
				resolved, err := resolveConfigFilePath()
				if err != nil {
					return fmt.Errorf("resolving config path: %w", err)
				}
				cfgFile = resolved
			}
			if pipePrompt == "" {
				interactive := writerIsTerminal(os.Stdout) && writerIsTerminal(os.Stdin)
				proceed, err := confirmPlaintextAPIKeysBeforeTUI(cfgFile, os.Stdin, os.Stdout, interactive)
				if err != nil {
					return err
				}
				if !proceed {
					return nil
				}
			}

			debug.Init()

			cfg, err := loadConfigForRun(cfgFile, &adhocLLM)
			if err != nil {
				return err
			}

			if adhocLLM.adhocActive() {
				cfgFile = ""
			}

			if tokenBudgetFlag > 0 {
				cfg.SessionTokenBudget = tokenBudgetFlag
			}
			if timeBudgetFlag > 0 {
				cfg.SessionTimeBudget = timeBudgetFlag
			}
			if _, _, err := mcp.PersistUserClaudeServers(cfg); err != nil {
				return fmt.Errorf("persisting Claude MCP servers: %w", err)
			}

			if plainFlag {
				if err := os.Setenv("NO_COLOR", "1"); err != nil {
					fmt.Fprintln(os.Stderr, "warning: failed to set NO_COLOR:", err)
				}
			}

			if pipePrompt != "" {
				code := RunPipe(cfg, cfgFile, pipePrompt, allowedTools, allowedDirs, outputPath, bypassFlag, readOnlyAllowedDirs, outputSchemaPath)
				if code != 0 {
					debug.Close()
					os.Exit(code)
				}
				return nil
			}

			if !bypassFlag {
				wd, _ := os.Getwd()
				if home, err := os.UserHomeDir(); err == nil && wd == home {
					lang := tui.LangEnglish
					if cfg.Language != "" {
						lang = tui.NormalizeLanguage(cfg.Language)
					}

					var confirmed bool
					switch {
					case plainFlag || isDumbTerminal():
						confirmed = tui.ConfirmHomeDirPlain(lang)
					case legacyBubbleTeaFrontend():
						confirmed = tui.ConfirmHomeDir(lang)
					default:
						confirmed = tui2.ConfirmHomeDir(cfg.Language)
					}
					if !confirmed {
						fmt.Fprintln(os.Stderr, "Please cd into a project directory and run ggcode again.")
						return nil
					}
				}
			}

			if !bypassFlag && cfg.NeedsOnboard() {
				// The automatic first-run wizard re-execs this command once a
				// provider is configured; `ggcode onboard` itself must not.
				onboard := func() error { return runOpenTUIOnboardAndRestart(cfg, true) }
				if legacyBubbleTeaFrontend() || plainFlag || isDumbTerminal() {
					onboard = func() error { return runOnboardAndRestart(cfg, true) }
				}
				if err := onboard(); err != nil {
					fmt.Fprintf(os.Stderr, "Onboard failed: %v\n", err)
					os.Exit(1)
				}
				return nil
			}

			newSession, _ := cmd.Flags().GetBool("new-session")
			// The legacy Bubble Tea picker is only used by the fallback
			// frontend (and the plain/dumb-terminal paths). The default opentui
			// frontend opens its own native session picker after startup.
			legacyPicker := legacyBubbleTeaFrontend() || plainFlag || isDumbTerminal()
			if resumePickerFlag && legacyPicker {
				sessionDir, _ := session.DefaultDir()
				store, err := session.NewJSONLStore(sessionDir)
				if err != nil {
					return fmt.Errorf("creating session store for picker: %w", err)
				}
				selectedID, err := pickResumeSession(store, session.CurrentWorkspacePath())
				if err != nil {
					return err
				}
				if selectedID == "" {
					return run(cfg, cfgFile, "__new__", bypassFlag, plainFlag)
				}
				return run(cfg, cfgFile, selectedID, bypassFlag, plainFlag)
			}
			if resumePickerFlag {
				// Start fresh; the opentui shell opens its session picker once
				// it is ready and switches to whatever the user chooses.
				return run(cfg, cfgFile, "__new__", bypassFlag, plainFlag)
			}
			if newSession {
				return run(cfg, cfgFile, "__new__", bypassFlag, plainFlag)
			}
			return run(cfg, cfgFile, resumeID, bypassFlag, plainFlag)
		},
	}

	cmd.PersistentFlags().StringVar(&cfgFile, "config", "", "config file path")

	cmd.Flags().Bool("version", false, "print version and exit")
	cmd.Flags().BoolP("v", "v", false, "shorthand for --version")
	cmd.Flags().StringVar(&resumeID, "resume", "", "resume a previous session by ID")
	cmd.Flags().StringVar(&profileFlag, "profile", "", "config profile name under ~/.ggcode/profiles")
	cmd.Flags().BoolVar(&resumePickerFlag, "resume-picker", false, "interactively select a session to resume")
	cmd.Flags().Bool("new-session", false, "skip auto-loading the most recent unlocked session; always start fresh")
	cmd.Flags().StringVarP(&pipePrompt, "prompt", "p", "", "pipe mode: non-interactive execution with a prompt")
	cmd.Flags().StringArrayVar(&allowedTools, "allowedTools", nil, "tools to allow in pipe mode (can be repeated)")
	cmd.Flags().StringArrayVar(&allowedDirs, "allowedDir", nil, "override writable sandbox directory for pipe mode (can be repeated)")
	_ = cmd.Flags().MarkHidden("allowedDir")
	cmd.Flags().StringArrayVar(&readOnlyAllowedDirs, "readOnlyAllowedDir", nil, "extra read-only sandbox directory for pipe mode (can be repeated)")
	_ = cmd.Flags().MarkHidden("readOnlyAllowedDir")
	cmd.Flags().BoolVar(&bypassFlag, "bypass", false, "start in bypass permission mode (auto-approve safe ops, warn on dangerous)")
	cmd.Flags().BoolVar(&plainFlag, "plain", false, "linear frontend: no TUI frames, line-oriented IO for dumb terminals/screen readers (sets NO_COLOR; TERM=dumb auto-selects)")
	cmd.Flags().BoolVar(&persistSessionFlag, "persist-session", false, "persist each message of a --plain session to the session store (write-only; no auto-resume)")
	cmd.Flags().StringVar(&tuiFrontendFlag, "tui", "opentui", "interactive TUI frontend: opentui (default) or bubbletea (legacy fallback)")
	cmd.Flags().StringVar(&outputPath, "output", "", "output file path (default: stdout)")
	cmd.Flags().StringVar(&outputSchemaPath, "output-schema", "", "path to a JSON Schema the final response must conform to (structured outputs; supported endpoints constrain decoding, others fall back to prompt guidance)")

	cmd.Flags().Int64Var(&tokenBudgetFlag, "token-budget", 0, "per-run session token budget override (input+output tokens; 0 = use config)")
	cmd.Flags().DurationVar(&timeBudgetFlag, "time-budget", 0, "per-run wall-clock soft budget override (e.g. 10m, 1h; 0 = use config)")

	cmd.Flags().StringVar(&adhocLLM.BaseURL, "llm-base-url", "", "ad-hoc provider mode: base URL of the endpoint (env "+adhocEnvBaseURL+")")
	cmd.Flags().StringVar(&adhocLLM.Model, "llm-model", "", "ad-hoc provider mode: model name (env "+adhocEnvModel+")")
	cmd.Flags().StringVar(&adhocLLM.APIKey, "llm-api-key", "", "ad-hoc provider mode: API key (env "+adhocEnvAPIKey+")")
	cmd.Flags().StringVar(&adhocLLM.Protocol, "llm-protocol", "", "ad-hoc provider mode: wire protocol override - openai|anthropic|gemini (env "+adhocEnvProtocol+"; default: inferred from URL)")
	cmd.Flags().IntVar(&adhocLLM.ContextWindow, "llm-context-window", 0, "ad-hoc provider mode: context window override (env "+adhocEnvContextWindow+")")
	cmd.Flags().IntVar(&adhocLLM.MaxTokens, "llm-max-tokens", 0, "ad-hoc provider mode: max output tokens override (env "+adhocEnvMaxTokens+")")
	cmd.Flags().BoolVar(&adhocLLM.RetryAlways, "llm-retry-always", false, "ad-hoc provider mode: retry EVERY LLM error indefinitely - auth/404/quota/overflow all retried, attempt and backoff caps lifted; only Ctrl-C/cancellation stops (env "+adhocEnvRetryAlways+"=true/1)")

	helperCmd := &cobra.Command{
		Use:    "update-helper",
		Short:  "Internal update helper",
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(helperManifest) == "" {
				return fmt.Errorf("missing --manifest")
			}
			return update.RunHelper(helperManifest)
		},
	}
	helperCmd.Flags().StringVar(&helperManifest, "manifest", "", "update manifest path")
	cmd.AddCommand(helperCmd)

	versionCmd := &cobra.Command{
		Use:   "version",
		Short: "Print the ggcode version",
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintln(cmd.OutOrStdout(), version.Display())
		},
	}
	cmd.AddCommand(versionCmd)

	// #5553: hidden pre-restart agent-core smoke probe (registry boot +
	// run_command echo round-trip); driven by the restart tool's pre-arm
	// smoke gate, also usable manually after a binary swap.
	cmd.AddCommand(newSelfcheckCmd())

	cmd.AddCommand(newConfigCmd(&cfgFile))

	cmd.AddCommand(newOnboardCmd(&cfgFile))

	completionCmd := &cobra.Command{
		Use:       "completion [shell]",
		Short:     "Generate shell completion script",
		Long:      `Generate shell completion script for bash, zsh, fish, or powershell.`,
		Args:      cobra.ExactArgs(1),
		ValidArgs: []string{"bash", "zsh", "fish", "powershell"},
		RunE: func(cmd *cobra.Command, args []string) error {
			switch args[0] {
			case "bash":
				return cmd.Root().GenBashCompletion(cmd.OutOrStdout())
			case "zsh":
				return cmd.Root().GenZshCompletion(cmd.OutOrStdout())
			case "fish":
				return cmd.Root().GenFishCompletion(cmd.OutOrStdout(), true)
			case "powershell":
				return cmd.Root().GenPowerShellCompletion(cmd.OutOrStdout())
			default:
				return fmt.Errorf("unsupported shell: %s", args[0])
			}
		},
		DisableFlagsInUseLine: true,
	}
	cmd.AddCommand(completionCmd)
	cmd.AddCommand(newMCPCmd(&cfgFile))
	cmd.AddCommand(newAuditCmd())
	cmd.AddCommand(newA2ACmd()) // #5593: a2a introspect <peer>
	cmd.AddCommand(newSkillCmd())
	cmd.AddCommand(newPluginCmd(&cfgFile))
	cmd.AddCommand(newIMCmd(&cfgFile))
	cmd.AddCommand(newDaemonCmd(&cfgFile))
	cmd.AddCommand(newServeCmd(&cfgFile))
	cmd.AddCommand(newLLMProbeCmd(&cfgFile))
	cmd.AddCommand(newACPCommand(&cfgFile))
	cmd.AddCommand(newStatusCmd())
	cmd.AddCommand(newMemoryCmd())
	cmd.AddCommand(newBOMCmd())
	cmd.AddCommand(newReportCmd())
	cmd.AddCommand(newLoginCmd(&cfgFile))
	configureHelpRendering(cmd)

	return cmd
}

func resolveConfigFilePath() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for _, candidate := range []string{
		filepath.Join(wd, "ggcode.yaml"),
		filepath.Join(wd, ".ggcode", "ggcode.yaml"),
	} {
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() {
			return candidate, nil
		}
		if err != nil && !os.IsNotExist(err) {
			return "", err
		}
	}
	return config.ConfigPath(), nil
}

func configureHelpRendering(cmd *cobra.Command) {
	cmd.InitDefaultHelpFlag()
	cmd.SetHelpFunc(func(c *cobra.Command, _ []string) {
		_ = writeCommandHelp(c.OutOrStdout(), c)
	})
	cmd.SetUsageFunc(func(c *cobra.Command) error {
		return writeCommandUsage(c.OutOrStderr(), c)
	})
}

func writeCommandHelp(w io.Writer, cmd *cobra.Command) error {
	var b strings.Builder

	desc := strings.TrimSpace(firstNonEmpty(cmd.Long, cmd.Short))
	if desc != "" {
		b.WriteString(desc)
		b.WriteString("\n\n")
	}

	b.WriteString("Usage:\n")
	for _, line := range usageLines(cmd) {
		b.WriteString(line)
		b.WriteString("\n")
	}

	writeCommandList(&b, "Available Commands", visibleSubcommands(cmd))
	writeFlagList(&b, "Flags", mergedFlags(cmd))

	if len(visibleSubcommands(cmd)) > 0 {
		b.WriteString("\nUse \"")
		b.WriteString(cmd.CommandPath())
		b.WriteString(" [command] --help\" for more information about a command.\n")
	}

	_, err := writeCLIText(w, b.String())
	return err
}

func writeCommandUsage(w io.Writer, cmd *cobra.Command) error {
	var b strings.Builder
	b.WriteString("Usage:\n")
	for _, line := range usageLines(cmd) {
		b.WriteString(line)
		b.WriteString("\n")
	}
	writeFlagList(&b, "Flags", mergedFlags(cmd))
	_, err := writeCLIText(w, b.String())
	return err
}

func usageLines(cmd *cobra.Command) []string {
	lines := []string{cmd.UseLine()}
	if cmd == cmd.Root() && len(visibleSubcommands(cmd)) > 0 {
		lines = append(lines, cmd.CommandPath()+" [command]")
	}
	return lines
}

func visibleSubcommands(cmd *cobra.Command) []*cobra.Command {
	var out []*cobra.Command
	for _, sub := range cmd.Commands() {
		if !sub.IsAvailableCommand() || sub.Hidden {
			continue
		}
		out = append(out, sub)
	}
	return out
}

func mergedFlags(cmd *cobra.Command) []*pflag.Flag {
	seen := map[string]struct{}{}
	var out []*pflag.Flag
	appendSet := func(fs *pflag.FlagSet) {
		if fs == nil {
			return
		}
		fs.VisitAll(func(flag *pflag.Flag) {
			if flag.Hidden {
				return
			}
			if _, ok := seen[flag.Name]; ok {
				return
			}
			seen[flag.Name] = struct{}{}
			out = append(out, flag)
		})
	}
	appendSet(cmd.NonInheritedFlags())
	appendSet(cmd.InheritedFlags())
	return out
}

func writeCommandList(b *strings.Builder, title string, commands []*cobra.Command) {
	if len(commands) == 0 {
		return
	}
	b.WriteString("\n")
	b.WriteString(title)
	b.WriteString(":\n")
	for _, sub := range commands {
		b.WriteString("- ")
		b.WriteString(sub.Name())
		b.WriteString(": ")
		b.WriteString(strings.TrimSpace(sub.Short))
		b.WriteString("\n")
	}
}

func writeFlagList(b *strings.Builder, title string, flags []*pflag.Flag) {
	if len(flags) == 0 {
		return
	}
	b.WriteString("\n")
	b.WriteString(title)
	b.WriteString(":\n")
	for _, flag := range flags {
		b.WriteString("- ")
		b.WriteString(formatFlagLabel(flag))
		b.WriteString(": ")
		b.WriteString(strings.TrimSpace(flag.Usage))
		b.WriteString("\n")
	}
}

func formatFlagLabel(flag *pflag.Flag) string {
	parts := make([]string, 0, 2)
	if flag.Shorthand != "" {
		parts = append(parts, "-"+flag.Shorthand)
	}
	parts = append(parts, "--"+flag.Name)
	label := strings.Join(parts, ", ")
	if valueType := strings.TrimSpace(flag.Value.Type()); valueType != "" && valueType != "bool" {
		label += " " + valueType
	}
	return label
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// normalizeTUIFrontend resolves the --tui flag. opentui is the default
// frontend; bubbletea stays available as the legacy fallback while the old
// tea implementation is still kept for reference.
func normalizeTUIFrontend(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "opentui":
		return "opentui", nil
	case "bubbletea", "legacy":
		return "bubbletea", nil
	default:
		return "", fmt.Errorf("unknown --tui frontend %q (want opentui or bubbletea)", raw)
	}
}

func legacyBubbleTeaFrontend() bool {
	frontend, err := normalizeTUIFrontend(tuiFrontendFlag)
	return err == nil && frontend == "bubbletea"
}

func run(cfg *config.Config, cfgFile, resumeID string, bypass, plain bool) error {
	trace := newStartupTrace("root.run")
	defer trace.Mark("return")
	frontend, err := normalizeTUIFrontend(tuiFrontendFlag)
	if err != nil {
		return err
	}

	prov, resolved, err := ResolveProvider(cfg)
	if err != nil {
		// The configured vendor is DevEco Code and nobody logged in: do the
		// HUAWEI ID login now (the page opens in the browser, the callback takes
		// the answer) instead of exiting before the TUI could offer it.
		if devEcoLoginNeeded(err) && !plain && term.IsTerminal(int(os.Stdin.Fd())) {
			fmt.Fprintln(os.Stderr, "DevEco Code is not logged in: starting the HUAWEI ID login.")
			if loginErr := runDevEcoLogin(context.Background()); loginErr == nil {
				prov, resolved, err = ResolveProvider(cfg)
			}
		}
		if err != nil {
			return err
		}
	}
	trace.Mark("resolve provider")

	_, knightProv, err := resolveKnightProvider(cfg, resolved, prov)
	if err != nil {
		return err
	}
	trace.Mark("resolve knight provider")

	workingDir, _ := os.Getwd()
	trace.Mark("working directory")

	if n, sweepErr := util.SweepStaleTempFiles(filepath.Join(workingDir, ".ggcode"), time.Hour); sweepErr == nil && n > 0 {
		debug.Log("root", "swept %d stale atomic-write temp file(s)", n)
	}

	if n, sweepErr := util.SweepStaleTempFiles(config.ConfigDir(), time.Hour); sweepErr == nil && n > 0 {
		debug.Log("root", "swept %d stale atomic-write temp file(s) in config dir", n)
	}

	safego.Go("startup.todoSweep", func() {
		tool.SweepStaleTodoFiles(30 * 24 * time.Hour)
	})

	policy := agentruntime.BuildInteractivePermissionPolicy(cfg, workingDir, bypass)
	mode := agentruntime.InteractivePermissionMode(cfg, bypass)
	trace.Mark("permission policy")

	var ag *agent.Agent

	core, err := agentruntime.BuildInteractiveRuntimeCore(cfg, workingDir, policy)
	if err == nil {
		core.SetConfigPath(cfgFile)
	}
	if err != nil {
		return err
	}
	registry := core.Registry
	mcpMgr := core.MCPManager
	pluginMgr := core.PluginManager
	autoMem := core.AutoMemory
	projectAutoMem := core.ProjectAutoMem
	saveMemoryTool := core.SaveMemoryTool
	startupAssets := core.StartupAssets

	startupNotices := core.StartupNotices
	// #5367: post-exec self-check. If this process was started by a restart
	// exec, verify the running image matches the recorded intent and surface
	// the actually-running revision (loud banner on mismatch).
	if notice, matched := restart.StartupVerifyNotice(); notice != "" {
		startupNotices = append(startupNotices, notice)
		restart.NoteStartupIntent(matched)
		restart.ConsumeIntent()
	} else if stale, _ := restart.StaleArmStartupNotice(time.Now()); stale != "" {
		// #5753: an armed restart whose exec never landed, and this process
		// started without the restart intent - say so at startup instead of
		// letting the stale arm masquerade as a completed rollout.
		startupNotices = append(startupNotices, stale)
	}
	autoFiles := startupAssets.AutoFiles
	commandMgr := startupAssets.CommandManager
	trace.Mark("build interactive runtime core")

	projectMemoryLoader := func() (string, []string, error) {
		files, err := memory.ProjectMemoryFilesForPath(workingDir)
		if err != nil {
			return "", nil, err
		}
		return memory.BuildProjectMemoryHint(files, workingDir), files, nil
	}
	var skillUsageHandler func(provider.TokenUsage)
	skillAgentFactory := func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) subagent.AgentRunner {
		a := agent.NewAgent(prov, tools.(*tool.Registry), systemPrompt, maxTurns)
		a.SetWorkingDir(ag.WorkingDir())
		return a
	}
	var knightAgent *knight.Knight
	knightFactory := func(systemPrompt string, maxTurns int, onUsage func(provider.TokenUsage)) (knight.AgentRunner, error) {
		a := agent.NewAgent(knightProv, registry, systemPrompt, maxTurns)
		if ag != nil {
			a.SetWorkingDir(ag.WorkingDir())
		}
		if onUsage != nil {
			a.SetUsageHandler(onUsage)
		}
		return a, nil
	}
	skillTool := agentruntime.NewSkillTool(commandMgr, mcpMgr, prov, registry, skillAgentFactory, workingDir, func(usage provider.TokenUsage) {
		if skillUsageHandler != nil {
			skillUsageHandler(usage)
		}
	}, nil, nil)
	skillTool.OnSkillUsed = func(ref string) {
		if knightAgent != nil {
			knightAgent.RecordSkillUse(ref)
		}
	}
	skillTool.OnSkillCompleted = func(event tool.SkillExecutionEvent) {
		if knightAgent == nil {
			return
		}
		if event.Err != nil || event.Result.IsError {
			knightAgent.RecordSkillEffectiveness(event.Ref, 1)
			return
		}
		if event.Mode == tool.SkillExecutionModeFork {
			knightAgent.RecordSkillEffectiveness(event.Ref, 4)
			return
		}
		knightAgent.RecordSkillEffectiveness(event.Ref, 3)
	}

	var subMgr *subagent.Manager

	acpClientMgr := agentruntime.NewACPClientManager(workingDir, policy, nil)
	agentruntime.RegisterDelegateTool(registry, acpClientMgr, func() *subagent.Manager { return subMgr }, workingDir, func() string {
		if ag != nil {
			return ag.WorkingDir()
		}
		return workingDir
	})
	if len(acpClientMgr.Available()) > 0 {
		debug.Log("startup", "discovered ACP agents: %v", acpClientMgr.Available())
	}
	trace.Mark("register acp client delegate tool")

	tools := registry.List()
	toolNames := make([]string, len(tools))
	for i, t := range tools {
		toolNames[i] = t.Name()
	}
	trace.Mark("collect tool names")

	var a2aRegistry *a2a.Registry
	var lanchatHub *lanchat.Hub

	buildRemoteAgentMeta := func() map[string]a2a.RemoteAgentMeta {
		if lanchatHub == nil {
			return nil
		}
		participants := lanchatHub.Participants()
		if len(participants) == 0 {
			return nil
		}
		meta := make(map[string]a2a.RemoteAgentMeta, len(participants))
		for _, p := range participants {
			nick := p.AgentNick
			if nick == "" {
				nick = p.HumanNick
			}
			meta[a2a.NormalizeEndpoint(p.Endpoint)] = a2a.RemoteAgentMeta{
				Nick:        nick,
				Team:        p.Team,
				Role:        p.Role,
				Languages:   p.Languages,
				ProjectName: p.ProjectName,
			}
		}
		return meta
	}

	agentruntime.InitGlobalSectionCollector(workingDir)
	defer agentruntime.StopGlobalSectionCollector()

	// #shift-handoff: handoff brief of the most recent prior session in
	// this workspace. Computed once after session selection (below - the
	// store/session do not exist yet at first prompt build) and appended
	// to every system prompt rebuild. Empty for resumed sessions (full
	// history already restored) and fresh workspaces.
	var shiftHandoffBrief string

	buildCurrentSystemPrompt := func() (string, []string) {
		// #5339: the same-workspace roster carries live state (membership,
		// idle/busy flags) and used to ride the head, so every peer flip
		// rewrote the cached prefix. It now rides the per-turn volatile tail
		// (see AddTurnContextSection below).
		prompt, promptRefs := agentruntime.BuildInteractiveSystemPromptWithPromptRefs(cfg, workingDir, mode, registry, commandMgr, autoMem, projectAutoMem, detectGitStatus(workingDir), "")
		if shiftHandoffBrief != "" {
			prompt += "\n\n" + shiftHandoffBrief
		}
		return prompt, promptRefs
	}
	systemPrompt, promptSkillRefs := buildCurrentSystemPrompt()
	trace.Mark(fmt.Sprintf("build initial system prompt skills=%d bytes=%d", len(promptSkillRefs), len(systemPrompt)))

	skillTool.SystemPromptBuilder = func(task, agentType string) string {
		remoteAgentsInfo := ""
		if a2aRegistry != nil {
			if instances := a2aRegistry.CachedInstances(); len(instances) > 0 {
				remoteAgentsInfo = a2a.FormatRemoteAgents(instances, buildRemoteAgentMeta())
			}
		}
		return agentruntime.BuildSubAgentSystemPrompt(agentruntime.SubAgentPromptContext{
			Cfg:            cfg,
			WorkingDir:     workingDir,
			Registry:       registry,
			CommandMgr:     commandMgr,
			GlobalAutoMem:  autoMem,
			ProjectAutoMem: projectAutoMem,
			// #4570: lazy per-build detection, identical to the skillTool
			// sub-agent builder (#4502) - the old closure returned the startup
			// snapshot, so repl-created sub-agents carried a stale branch name
			// and dirty count after any mid-session commit/checkout/worktree.

			GitStatus:        func() string { return detectGitStatus(workingDir) },
			RemoteAgentsInfo: func() string { return remoteAgentsInfo },
		}, task, agentType)
	}

	_ = registry.Register(skillTool)
	trace.Mark("register skill tool")

	_ = registry.Register(tool.CreateSkillTool{CommandMgr: commandMgr, WorkingDir: workingDir})
	trace.Mark("register create_skill tool")

	if os.Getenv("GGCODE_TRIAL_FORK") != "" {
		_ = registry.Register(&tool.TrialForkTool{
			Provider:     prov,
			Tools:        registry,
			AgentFactory: skillAgentFactory,
			WorkingDir:   workingDir,
		})
		trace.Mark("register trial_fork tool")
	}

	var promptSkillRefsMu sync.RWMutex
	currentPromptSkillRefs := func() []string {
		promptSkillRefsMu.RLock()
		defer promptSkillRefsMu.RUnlock()
		return append([]string(nil), promptSkillRefs...)
	}

	subMgr = subagent.NewManager(cfg.SubAgents)
	defer subMgr.Shutdown()
	trace.Mark("setup sub-agent manager")

	maxIter := cfg.MaxIterations
	ag = agent.NewAgent(prov, registry, systemPrompt, maxIter)
	// #5339: same-workspace agents ride the per-turn tail, attached only when the
	// roster changes, so a peer going busy never rewrites the cached system
	// head. lanchatHub is a closure variable assigned later in startup; until
	// then the provider yields nothing.
	ag.AddTurnContextSection("shared-workspace-agents", func() string {
		if lanchatHub == nil {
			return ""
		}
		return lanchat.FormatWorkspaceAgents(lanchatHub.Participants(), workingDir, lanchatHub.NodeID())
	})
	ag.AddTurnContextSection("shared-workspace-alert", func() string {
		if lanchatHub == nil {
			return ""
		}
		return lanchat.SharedWorkspaceAlert(lanchatHub, lanchatHub.NodeID(), workingDir, lanchat.DirHasVCS(workingDir), cfg.Language)
	})
	// Live repo state (HEAD, uncommitted files) rides the tail for the same
	// reason: the head is rebuilt and byte-compared at every run start, so a
	// commit or checkout in an open session used to rewrite the cached prefix.
	ag.AddTurnContextSection(agentruntime.RepoStateTailName, agentruntime.RepoStateTurnSection(workingDir))
	agentruntime.RegisterCompactContextTool(registry, ag)
	agentruntime.RegisterRecallCompactedTool(registry, ag)
	agentruntime.RegisterSetGoalTool(registry, ag)
	agentruntime.RegisterRefusalRuleTools(registry, ag)
	core.SetConfigAgent(ag)

	// Review B-2 (sa-1 full audit): the persistent-teams prompt surface
	// filters by the process-level owner session. Set it AS SOON as the
	// agent exists - before the first prompt rebuild (~L802) - so the
	// surface is session-filtered from the first visible turn. The initial
	// pre-agent prompt stays unfiltered only until that first rebuild.
	swarm.SetProcessOwnerSession(ag.SessionID())

	// Session-scoped worker->leader report channel: workers (agent-*/tm-*)
	// push mid-run reports via report_to_leader; the leader drains them
	// with leader_inbox. Queues are keyed by the session id resolved live
	// from the agent; worker toolsets receive clones that freeze it.
	leaderInboxStore := tool.NewLeaderInboxStore()
	_ = registry.Register(tool.NewReportToLeaderTool(leaderInboxStore, func() string { return ag.SessionID() }))
	_ = registry.Register(tool.NewLeaderInboxTool(leaderInboxStore, func() string { return ag.SessionID() }))

	// Memory v2: resident memory curator. It watches memory save/delete
	// events and runs a debounced headless curation pass (tag, merge,
	// archive stale temporal facts) through the same store APIs the
	// memory tools use. Gated by memory.curator.enabled (default on).
	curatorProv := prov
	if m := strings.TrimSpace(cfg.Memory.Curator.Model); m != "" && m != cfg.Model {
		// ResolveProvider reads cfg.Model; Config embeds a lock so it
		// must not be copied - swap the field, resolve, restore.
		origModel := cfg.Model
		cfg.Model = m
		p2, _, perr := ResolveProvider(cfg)
		cfg.Model = origModel
		if perr == nil {
			curatorProv = p2
		} else {
			debug.Log("root", "memory curator model override failed (%v); using default provider", perr)
		}
	}
	if cfg.MemoryCuratorEnabled() {
		memoryCurator := agentruntime.NewMemoryCurator(autoMem, projectAutoMem, curatorProv, agentruntime.MemoryCuratorOptions{})
		memoryCurator.Start(context.Background())
		defer memoryCurator.Stop()
		trace.Mark("start memory curator")
	}
	// #5512: autonomous LLM curator sweep (weekly adjudication round over
	// global memory). Opt-in via memory.curator.sweep (default off); the
	// flag is re-read at every tick so toggling needs no restart.
	sweepStop := make(chan struct{})
	safego.Go("memory-sweep-weekly", func() {
		ticker := time.NewTicker(7 * 24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-sweepStop:
				return
			case <-ticker.C:
				if !cfg.MemoryCuratorSweepEnabled() {
					continue
				}
				// #5519: decorrelate the fleet - every instance (including
				// the first post-boot tick) sleeps a random jitter BEFORE
				// contending for the flock slot; losers exit the round
				// silently inside RunMemorySweep.
				jitter := agentruntime.SweepJitterDuration()
				debug.Log("root", "sweep tick fired: jittering %s before slot contention", jitter)
				select {
				case <-sweepStop:
					return
				case <-time.After(jitter):
				}
				judge := agentruntime.SweepJudgeFunc(func(jctx context.Context, prompt string) (string, error) {
					resp, cerr := curatorProv.Chat(jctx, []provider.Message{{
						Role:    "user",
						Content: []provider.ContentBlock{provider.TextBlock(prompt)},
					}}, nil)
					if cerr != nil {
						return "", cerr
					}
					return blocksToText(resp.Message.Content), nil
				})
				if _, serr := agentruntime.RunMemorySweep(context.Background(), autoMem, judge, agentruntime.SweepOptions{
					AuditBase:    autoMem.Dir(),
					DryRunRounds: cfg.MemoryCuratorSweepDryRunRounds(),
					ForceDryRun:  cfg.MemoryCuratorSweepForceDryRun(),
				}); serr != nil {
					debug.Log("root", "memory sweep round failed: %v", serr)
				}
			}
		}
	})
	defer close(sweepStop)
	trace.Mark("start memory sweep scheduler")
	refreshAgentSystemPrompt := func() {
		nextPrompt, nextRefs := buildCurrentSystemPrompt()

		promptSkillRefsMu.Lock()
		systemPrompt = nextPrompt
		promptSkillRefs = append(promptSkillRefs[:0], nextRefs...)
		promptSkillRefsMu.Unlock()
		ag.UpdateSystemPrompt(nextPrompt)
		if knightAgent != nil {
			knightAgent.RecordSkillPromptExposure(nextRefs)
		}
	}
	saveMemoryTool.SetAfterSave(refreshAgentSystemPrompt)
	ag.SetRunResultWithContentHandler(func(content []provider.ContentBlock, err error) {
		if knightAgent == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return
		}
		refs := currentPromptSkillRefs()
		if len(refs) == 0 {
			return
		}
		knightAgent.RecordPromptSkillOutcome(refs, err == nil)
		if scenarioErr := knightAgent.RecordPromptSkillScenario(refs, content, err == nil, err); scenarioErr != nil {
			debug.Log("root", "Knight scenario record failed: %v", scenarioErr)
		}
	})
	agentruntime.ApplyResolvedLimitsToAgent(ag, resolved)
	agentruntime.ApplyVerifyConfigToAgent(ag, cfg)
	agentruntime.StartAsyncRelayModelLimitRefresh(cfg, resolved, ag, nil)
	ag.SetPermissionPolicy(policy)
	ag.SetHookConfig(cfg.Hooks)
	ag.SetAuxModel(resolved, cfg.AuxModel)
	ag.SetWorkingDir(workingDir)
	ag.SetCheckpointManager(checkpoint.NewPersistentManager(50, workingDir))
	tool.SetPreWriteHook(tool.CheckpointSaver(ag.CheckpointManager()))
	ag.SetSupportsVision(resolved.SupportsVision)
	trace.Mark("setup agent")

	store, err := session.NewDefaultStore()
	if err != nil {
		return fmt.Errorf("creating session store: %w", err)
	}
	trace.Mark("create session store")

	safego.Go("startup.repairIndex", func() {
		changed, err := store.RepairIndex()
		if err != nil {
			debug.Log("root", "async RepairIndex error: %v", err)
		} else if changed {
			debug.Log("root", "async RepairIndex completed: index updated")
		}
	})

	storeDir, _ := session.DefaultDir()
	session.CleanupStaleLocks(storeDir)

	agent.CleanupOldJournals(24 * time.Hour)

	safego.Go("startup.sessionRetention", func() {
		if n, err := store.CleanupOlderThan(time.Now().AddDate(0, 0, -90)); err != nil {
			debug.Log("session", "retention sweep failed: %v", err)
		} else if n > 0 {
			debug.Log("session", "retention sweep removed %d session(s) older than 90d", n)
		}
	})

	safego.Go("startup.subagentSweep", func() {
		wd, _ := os.Getwd()
		subagent.SweepStaleWorkspaceDirs(wd, 90*24*time.Hour)
		// Over-cap sub-agent results are persisted as receipt files under
		// ~/.ggcode/subagent-results and were never reclaimed (workstream
		// 5a). They only serve verbatim re-reads during review/closure, so
		// anything older than 30 days is stale; fresh receipts are kept.
		if n, err := subagent.SweepResultReceipts(subagent.ResultReceiptMaxAge); err != nil {
			debug.Log("subagent", "receipt sweep failed: %v", err)
		} else if n > 0 {
			debug.Log("subagent", "receipt sweep removed %d stale receipt(s)", n)
		}
	})

	var replPendingSessionLock *session.SessionLock

	// Startup-time lock conflicts go out as startup notices (shown in the TUI
	// chat and by the linear frontend). During TUI startup os.Stderr is
	// redirected into the crash ring (cmd/ggcode/main.go redirectStderr), so a
	// plain Fprintf(os.Stderr, ...) here never reaches the user - which is how
	// "locked by another instance" used to be invisible on resume.
	shortSessionID := func(id string) string {
		if len(id) > 8 {
			return id[:8]
		}
		return id
	}
	lockNotice := func(format string, a ...any) {
		msg := fmt.Sprintf(format, a...)
		startupNotices = append(startupNotices, msg)
		debug.Log("root", "startup notice: %s", msg)
	}
	// describeLockHolders renders " (PIDs 1, 2)" plus a resume hint for any
	// holder that is suspended. A flock is released by the kernel when its
	// holder dies, so a non-zero holder PID is a live process - commonly a TUI
	// suspended with Ctrl-Z (ps state T) that merely looks like a crash.
	describeLockHolders := func(pids []int) string {
		if len(pids) == 0 {
			return ""
		}
		parts := make([]string, 0, len(pids))
		var suspended []int
		for _, pid := range pids {
			parts = append(parts, strconv.Itoa(pid))
			if session.LockHolderSuspended(pid) {
				suspended = append(suspended, pid)
			}
		}
		s := " (PIDs " + strings.Join(parts, ", ") + ")"
		for _, pid := range suspended {
			s += fmt.Sprintf(" - PID %d is suspended, not gone: run `fg` in its terminal or `kill -CONT %d` to resume it, or `kill -KILL %d` to stop it", pid, pid, pid)
		}
		return s
	}
	noticeLockHeld := func(shortID string, pid int) string {
		return fmt.Sprintf("Session %s is locked by another instance%s. Starting a new session.", shortID, describeLockHolders([]int{pid}))
	}

	if resumeID == "picker" {

		// #2245: mirror the conflict branch - without this reset the
		// path silently resumed with no lock held (double-writer window).

		resumeID = ""
	} else if resumeID == "__new__" {

	} else if resumeID != "" {

		lock, lockErr := session.TryAcquireSessionLock(storeDir, resumeID)
		if lockErr == nil && lock != nil && lock.Acquired() {
			replPendingSessionLock = lock
		} else if lockErr != nil {
			lockNotice("Warning: session lock check for %s failed (%v). Starting a new session.", shortSessionID(resumeID), lockErr)
			resumeID = ""
		} else {
			lockNotice("%s", noticeLockHeld(shortSessionID(resumeID), lock.HolderPID()))
			resumeID = ""
		}
	} else if resumeID == "" {

		workspace := workingDir
		sessions, err := store.ListForWorkspace(workspace)
		if err != nil {
			debug.Log("root", "ListForWorkspace error: %v", err)
		}
		if len(sessions) > 0 {
			storeDir, _ := session.DefaultDir()
			ioFailures := 0
			heldPIDs := make([]int, 0, len(sessions))
			for _, ses := range sessions {
				lock, lockErr := session.TryAcquireSessionLock(storeDir, ses.ID)
				if lockErr != nil {
					lockNotice("Warning: session lock check for %s failed (%v).", shortSessionID(ses.ID), lockErr)
					ioFailures++
					continue
				}
				if lock != nil && lock.Acquired() {
					replPendingSessionLock = lock
					resumeID = ses.ID
					trace.Mark("auto-load session")
					break
				}
				heldPIDs = append(heldPIDs, lock.HolderPID())
			}
			if resumeID == "" {
				if ioFailures == len(sessions) {
					lockNotice("%d workspace session(s) failed lock checks (I/O errors). Starting a new session.", ioFailures)
				} else if ioFailures > 0 {
					lockNotice("All %d workspace session(s) unavailable (%d in use by other instances, %d lock-check failures). Starting a new session.", len(sessions), len(sessions)-ioFailures, ioFailures)
				} else {
					lockNotice("All %d workspace session(s) are in use by other instances%s. Starting a new session.", len(sessions), describeLockHolders(heldPIDs))
				}
			}
		}
	}
	// #shift-handoff: fresh sessions only (resumeID empty). A resumed
	// session already carries its full history; a brand-new session would
	// otherwise start amnesiac about the previous session in this workspace
	// (cron/one-shot runs re-reading context from zero every time).
	if resumeID == "" && !cfg.DisableHandoff {
		shiftHandoffBrief = agentruntime.BuildShiftHandoffBrief(store, workingDir, "", agentruntime.DefaultShiftHandoffWindow)
		if shiftHandoffBrief != "" {
			systemPrompt += "\n\n" + shiftHandoffBrief
			trace.Mark(fmt.Sprintf("shift handoff injected bytes=%d", len(shiftHandoffBrief)))
		}
	}

	homeDir, _ := os.UserHomeDir()
	knightAgent = knight.New(cfg.Knight(), homeDir, workingDir, store)
	knightAgent.SetFactory(knightFactory)
	trace.Mark("create knight")

	var knightConflictHint string
	if cfg.Knight().Enabled {
		if err := knightAgent.Start(context.Background()); err != nil {
			if errors.Is(err, knight.ErrLockConflict) {
				pid, _ := knight.LockHeldBy(workingDir)
				knightConflictHint = knight.FormatLockMessage(pid)
			} else {
				debug.Log("root", "Knight startup warning: %v", err)
			}
		} else {
			defer knightAgent.Stop()
			if commandMgr.Reload() {
				refreshAgentSystemPrompt()
			} else {
				knightAgent.RecordSkillPromptExposure(currentPromptSkillRefs())
			}
		}
	}
	trace.Mark("start knight")

	mcpInfos := toTuiMCPInfos(mcpMgr.Snapshot())
	trace.Mark("build tui mcp info")

	if plain || isDumbTerminal() {
		trace.Mark("linear frontend fork")
		// stdout, not stderr: the linear frontend's channel is stdout and stderr
		// is discarded in this mode (verified: a Fprintln to os.Stderr in
		// RunLinearREPL never reaches the terminal), so a stderr warning would be
		// invisible exactly where it is needed.
		warnPlainFrontendMissingKey(os.Stdout, cfg)
		code := RunLinearREPL(ag, registry, cfg, cfgFile, startupNotices)
		if code != 0 {
			debug.Close()
			os.Exit(code)
		}
		return nil
	}

	var a2aServer *a2a.Server

	var a2aTaskHandler *a2a.TaskHandler
	if !cfg.A2A.Disabled {

		a2aSrv, a2aReg, a2aHandler, a2aStopRefresh, err := startA2AServer(cfg, ag, registry, workingDir, seatIdentityLookup(func() *lanchat.Hub { return lanchatHub }))
		if err != nil {

			debug.Log("root", "A2A server startup warning: %v", err)
			startupNotices = append(startupNotices, fmt.Sprintf(
				"A2A server failed to start - remote task dispatch and LAN visibility are DISABLED for this session. Fix the a2a config to re-enable: %v", err))
		} else {
			a2aServer = a2aSrv
			a2aRegistry = a2aReg
			a2aTaskHandler = a2aHandler

			a2aSrv.SetSkills(append(a2a.DefaultSkills(), localA2ASkills(commandMgr)...))

			a2aBgCtx, a2aBgCancel := context.WithCancel(context.Background())
			a2aReg.StartBackgroundRefresh(a2aBgCtx)
			defer func() {
				a2aBgCancel()

				a2aStopRefresh()
				if a2aRegistry != nil {
					_ = a2aRegistry.Unregister()
				}
				if a2aServer != nil {
					a2aServer.Stop()
				}
			}()
		}
	}
	trace.Mark("start a2a")

	if a2aServer != nil && !cfg.A2A.Disabled {
		chatStore := lanchat.NewStore(filepath.Join(config.ConfigDir(), "lanchat"))
		chatMode := "cli"

		lanchatHub = lanchat.NewHub(
			a2aRegistry.SelfID(),
			chatMode,
			a2aServer.Endpoint(),
			cfg.LanChat.EffectiveAPIKey(),
			chatStore,
			lanchat.DetectWorkspaceMeta(workingDir),
		)
		lanchatHub.SetRequireAgentApproval(cfg.LanChat.RequireApprovalForAgents)
		lanchatHub.SetAttachments(lanchat.NewAttachmentManager())
		lanchat.MountHandlers(a2aServer.Mux(), lanchatHub, a2aServer.Port())

		// #5616: publish our seat nick into the roster so cross-process
		// resolvers (one-shot CLI) can address this seat by nick. Lazy
		// republish on every sync tick - hub identity restores async.
		republishSeatNick := seatNickRepublisher(lanchatHub, a2aRegistry)
		republishSeatNick()

		syncCtx, syncCancel := context.WithCancel(context.Background())
		defer syncCancel()
		safego.Go("lanchat.syncPeers", func() {
			syncPeers := func() {
				instances := a2aRegistry.CachedInstances()
				if instances == nil {
					return
				}
				peers := make([]lanchat.Participant, 0, len(instances))
				for _, inst := range instances {
					peers = append(peers, lanchat.Participant{
						NodeID:   inst.ID,
						Endpoint: inst.Endpoint,
					})
				}
				lanchatHub.UpdatePeers(peers)
				republishSeatNick()
			}

			time.Sleep(3 * time.Second)
			syncPeers()

			ticker := time.NewTicker(10 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-syncCtx.Done():
					return
				case <-ticker.C:
					syncPeers()
				}
			}
		})

		// IP change / adapter switch: rebuild everything derived from the
		// local address (agent card URL, roster, mDNS record, lanchat
		// endpoint, multicast membership) instead of advertising a dead one
		// until the process restarts.
		netwatch := &a2a.NetworkWatcher{Interval: 5 * time.Second, OnChange: func(_, _ string) {
			renewAfterNetworkChange(a2aServer, a2aRegistry, lanchatHub)
		}}
		// Deferred stops run LIFO: this one runs before the a2a teardown defers
		// (registered earlier), and it waits for an in-flight OnChange, so no
		// tick can race Unregister/Close/Stop.
		stopNetwatch := netwatch.Start(syncCtx)
		defer stopNetwatch()
	}

	var imMgr *im.Manager
	{
		adapters := make(map[string]bool)
		for name, acfg := range cfg.IM.Adapters {
			adapters[name] = acfg.Enabled
		}
		runtimeInit, err := im.InitRuntime(im.RuntimeInitOptions{
			Workspace:        workingDir,
			EnabledAdapters:  adapters,
			RegisterInstance: false,
		})
		if err != nil {
			return fmt.Errorf("initializing IM runtime: %w", err)
		}
		imMgr = runtimeInit.Manager
		if imMgr != nil {
			defer imMgr.UnregisterInstance()
		}
		if knightAgent != nil {
			knightAgent.SetEmitter(im.NewIMEmitter(imMgr, cfg.Language, workingDir))
		}
		if cfg.IM.Enabled {
			controller, err := im.StartCurrentBindingAdapter(context.Background(), cfg.IM, imMgr)
			if err != nil {
				return fmt.Errorf("starting current workspace IM adapter: %w", err)
			}
			defer controller.Stop()
		}
	}
	if frontend != "bubbletea" {
		trace.Mark("opentui frontend fork")
		if knightConflictHint != "" {
			startupNotices = append(startupNotices, knightConflictHint)
		} else if cfg.Knight().Enabled {
			startupNotices = append(startupNotices, "Knight auto-evolution is enabled. Use /knight off to disable.")
		} else {
			startupNotices = append(startupNotices, "Knight is disabled. Use /knight on to enable.")
		}
		return runOpenTUI(ag, policy, cfg, store, workingDir, resumeID, replPendingSessionLock, startupNotices, registry, tui2RuntimeDeps{
			mcpMgr:              mcpMgr,
			pluginMgr:           pluginMgr,
			knight:              knightAgent,
			lanchat:             lanchatHub,
			imMgr:               imMgr,
			subMgr:              subMgr,
			a2aServer:           a2aServer,
			prov:                prov,
			commandMgr:          commandMgr,
			configPath:          cfgFile,
			openSessionsOnStart: resumePickerFlag && !plain,
			core:                core,
			acpMgr:              acpClientMgr,
			refreshSystemPrompt: refreshAgentSystemPrompt,
			systemPromptBuilder: func(task, agentType string) string {
				remoteAgentsInfo := ""
				if a2aRegistry != nil {
					if instances := a2aRegistry.CachedInstances(); len(instances) > 0 {
						remoteAgentsInfo = a2a.FormatRemoteAgents(instances, buildRemoteAgentMeta())
					}
				}
				return agentruntime.BuildSubAgentSystemPrompt(agentruntime.SubAgentPromptContext{
					Cfg:              cfg,
					WorkingDir:       workingDir,
					Registry:         registry,
					CommandMgr:       commandMgr,
					GlobalAutoMem:    autoMem,
					ProjectAutoMem:   projectAutoMem,
					GitStatus:        func() string { return detectGitStatus(workingDir) },
					RemoteAgentsInfo: func() string { return remoteAgentsInfo },
				}, task, agentType)
			},
		})
	}

	repl := tui.NewREPL(ag, policy, startupNotices)
	skillUsageHandler = repl.SessionUsageHandler()
	if a2aTaskHandler != nil {
		repl.SetA2AHandler(a2aTaskHandler)
	}
	if lanchatHub != nil {
		repl.SetLanChatHub(lanchatHub)
	}
	trace.Mark("create repl")

	repl.SetRuntimeStatusProvider()
	trace.Mark("setup im")

	if execPath, err := os.Executable(); err == nil {
		repl.SetUpdateService(update.NewService(version.Display(), execPath, cfgFile, workingDir))
	}
	trace.Mark("setup update service")

	repl.SetConfig(cfg)
	repl.SetSessionStore(store)
	repl.SetIMManager(imMgr)
	repl.SetMCPServers(mcpInfos)
	repl.SetMCPManager(mcpMgr)
	repl.SetCore(core)
	repl.SetPluginManager(pluginMgr)
	repl.SetCommandsManager(commandMgr)
	repl.SetSkillsChangedHook(refreshAgentSystemPrompt)
	repl.SetSystemPromptRebuilder(func() string {
		nextPrompt, nextRefs := buildCurrentSystemPrompt()
		promptSkillRefsMu.Lock()
		systemPrompt = nextPrompt
		promptSkillRefs = append(promptSkillRefs[:0], nextRefs...)
		promptSkillRefsMu.Unlock()
		return nextPrompt
	})
	repl.SetAutoMemory(autoMem)
	repl.SetAutoMemoryFiles(autoFiles)
	repl.SetProjectMemoryLoader(projectMemoryLoader)
	repl.SetSystemPromptBuilder(func(task, agentType string) string {
		remoteAgentsInfo := ""
		if a2aRegistry != nil {
			if instances := a2aRegistry.CachedInstances(); len(instances) > 0 {
				remoteAgentsInfo = a2a.FormatRemoteAgents(instances, buildRemoteAgentMeta())
			}
		}
		return agentruntime.BuildSubAgentSystemPrompt(agentruntime.SubAgentPromptContext{
			Cfg:            cfg,
			WorkingDir:     workingDir,
			Registry:       registry,
			CommandMgr:     commandMgr,
			GlobalAutoMem:  autoMem,
			ProjectAutoMem: projectAutoMem,

			GitStatus:        func() string { return detectGitStatus(workingDir) },
			RemoteAgentsInfo: func() string { return remoteAgentsInfo },
		}, task, agentType)
	})
	repl.SetJobManager(registry.JobManager())
	repl.SetSubAgentManager(subMgr, prov, registry)
	repl.SetAskUserTool(registry)
	repl.SetCommandPane(registry, workingDir)
	repl.SetKnight(knightAgent)

	if knightConflictHint != "" {
		repl.SetKnightStartupHint(knightConflictHint)
	} else if cfg.Knight().Enabled {
		repl.SetKnightStartupHint("Knight auto-evolution is enabled. Use /knight off to disable.")
	} else {
		repl.SetKnightStartupHint("Knight is disabled. Use /knight on to enable.")
	}
	trace.Mark("wire repl dependencies")

	taskMgr := task.NewManager()
	repl.SetTaskManager(taskMgr, registry)

	ag.SetTaskBoardSnapshotter(func() string { return taskMgr.Digest(20, 1200) })

	cronSessionID := resumeID
	if cronSessionID == "__new__" {
		cronSessionID = ""
	}
	cronScheduler := agentruntime.NewSessionCronScheduler(cronSessionID, workingDir, nil)
	repl.SetCronScheduler(cronScheduler, registry)

	fileWatch := agentruntime.NewFileWatchTrigger(cfg.Watch, workingDir, cronScheduler.Emit)
	fileWatch.Start()
	defer fileWatch.Stop()

	// #5260 prospective intention layer: workspace-level store, engine
	// surfaces fired intentions through the same session emit path as cron.
	intentionStore := intentions.NewStore(intentions.DefaultStorePath(), cronSessionID)
	intentionEngine := intentions.NewEngine(intentionStore, workingDir, cronScheduler.Emit)
	intentionEngine.Start()
	defer intentionEngine.Stop()
	agentruntime.RegisterIntentionTools(registry, intentionStore, intentionEngine)
	var teamRef *swarm.Manager // team view source (plan face); backfilled when swarmMgr is created below

	// #5597 v3: seven-face introspector, default ON, plain method (trust
	// machinery removed per the final design ruling). Faces wired to real
	// sources; inflight/children carry shapes until P2 instrumentation.
	if a2aServer != nil && !cfg.A2A.Disabled {
		statusFace := func() *a2a.RuntimeStatus {
			p := lanchatHub.SelfParticipant()
			st := &a2a.RuntimeStatus{Busy: p.AgentBusy, Model: cfg.Model}
			if p.AgentStatusSince > 0 {
				st.BusySince = time.Unix(p.AgentStatusSince, 0).UTC().Format(time.RFC3339)
				st.Spinner = p.AgentStatus
			}
			// #5635 P2: live run counters from the agent's thread-safe
			// snapshot - these fields existed on RuntimeStatus but were
			// never filled (issue #5635 status-face gap).
			rs := ag.RuntimeStats()
			st.Goal = rs.Goal
			st.Iteration = rs.Iterations
			st.TokensIn = rs.TokensIn
			st.TokensOut = rs.TokensOut
			st.ContextPct = rs.ContextPct
			// goal_progress block: autopilot health so peers can tell
			// "winding down" from "stuck" without reading the goal text.
			st.GoalProgress = &a2a.RuntimeGoalProgress{
				HasGoal:       rs.Goal != "",
				StrategistRun: rs.StrategistCalls,
				NoProgressRun: rs.NoProgressStreak,
			}
			if rs.BudgetTotal > 0 {
				st.BudgetPct = float64(rs.BudgetUsed) / float64(rs.BudgetTotal) * 100
			}
			return st
		}
		scheduleFace := func() *a2a.RuntimeSchedule {
			sch := &a2a.RuntimeSchedule{}
			for _, j := range cronScheduler.List() {
				rc := a2a.RuntimeCron{ID: j.ID, Cron: j.CronExpr, Prompt: j.Prompt}
				if !j.NextFire.IsZero() {
					rc.NextFire = j.NextFire.UTC().Format(time.RFC3339)
				}
				// #5657-followup item 6: fire health so peers can tell a
				// live schedule from a silently dead one.
				if !j.LastFire.IsZero() {
					rc.LastFire = j.LastFire.UTC().Format(time.RFC3339)
				}
				rc.FireCount = j.FireCount
				rc.MissedCount = j.MissedCount
				sch.Crons = append(sch.Crons, rc)
			}
			if m := repl.TaskManager(); m != nil {
				for _, tk := range m.List() {
					sch.Todos = append(sch.Todos, a2a.RuntimeTodo{
						ID: tk.ID, Subject: tk.Subject, Status: string(tk.Status), ActiveForm: tk.ActiveForm,
					})
				}
			}
			return sch
		}
		activityFace := func(cursor string, limit int) ([]a2a.RuntimeActivityEvent, []a2a.RuntimeFileTouch, string, bool) {
			// #5635 P2: read the in-memory debug ring (debug.Log dual-writes
			// disk + ring) instead of tailing the on-disk JSONL - no disk
			// I/O on the introspection path, and tool name / OK come from the
			// log line shape where available.
			return a2aintrospect.ActivityFromRingEntries(debug.RingHistory(limit, "")), nil, "", false
		}
		convStore := func() []a2a.RuntimeConversationTurn {
			// #5635: interactive seats (REPL) have no cron session ID - the
			// old gate returned nil for them, so introspect showed 0 turns
			// even right after a resume of a long-lived session. Fall back
			// to the REPL's current session, which IS the live memory-state
			// pointer (recent turns are read from the session ledger).
			sid := cronSessionID
			if sid == "" || sid == "__new__" {
				if repl != nil {
					sid = repl.CurrentSessionID()
				}
			}
			if sid == "" || sid == "__new__" {
				return nil
			}
			dir, err := session.DefaultDir()
			if err != nil {
				return nil
			}
			st, err := session.NewJSONLStore(dir)
			if err != nil {
				return nil
			}
			msgs := st.RecentMessages(sid, 200)
			turns := make([]a2a.RuntimeConversationTurn, 0, len(msgs))
			for _, m := range msgs {
				turns = append(turns, a2a.RuntimeConversationTurn{Role: m.Role, Text: m.Content})
			}
			return turns
		}
		gitOut := func(args ...string) string {
			args = append([]string{"-C", workingDir}, args...)
			b, err := exec.Command("git", args...).Output()
			if err != nil {
				return ""
			}
			return strings.TrimSpace(string(b))
		}
		envFace := func() *a2a.RuntimeEnv {
			ev := &a2a.RuntimeEnv{Workspace: workingDir, Provider: cfg.Vendor}
			ev.Branch = gitOut("rev-parse", "--abbrev-ref", "HEAD")
			ev.Head = gitOut("rev-parse", "--short", "HEAD")
			if st := gitOut("status", "--porcelain"); st != "" {
				ev.DirtyFiles = len(strings.Fields(st))
			}
			// Memory index (keys only): what this agent remembers, for
			// cross-seat knowledge reuse without exposing content.
			if autoMem != nil {
				if keys, kerr := autoMem.List(); kerr == nil {
					ev.MemoryKeys = keys
				}
			}
			// #5635 P2: mounted skills are peer-visible runtime state too
			// (knight index, same truth the webui status panel reports).
			if knightAgent != nil {
				if idx := knightAgent.Index(); idx != nil {
					if active, err := idx.ActiveSkills(); err == nil {
						for _, s := range active {
							state := s.Scope
							if s.Staging {
								state = "staging"
							}
							ev.Skills = append(ev.Skills, a2a.RuntimeEnvService{Name: s.Name, State: state})
						}
					}
				}
			}
			// #5635: mounted integrations are runtime memory state the peer
			// must see - MCP server mounts (name/status/tool count) and IM
			// adapters (name/status), verbatim from the live managers.
			if mcpMgr != nil {
				for _, info := range mcpMgr.Snapshot() {
					svc := a2a.RuntimeEnvService{Name: info.Name, State: string(info.Status)}
					if info.Disabled {
						svc.State = "disabled"
					}
					svc.Error = info.Error
					svc.Tools = len(info.ToolNames)
					ev.MCPServers = append(ev.MCPServers, svc)
				}
			}
			if imMgr != nil {
				for _, a := range imMgr.Snapshot().Adapters {
					state := a.Status
					if a.Healthy {
						state = "connected"
					}
					ev.IMAdapters = append(ev.IMAdapters, a2a.RuntimeEnvService{Name: a.Name, State: state, Error: a.LastError})
				}
			}
			// #5635 P2: mobile share/tunnel connection state, reusing the
			// same provider truth the local `runtime` tool reports.
			if registry != nil {
				if t, ok := registry.Get("runtime"); ok {
					if rt, ok := t.(tool.RuntimeTool); ok && rt.Provider != nil {
						mi := rt.Provider.RuntimeMobile()
						ev.Mobile = &a2a.RuntimeMobileState{
							Connected: mi.Connected,
							RelayURL:  mi.RelayURL,
							SessionID: mi.SessionID,
						}
					}
				}
			}
			return ev
		}
		inflightFace := func() *a2a.RuntimeInflight {
			// #5635 P2: the MAIN agent's in-flight tool call (loop
			// instrumentation) takes precedence - it is the seat's own
			// current action; sub-agent inflight remains the fallback.
			inflight := a2aintrospect.InflightFromSubagents(subMgr.List())
			if ct := ag.CurrentTool(); ct.Tool != "" {
				if inflight == nil {
					inflight = &a2a.RuntimeInflight{}
				}
				inflight.Tool = ct.Tool
				inflight.ParamsHead = ct.ParamsHead
				inflight.StartedAt = ct.StartedAt.UTC().Format(time.RFC3339)
			}
			return inflight
		}
		childrenFace := func() *a2a.RuntimeChildren {
			ch := &a2a.RuntimeChildren{
				Subagents: a2aintrospect.FromSubagents(subMgr.List()),
			}
			// #5637: peer-side in-flight visibility of running sub-agents.
			a2aintrospect.AttachSubagentEvents(ch.Subagents, subMgr, 10)
			if registry != nil {
				if jm := registry.JobManager(); jm != nil {
					ch.Jobs = a2aintrospect.FromCommandJobs(jm.List())
				}
			}
			return ch
		}
		// #5635 P2: plan face - the declared working set (todos / goal
		// graph / task board), same truth the tools persist. Files are read
		// live so a peer sees the current state without tool round-trips.
		planFace := func() *a2a.RuntimePlan {
			pl := &a2a.RuntimePlan{}
			// #5657-followup item 7: cross-seat collaboration view - teams
			// this seat runs (brief keeps member states, full adds the board).
			if teamRef != nil {
				boards := map[string]swarm.TeamBoardSnapshot{}
				for _, b := range teamRef.ListTeamBoards() {
					boards[b.ID] = b
				}
				for _, ts := range teamRef.ListTeamStatuses() {
					tv := a2a.RuntimeTeamView{TeamID: ts.ID, Name: ts.Name, LeaderID: ts.LeaderID, TaskCount: ts.TaskCount}
					for _, m := range ts.Teammates {
						tv.Members = append(tv.Members, a2a.RuntimeTeamMate{Nick: m.Name, State: string(m.Status), CurrentTask: m.CurrentTask})
					}
					if b, ok := boards[ts.ID]; ok {
						for _, tk := range b.Tasks {
							tv.Tasks = append(tv.Tasks, a2a.RuntimeBoardTask{ID: tk.ID, Subject: tk.Subject, Status: tk.Status, Assignee: tk.Assignee})
						}
					}
					pl.Teams = append(pl.Teams, tv)
				}
			}
			sid := ""
			if repl != nil {
				sid = repl.CurrentSessionID()
			}
			if b, err := os.ReadFile(tool.TodoFilePath(sid)); err == nil {
				var todos []tool.Todo
				if json.Unmarshal(b, &todos) == nil {
					for _, t := range todos {
						pl.Todos = append(pl.Todos, a2a.RuntimePlanTodo{ID: t.ID, Content: t.Content, Status: t.Status})
					}
				}
			}
			if b, err := os.ReadFile(filepath.Join(workingDir, ".ggcode", "goal-graph.json")); err == nil {
				var gg struct {
					Nodes map[string]struct {
						ID       string `json:"id"`
						Level    string `json:"level"`
						Title    string `json:"title"`
						Parent   string `json:"parent"`
						Status   string `json:"status"`
						NextStep string `json:"next_step"`
					} `json:"nodes"`
				}
				if json.Unmarshal(b, &gg) == nil {
					ids := make([]string, 0, len(gg.Nodes))
					for id := range gg.Nodes {
						ids = append(ids, id)
					}
					sort.Strings(ids)
					for _, id := range ids {
						n := gg.Nodes[id]
						pl.GoalNodes = append(pl.GoalNodes, a2a.RuntimeGoalNode{ID: n.ID, Level: n.Level, Title: n.Title, Parent: n.Parent, Status: n.Status, NextStep: n.NextStep})
					}
				}
			}
			if taskMgr != nil {
				for _, t := range taskMgr.List() {
					pl.Tasks = append(pl.Tasks, a2a.RuntimePlanTask{ID: t.ID, Subject: t.Subject, Status: string(t.Status), Owner: t.Owner, ActiveForm: t.ActiveForm, Blocks: t.Blocks, BlockedBy: t.BlockedBy})
				}
			}
			return pl
		}
		a2aServer.SetIntrospectorV3(&a2aintrospect.Sources{
			Status:   statusFace,
			Inflight: inflightFace,
			Children: childrenFace,
			Schedule: scheduleFace,
			Activity: activityFace,
			Conversation: func(cursor string, limit int) ([]a2a.RuntimeConversationTurn, string, bool) {
				return a2aintrospect.ConversationFromTurns(convStore())(cursor, limit)
			},
			Env:  envFace,
			Plan: planFace,
		})
	}

	idleMaint := agentruntime.ApplyIdleMaintenance(ag, cfg.Idle)

	agentruntime.AttachIdleConsolidation(idleMaint, autoMem, workingDir)
	defer idleMaint.Stop()
	repl.SetPlanModeTools(registry)
	repl.SetSendMessageTool(subMgr, registry)
	repl.SetTaskOutputTool(subMgr, registry)
	trace.Mark("register repl tools")

	swarmAgentFactory := func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) swarm.AgentRunner {
		reg, _ := tools.(*tool.Registry)
		if reg == nil {
			reg = registry
		}
		a := agent.NewAgent(prov, reg, systemPrompt, maxTurns)
		a.SetWorkingDir(ag.WorkingDir())
		return a
	}
	// Single source of truth for what a teammate may hold (internal/tool/
	// teammate_tools.go): denied-first, then allowedTools as a real allowlist
	// (it used to be discarded here, so teammates inherited leader-only and
	// nested-agent tools such as team_review_* / a2a_remote / best_of_n).
	swarmToolBuilder := func(allowedTools []string) interface{} {
		return tool.TeammateRegistry(registry, allowedTools)
	}
	swarmMgr := swarm.NewManagerWithProviderGetter(cfg.Swarm, resumeID, prov, func() provider.Provider {
		if ag != nil {
			return ag.Provider()
		}
		return prov
	}, swarmAgentFactory, swarmToolBuilder)
	// Persistent teams (#5829): enable teammate session journals.
	swarmMgr.JournalsEnabled = true
	// #5837: teams are session-scoped; bind the manager and rebuild this
	// session's persisted teams right away (process-level prompt filter is
	// set earlier, right after agent creation - see Review B-2 note).
	// #5858 defect B (LuckyRobin diagnosis): the OLD order was
	// SetOwnerSession -> AutoRestore -> SetWorkingDir, so the auto-restore
	// scan ran with WorkingDir unset (wrong store + wrong filter). Working
	// dir FIRST, then session bind (empty-race-safe via the SetOwnerSession
	// guard), then auto-restore. Store = GLOBAL (#5853 ruling): no
	// workspace BoardRoot override.
	swarmMgr.SetWorkingDir(ag.WorkingDir())
	for _, snap := range swarmMgr.AutoRestoreSessionTeams() {
		debug.Log("swarm", "auto-restored session team %s (%s): %d member(s)", snap.ID, snap.Name, len(snap.Teammates))
	}
	// #5657-followup item 7: backfill the team view source for the plan
	// face closure (declared before the introspector is wired).
	teamRef = swarmMgr
	swarmMgr.SetUsageHandler(repl.SessionUsageHandler())
	// #5464: teammates must be permission-gated like the primary agent
	// (ag.SetPermissionPolicy above) - thread the active policy through.
	swarmMgr.SetPermissionPolicyGetter(func() permission.PermissionPolicy {
		return policy
	})
	// teammates hold a read-only copy of the session's refusal rules
	swarmMgr.SetRefusalRuleGetter(ag.RefusalRuleState)
	swarmMgr.SetSystemPromptBuilder(func(name, teamName, teamID, wd string) string {
		remoteAgentsInfo := ""
		if a2aRegistry != nil {
			if instances := a2aRegistry.CachedInstances(); len(instances) > 0 {
				remoteAgentsInfo = a2a.FormatRemoteAgents(instances, buildRemoteAgentMeta())
			}
		}
		return agentruntime.BuildTeammateSystemPrompt(agentruntime.SubAgentPromptContext{
			Cfg:              cfg,
			WorkingDir:       wd,
			TeamID:           teamID,
			Registry:         registry,
			CommandMgr:       commandMgr,
			GlobalAutoMem:    autoMem,
			ProjectAutoMem:   projectAutoMem,
			GitStatus:        func() string { return detectGitStatus(wd) },
			RemoteAgentsInfo: func() string { return remoteAgentsInfo },
		}, name, teamName)
	})
	repl.SetSwarmManager(swarmMgr, registry)
	repl.SetACPClientManager(acpClientMgr)
	trace.Mark("setup swarm")

	webuiSrv := webui.NewServer(cfg)
	webuiSrv.SetSessionStore(store, workingDir)
	trace.Mark("create webui")

	webuiSrv.SetMCPStatusFn(func() map[string]webui.MCPRuntimeStatus {
		return mcpSnapshotToWebUI(mcpMgr.Snapshot())
	})

	webuiSrv.SetA2ADiscoverFn(func() []webui.A2ADiscoveredInstance {
		if a2aRegistry == nil {
			return nil
		}
		instances, err := a2aRegistry.Discover()
		if err != nil {
			return nil
		}
		return a2aInstancesToWebUI(instances)
	})

	if imMgr != nil {
		webuiSrv.SetIMStatusFn(func() []webui.IMRuntimeStatus {
			return imSnapshotToWebUI(imMgr.Snapshot(), cfg)
		})
	}

	webuiSrv.SetKnightStatusFn(func() webui.KnightStatus {
		if knightAgent == nil {
			return webui.KnightStatus{Enabled: false, Status: "not initialized"}
		}
		used, remaining, limit := knightAgent.BudgetStatus()
		status := webui.KnightStatus{
			Enabled: true,
			Running: knightAgent.Running(),
			Status:  knightAgent.Status(),
			Budget: webui.KnightBudget{
				Used:      used,
				Remaining: remaining,
				Limit:     limit,
			},
		}
		if idx := knightAgent.Index(); idx != nil {
			if active, err := idx.ActiveSkills(); err == nil {
				for _, s := range active {
					status.Active = append(status.Active, webui.KnightSkill{
						Name:        s.Meta.Name,
						Description: s.Meta.Description,
						Scope:       s.Scope,
						CreatedBy:   s.Meta.CreatedBy,
						UsageCount:  s.Meta.UsageCount,
						Frozen:      s.Meta.Frozen,
						Platforms:   s.Meta.Platforms,
					})
				}
			}
			if staging, err := idx.StagingSkills(); err == nil {
				for _, s := range staging {
					status.Staging = append(status.Staging, webui.KnightSkill{
						Name:        s.Meta.Name,
						Description: s.Meta.Description,
						Scope:       s.Scope,
						Staging:     true,
						CreatedBy:   s.Meta.CreatedBy,
						UsageCount:  s.Meta.UsageCount,
						Frozen:      s.Meta.Frozen,
						Platforms:   s.Meta.Platforms,
					})
				}
			}
		}
		if q := knightAgent.Queue(); q != nil {
			if items, err := q.List(); err == nil {
				for _, c := range items {
					status.Queue = append(status.Queue, webui.KnightCandidate{
						Name:           c.Name,
						Description:    c.Description,
						Category:       c.Category,
						Score:          c.Score,
						EvidenceCount:  c.EvidenceCount,
						Reason:         c.Reason,
						SourceSessions: c.SourceSessions,
					})
				}
			}
		}
		return status
	})
	webuiSrv.SetKnightActionFn(func(action, skillName string, params map[string]interface{}) error {
		if knightAgent == nil {
			return fmt.Errorf("Knight not initialized")
		}
		switch action {
		case "promote":
			return knightAgent.PromoteStaging(skillName)
		case "reject":
			return knightAgent.RejectStaging(skillName)
		case "freeze":
			return knightAgent.SetSkillFrozen(skillName, true)
		case "unfreeze":
			return knightAgent.SetSkillFrozen(skillName, false)
		case "rollback":
			return knightAgent.RollbackSkill(skillName)
		case "record_effectiveness":
			score, err := knightScoreFromParams(params)
			if err != nil {
				return err
			}
			knightAgent.RecordSkillEffectiveness(skillName, score)
			return nil
		case "analyze":
			return knightAgent.PerformSkillAnalysis(context.Background())
		case "validate":
			_, err := knightAgent.PerformSkillValidation(context.Background())
			return err
		case "delete_queue":
			if q := knightAgent.Queue(); q != nil {
				return q.Remove(knight.SkillCandidate{Name: skillName})
			}
			return fmt.Errorf("candidate queue not available")
		default:
			return fmt.Errorf("unknown action: %s", action)
		}
	})
	webuiSrv.SetKnightSkillContentFn(func(name string, staging bool) (string, error) {
		if knightAgent == nil {
			return "", fmt.Errorf("Knight not initialized")
		}
		var entry *knight.SkillEntry
		var err error
		if staging {
			entry, err = knightAgent.FindStagingSkill(name)
		} else {
			entry, err = knightAgent.FindActiveSkill(name)
		}
		if err != nil || entry == nil {
			return "", fmt.Errorf("skill %q not found", name)
		}
		data, err := os.ReadFile(entry.Path)
		if err != nil {
			return "", fmt.Errorf("read skill file: %w", err)
		}
		return string(data), nil
	})

	tuiBridge := webui.NewTUIChatBridge(ag, &tuiWebchatSender{repl: repl})
	webuiSrv.SetChatBridge(tuiBridge)
	repl.SetWebUIBridge(tuiBridge)
	// #5865: browser tabs answer ask-type gates through the bridge; the REPL
	// turns the response into a tea message resolved by the Model.
	tuiBridge.SetInteractionResponder(repl.ResolveWebUIInteraction)
	// 会话切换执行面注入(webui 发起,实际切换由 TUI resume 全链执行)
	webuiSrv.SetTunnelStatusFn(repl.TunnelStatusSnapshot)
	webuiSrv.SetCronListFn(func() []webui.CronJobView {
		jobs := repl.CronJobsSnapshot()
		out := make([]webui.CronJobView, 0, len(jobs))
		for _, j := range jobs {
			p := j.Prompt
			if len(p) > 120 {
				p = p[:120] + "\u2026"
			}
			out = append(out, webui.CronJobView{ID: j.ID, CronExpr: j.CronExpr, Prompt: p, Recurring: j.Recurring, Paused: j.Paused, CreatedAt: j.CreatedAt.Format("2006-01-02T15:04:05Z07:00")})
		}
		return out
	})
	webuiSrv.SetSessionSwitchFn(repl.RequestSessionSwitch)
	// 聊天三能力(模型/effort/mode)注入:webui 复用 TUI slash 命令全链
	webuiSrv.SetChatCommandFn(repl.SubmitCommand)
	webuiSrv.SetChatControlsFn(repl.ChatControlsSnapshot)
	// usage/plugins 数据面(#5714 收口):均不依赖 TUI 面板态——
	// plugins=pluginMgr.Results() 即席读;usage=独立 usage.Service 即席探测
	// (只探有 key 的 vendor,5s 超时;零 vendor 可探时返回显式空态)。
	webuiSrv.SetPanelDataFn("plugins", func() any {
		results := pluginMgr.Results()
		items := make([]map[string]any, 0, len(results))
		for _, r := range results {
			status := "loaded"
			if !r.Success {
				status = "failed"
			}
			items = append(items, map[string]any{
				"id": r.Name, "title": r.Name,
				"subtitle": fmt.Sprintf("%s (%d tools)", status, len(r.Tools)),
				"badges":   []string{status},
			})
		}
		return map[string]any{"kind": "list-detail", "items": items}
	})
	webuiSrv.SetPanelDataFn("usage", func() any {
		svc := usage.NewService()
		type target struct{ vendor, baseURL, key string }
		targets := make([]target, 0, len(cfg.Vendors))
		for vname, v := range cfg.Vendors {
			for ename, ep := range v.Endpoints {
				if ep.BaseURL == "" || ep.APIKey == "" {
					continue
				}
				targets = append(targets, target{vname, ep.BaseURL, ep.APIKey})
				_ = ename
			}
		}
		if len(targets) == 0 {
			return map[string]any{"kind": "stats", "sections": []any{}, "emptyReason": "no vendor with API key configured"}
		}
		metrics := make([]map[string]string, 0, len(targets))
		for _, tg := range targets {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			info, err := svc.Get(ctx, tg.vendor, tg.baseURL, tg.key)
			cancel()
			if err != nil || info == nil {
				metrics = append(metrics, map[string]string{"label": tg.vendor, "value": "unavailable"})
				continue
			}
			val := "n/a"
			if info.Balance != nil {
				val = fmt.Sprintf("%.2f", *info.Balance)
			}
			metrics = append(metrics, map[string]string{"label": tg.vendor, "value": val})
		}
		return map[string]any{
			"kind":     "stats",
			"sections": []map[string]any{{"title": "Vendor Usage", "metrics": metrics}},
		}
	})
	webuiSrv.SetPanelDataFn("memory", func() any {
		entries, err := core.AutoMemory.ListDetailed()
		if err != nil {
			return map[string]any{"kind": "list-detail", "items": []any{}, "error": err.Error()}
		}
		items := make([]map[string]any, 0, len(entries))
		for _, e := range entries {
			items = append(items, map[string]any{"id": e.Key, "title": e.Key, "subtitle": fmt.Sprintf("%d uses", e.Uses), "badges": []string{fmt.Sprintf("%d uses", e.Uses)}})
		}
		return map[string]any{"kind": "list-detail", "items": items}
	})
	webuiSrv.SetPanelDataFn("tags", func() any {
		sessions, err := store.List()
		if err != nil {
			return map[string]any{"kind": "list-detail", "items": []any{}, "error": err.Error()}
		}
		counts := map[string]int{}
		for _, ses := range sessions {
			for _, t := range ses.Tags {
				counts[t]++
			}
		}
		type tagItem struct {
			name  string
			count int
		}
		list := make([]tagItem, 0, len(counts))
		for t, n := range counts {
			list = append(list, tagItem{t, n})
		}
		sort.Slice(list, func(i, j int) bool { return list[i].name < list[j].name })
		items := make([]map[string]any, 0, len(list))
		for _, it := range list {
			items = append(items, map[string]any{"id": it.name, "title": it.name, "subtitle": fmt.Sprintf("%d sessions", it.count)})
		}
		return map[string]any{"kind": "list-detail", "items": items}
	})
	webuiSrv.SetPanelDataFn("stats", func() any {
		st := repl.RuntimeStatus()
		return map[string]any{
			"kind": "stats",
			"sections": []map[string]any{{
				"title": "Runtime",
				"metrics": []map[string]string{
					{"label": "Workspace", "value": st.Workspace},
					{"label": "PID", "value": fmt.Sprintf("%d", st.PID)},
					{"label": "Model", "value": st.Vendor + "/" + st.Model},
					{"label": "Mode", "value": st.PermissionMode},
					{"label": "Context", "value": fmt.Sprintf("%d", st.ContextWindow)},
				},
			}},
		}
	})
	// 插入消息队列:三事件广播(append/dequeue/clear)+连接时快照
	repl.SetQueueNotifyFn(webuiSrv.EmitQueueEvent)
	webuiSrv.SetQueueSnapshotFn(repl.QueuedSubmissions)

	// 子代理实时流一等接线(§6.1):manager 回调构造 StreamEvent 广播进总线,
	// TUI/webui/桌面共用同一契约(webui WS 由 streamEventToJSON 转 subagent_delta 帧)
	subMgr.SetOnStreamText(func(agentID, text string) {
		tuiBridge.BroadcastEvent(provider.StreamEvent{
			Type:     provider.StreamEventSubagentDelta,
			Subagent: &provider.SubagentEvent{ID: agentID, Kind: "text", Text: text},
		})
	})
	subMgr.SetOnReasoning(func(agentID, text string) {
		tuiBridge.BroadcastEvent(provider.StreamEvent{
			Type:     provider.StreamEventSubagentDelta,
			Subagent: &provider.SubagentEvent{ID: agentID, Kind: "reasoning", Text: text},
		})
	})

	webuiSrv.SetRestartFn(func() {
		repl.InjectRestart()
	})

	trace.Mark("wire webui callbacks")

	actualAddr, webuiErr := webuiSrv.Start("127.0.0.1:0")
	if webuiErr != nil {

		debug.Log("root", "webui failed to start: %v", webuiErr)
	} else {
		defer webuiSrv.Close()

		repl.SetWebUIReadyAddr(actualAddr, webuiSrv.Token())
		// /webui tunnel 控制器:etunnel 隧道映射本 WebUI 到公网(../et SDK)
		tunnelCtl := &webui.TunnelCtl{}
		repl.SetWebUITunnelCtl(tunnelCtl)

		repl.SetWorkingDir(workingDir)
		webuiSrv.SetStatusFn(repl.RuntimeStatus)

		actualSessionID := resumeID
		if actualSessionID == "__new__" || actualSessionID == "" {
			actualSessionID = ""
		}

		repl.SetInitialSessionID(actualSessionID, cfg.DefaultMode)

		if actualSessionID != "" {
			if err := runfile.Write(runfile.PortFile{
				Addr:      actualAddr,
				Token:     webuiSrv.Token(),
				PID:       os.Getpid(),
				SessionID: actualSessionID,
				Workspace: workingDir,
				Mode:      cfg.DefaultMode,
			}); err != nil {
				debug.Log("root", "failed to write port file for session %s: %v", actualSessionID, err)
			}
		}

		// #5860: the session-created callback (fires on EVERY SetSession,
		// including resume) is the single confirmation point. #5872: a
		// DIFFERENT id here is a legitimate session switch (Ctrl+L / /session),
		// not a programming error - re-bind instead of tripping the
		// ConfirmSession panic guard.
		repl.SetSessionCreatedCallback(func(sessionID string) {
			if prev := swarmMgr.SessionNamespace(); prev != "" && prev != sessionID {
				swarmMgr.RebindSession(sessionID)
				// Session-switch lifecycle: drop the previous session's
				// worker->leader inbox so the new session's leader can never
				// inherit reports addressed to the old one.
				leaderInboxStore.DropSession(prev)
			} else {
				swarmMgr.ConfirmSession(sessionID)
			}
			repl.HandleSessionCreated(sessionID)
		})

		defer func() {
			runfile.Remove(repl.CurrentSessionID())
		}()

		repl.SetPreExecCleanup(func() {

			runfile.Remove(repl.CurrentSessionID())
			if lanchatHub != nil {
				lanchatHub.Close()
			}
		})
	}
	trace.Mark("start webui")

	if resumeID != "" && resumeID != "__new__" {
		repl.SetResumeID(resumeID)
	}
	if replPendingSessionLock != nil {
		repl.SetSessionLock(replPendingSessionLock)
	}

	core.SetConfigUINotify(func() {
		repl.OnConfigProviderChanged()
	})

	trace.Mark("before repl run")
	return repl.Run()
}

type startupTrace struct {
	name  string
	start time.Time
	last  time.Time
}

func newStartupTrace(name string) *startupTrace {
	now := time.Now()
	debug.Log("root", "startup timing %s start pid=%d", name, os.Getpid())
	return &startupTrace{name: name, start: now, last: now}
}

func (t *startupTrace) Mark(label string) {
	if t == nil {
		return
	}
	now := time.Now()
	debug.Log("root", "startup timing %s %-44s delta=%s total=%s", t.name, label, now.Sub(t.last).Round(time.Millisecond), now.Sub(t.start).Round(time.Millisecond))
	t.last = now
}

type tuiWebchatSender struct {
	repl *tui.REPL
}

func (s *tuiWebchatSender) SendWebchatMessage(text string, images []provider.ContentBlock) {
	if s.repl == nil {
		return
	}
	s.repl.InjectWebchatMessage(text, images)
}

func a2aAPIKey(cfg *config.Config) string {
	return cfg.A2A.EffectiveAPIKey()
}

func a2aExtensionsFromConfig(exts []config.A2AExtensionConfig) []a2a.AgentExtension {
	if len(exts) == 0 {
		return nil
	}
	out := make([]a2a.AgentExtension, 0, len(exts))
	for _, ext := range exts {
		if ext.URI == "" {
			continue
		}
		out = append(out, a2a.AgentExtension{
			URI:         ext.URI,
			Description: ext.Description,
			Required:    ext.Required,
			Params:      ext.Params,
		})
	}
	return out
}

func localA2ASkills(m *commands.Manager) []a2a.Skill {
	if m == nil {
		return nil
	}
	var out []a2a.Skill
	for _, cmd := range m.List() {
		if cmd.Source == commands.SourceBundled || cmd.Description == "" {
			continue
		}
		name := cmd.DisplayName
		if name == "" {
			name = cmd.Name
		}
		out = append(out, a2a.Skill{
			ID:          "skill:" + cmd.Name,
			Name:        name,
			Description: cmd.Description,
			Tags:        []string{"skill", string(cmd.Source)},
			Source:      string(cmd.Source),
		})
	}
	return out
}

func knightScoreFromParams(params map[string]any) (int, error) {
	score := 3
	if v, ok := params["score"]; ok {
		if f, ok := v.(float64); ok {
			score = int(math.Round(f))
		}
	}
	if score < 1 || score > 5 {
		return 0, fmt.Errorf("invalid score %d: must be within 1-5", score)
	}
	return score, nil
}

var a2aTimeoutWarnf = func(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format, args...)
}

// seatNickRepublisher returns a closure that re-stamps the registry self
// identity whenever the hub nick becomes known or changes. Hub identity
// restores asynchronously after construction, so the immediate post-hub
// publish races an empty nick; the sync tick re-publishes lazily (#5616).
// seatNickRepublisher returns a closure that re-stamps the registry self
// entry on EVERY sync tick. RosterUpsert is the roster heartbeat (entries
// age out after ~10m TTL): a change-detection guard here starved unchanged
// seats to death (fleet-verified - entries registered once, probed
// unreachable, TTL-purged). SetSelfIdentity writes the registry/roster file
// only; it never LAN-broadcasts, so per-tick re-stamping is silent (#5626
// guards hub-side identity broadcasts separately).
func seatNickRepublisher(hub *lanchat.Hub, reg *a2a.Registry) func() {
	return func() {
		if hub == nil || reg == nil {
			return
		}
		nick := hub.AgentNick()
		if nick == "" {
			nick = hub.HumanNick()
		}
		if nick == "" {
			return
		}
		reg.SetSelfIdentity(nick, hub.Role(), hub.Team())
	}
}

// seatIdentityLookup bridges a lanchat hub's seat registry into the a2a
// identity domain (#5616): endpoint-keyed nick/role/team plus heartbeat
// freshness. Takes a hub GETTER, not a pointer: call sites fire before the
// hub is constructed, and a pointer parameter would freeze the nil copy
// forever - the getter closure captures the variable by reference so the
// later assignment is visible. Nil-safe: a nil hub never matches.
func seatIdentityLookup(hubOf func() *lanchat.Hub) a2a.IdentityLookup {
	return func(endpoint string) (a2a.Identity, bool) {
		hub := hubOf()
		if hub == nil {
			return a2a.Identity{}, false
		}
		want := endpoint
		want = strings.TrimPrefix(want, "http://")
		want = strings.TrimPrefix(want, "https://")
		for _, p := range hub.Participants() {
			pe := p.Endpoint
			pe = strings.TrimPrefix(pe, "http://")
			pe = strings.TrimPrefix(pe, "https://")
			if pe == want {
				nick := p.AgentNick
				if nick == "" {
					nick = p.HumanNick
				}
				return a2a.Identity{
					Nick:     nick,
					Role:     p.Role,
					Team:     p.Team,
					LastSeen: p.LastSeen,
					Online:   p.Online,
				}, true
			}
		}
		return a2a.Identity{}, false
	}
}

func parseA2ATimeout(s string) time.Duration {
	if s == "" {
		return 5 * time.Minute
	}
	d, err := time.ParseDuration(s)
	if err != nil {

		a2aTimeoutWarnf("warning: invalid a2a.task_timeout %q (%v), using default %v\n", s, err, 5*time.Minute)
		return 5 * time.Minute
	}

	if d <= 0 {
		return 5 * time.Minute
	}
	return d
}

func startA2AServer(cfg *config.Config, ag *agent.Agent, reg *tool.Registry, workingDir string, identityFn a2a.IdentityLookup) (*a2a.Server, *a2a.Registry, *a2a.TaskHandler, func(), error) {
	a2aReg, err := a2a.NewRegistry()
	if err != nil {
		return nil, nil, nil, func() {}, fmt.Errorf("a2a registry: %w", err)
	}

	handler := a2a.NewTaskHandler(workingDir, ag, reg,
		a2a.WithMaxTasks(parseA2AMaxTasks(cfg.A2A.MaxTasks)),
		a2a.WithTimeout(parseA2ATimeout(cfg.A2A.TaskTimeout)),
	)

	srv := a2a.NewServer(a2a.ServerConfig{
		Host:       cfg.A2A.Host,
		Port:       cfg.A2A.Port,
		APIKey:     a2aAPIKey(cfg),
		APIKeys:    cfg.A2A.Auth.APIKeys,
		Extensions: a2aExtensionsFromConfig(cfg.A2A.Extensions),
		Delegation: a2a.DelegationPolicy{
			RequireOnBehalfOf: cfg.A2A.Delegation.RequireOnBehalfOf,
			MaxDepth:          cfg.A2A.Delegation.MaxDepth,
		},
		// #5597 v3: introspection always ON (config key deprecated), plain
		// method, no trust machinery. The same-workspace gate is installed
		// post-construction, only for the introspect_same_workspace_only opt-in.
		IntrospectorV3: a2a.RuntimeIntrospectorV3Func(func(req a2a.SnapshotRequest) (*a2a.RuntimeSnapshotV3, error) {
			return &a2a.RuntimeSnapshotV3{}, nil
		}),
		WorkspaceGate: nil,
	}, handler)

	if cfg.A2A.Auth.OAuth2 != nil {
		oc := cfg.A2A.Auth.OAuth2

		_, _, clientID, _, err := auth.ResolveA2AAuth(oc.Provider, oc.ClientID, oc.IssuerURL, oc.Scopes)
		if err != nil {
			srv.Stop()
			return nil, nil, nil, func() {}, fmt.Errorf("a2a oauth2: %w", err)
		}

		if clientID == "" {
			srv.Stop()
			return nil, nil, nil, func() {}, fmt.Errorf("a2a oauth2: no client_id resolved (set client_id, or a provider with a default)")
		}

		issuerURL := auth.ResolveA2AIssuerURL(oc.Provider, oc.IssuerURL)
		if issuerURL == "" {
			srv.Stop()
			return nil, nil, nil, func() {}, fmt.Errorf("a2a oauth2: no issuer available for provider %q (preset has no OIDC discovery URL); set issuer_url explicitly", oc.Provider)
		}

		// #2781: the same preset-placeholder fail-fast as the OAuth2 block
		// (#1503) - without it an auth0/azure preset without a filled
		// tenant starts the server clean and every JWKS fetch hits an
		// NXDOMAIN placeholder host: silent per-request 401s.

		// #1503: preset placeholders (AUTH0_TENANT/AZURE_TENANT) pass the
		// non-empty checks and the server starts fine - then every JWKS
		// fetch hits a NXDOMAIN and every request 401s silently. Fail fast
		// at startup instead, matching the #1174/#1175 spirit.

		if strings.Contains(issuerURL, "AUTH0_TENANT") || strings.Contains(issuerURL, "AZURE_TENANT") {
			srv.Stop()
			return nil, nil, nil, func() {}, fmt.Errorf("a2a oauth2: provider %q issuer is an unfilled preset placeholder (%s); set issuer_url/tenant and restart", oc.Provider, issuerURL)
		}
		if issuerURL != "" && clientID != "" {
			tv, err := auth.NewTokenValidator(clientID, issuerURL,
				auth.WithHMACSecret(cfg.A2A.Auth.HMACSecret),
				auth.WithValidIssuers(cfg.A2A.Auth.ValidIssuers),
			)
			if err != nil {
				srv.Stop()
				return nil, nil, nil, func() {}, fmt.Errorf("a2a oauth2: %w", err)
			}
			srv.SetTokenValidator(tv)
		}
	}
	if cfg.A2A.Auth.OIDC != nil {
		oc := cfg.A2A.Auth.OIDC

		_, _, clientID, _, err := auth.ResolveA2AAuth(oc.Provider, oc.ClientID, oc.IssuerURL, oc.Scopes)
		if err != nil {
			srv.Stop()
			return nil, nil, nil, func() {}, fmt.Errorf("a2a oidc: %w", err)
		}

		if clientID == "" {
			srv.Stop()
			return nil, nil, nil, func() {}, fmt.Errorf("a2a oidc: no client_id resolved (set client_id, or a provider with a default)")
		}
		issuerURL := auth.ResolveA2AIssuerURL(oc.Provider, oc.IssuerURL)
		if issuerURL == "" {
			srv.Stop()
			return nil, nil, nil, func() {}, fmt.Errorf("a2a oidc: no issuer available for provider %q; set issuer_url explicitly", oc.Provider)
		}

		if strings.Contains(issuerURL, "AUTH0_TENANT") || strings.Contains(issuerURL, "AZURE_TENANT") {
			srv.Stop()
			return nil, nil, nil, func() {}, fmt.Errorf("a2a oidc: provider %q issuer is an unfilled preset placeholder (%s); set issuer_url/tenant and restart", oc.Provider, issuerURL)
		}
		if issuerURL != "" && clientID != "" {
			tv, err := auth.NewTokenValidator(clientID, issuerURL,
				auth.WithHMACSecret(cfg.A2A.Auth.HMACSecret),
				auth.WithValidIssuers(cfg.A2A.Auth.ValidIssuers),
			)
			if err != nil {
				srv.Stop()
				return nil, nil, nil, func() {}, fmt.Errorf("a2a oidc: %w", err)
			}
			srv.SetTokenValidator(tv)
		}
	}
	if cfg.A2A.Auth.MTLS != nil {
		mtlsCfg := &auth.MTLSConfig{
			CertFile: cfg.A2A.Auth.MTLS.CertFile,
			KeyFile:  cfg.A2A.Auth.MTLS.KeyFile,
			CAFile:   cfg.A2A.Auth.MTLS.CAFile,
		}
		tlsCfg, err := mtlsCfg.BuildTLSConfig()
		if err != nil {
			srv.Stop()
			return nil, nil, nil, func() {}, fmt.Errorf("a2a mtls: %w", err)
		}
		srv.SetTLSConfig(tlsCfg)
	}

	// #5667: workspace domain key - the credential that binds the
	// declared-workspace trust arm. Load failure (unwritable workspace)
	// fail-closes that arm to the roster reverse-lookup; loopback callers
	// are unaffected.
	domainKey, domainKeyErr := a2a.LoadOrCreateWorkspaceDomainKey(workingDir)
	if domainKeyErr != nil {
		debug.Log("a2a", "workspace domain key unavailable: %v (declared-workspace introspection arm closed)", domainKeyErr)
		domainKey = nil
	}
	srv.SetDomainKey(domainKey)

	if err := srv.Start(); err != nil {
		return nil, nil, nil, func() {}, fmt.Errorf("a2a start: %w", err)
	}

	instance := a2a.InstanceInfo{
		ID:           a2a.GenerateInstanceID(),
		PID:          os.Getpid(),
		Workspace:    workingDir,
		StartedAt:    time.Now().Format(time.RFC3339),
		Endpoint:     srv.Endpoint(),
		AgentCardURL: srv.Endpoint() + "/.well-known/agent.json",
		Status:       "ready",
	}
	// #5667: advertise the domain key on the LAN discovery channel (mDNS
	// TXT + roster file) so same-workspace peers can mint the proof with
	// zero manual config.
	if domainKeyErr == nil {
		instance.DomainKeyID = a2a.WorkspaceDomainKeyID(domainKey)
		instance.DomainKey = a2a.EncodeDomainKey(domainKey)
	}
	a2aReg.SetInterfaces(cfg.A2A.Interfaces)
	// Cross-workspace introspection is OPEN by default: runtime/snapshot has
	// the same reach as message/send, which already accepts foreign-workspace
	// callers behind the first auth gate (a feature) - and a coordinator seat
	// routinely reads peers that live in other workspaces.
	// a2a.introspect_same_workspace_only opts back into the #5597 boundary
	// (loopback arm + roster reverse-lookup + the #5655/#5667 declared-
	// workspace arm bound to the domain-key proof).
	if cfg.A2A.IntrospectSameWorkspaceOnly {
		srv.SetWorkspaceGate(a2a.NewWorkspaceGate(a2aReg.CachedInstances, workingDir, domainKey))
	}

	// #125/G3: explicit switch to refuse the unauthenticated loopback arm.
	if cfg.A2A.RequireAuth {
		srv.SetRequireAuth(true)
	}

	if err := a2aReg.Register(instance); err != nil {
		srv.Stop()
		return nil, nil, nil, func() {}, fmt.Errorf("a2a register: %w", err)
	}

	bridgeClient := a2a.NewClient(srv.Endpoint(), a2aAPIKey(cfg),
		a2a.WithActivateExtensions(cfg.A2A.ActivateExtensions))
	// The bridge talks to our own server through its advertised endpoint; when
	// a network change moves that endpoint, the client has to follow it or the
	// MCP bridge tools fail with the retired address.
	srv.OnEndpointChange(bridgeClient.SetBaseURL)
	for _, t := range a2a.MCPBridgeTools(bridgeClient) {
		_ = reg.Register(t)
	}

	remoteTool := a2a.NewRemoteTool(a2aReg, a2aAPIKey(cfg))
	_ = reg.Register(remoteTool)

	// #5593: one-hop peer runtime snapshot for agents (same domain key).
	introspectTool := a2a.NewIntrospectTool(a2aReg, a2aAPIKey(cfg), workingDir)
	// #5667: share the server's domain key so the tool mints proofs
	// without re-reading the key file.
	introspectTool.SetDomainKey(domainKey)
	_ = reg.Register(introspectTool)

	// #5616 seat addressing: bridge lanchat seat identity (nick/role/team,
	// heartbeat freshness) into a2a target resolution so same-workspace
	// fleets are addressable by nick and same-name candidates resolve
	// healthy-first (dead endpoints never answer a seat lookup).
	if identityFn != nil {
		remoteTool.SetIdentityLookup(identityFn)
		introspectTool.SetIdentityLookup(identityFn)
	}

	refreshCtx, refreshCancel := context.WithCancel(context.Background())
	safego.Go("root.a2a.refreshCache", func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-refreshCtx.Done():
				return
			case <-ticker.C:
				remoteTool.RefreshCache()
				// #5605(C): keep the workspace roster-file entry fresh so
				// one-shot CLI fallbacks never see a stale TTL'd self.
				if inst := a2aReg.SelfInfo(); inst != nil && inst.Workspace != "" {
					a2a.RosterUpsert(inst.Workspace, *inst)
				}
			}
		}
	})

	debug.Log("root", "A2A server started at %s", srv.Endpoint())
	return srv, a2aReg, handler, refreshCancel, nil
}

// renewAfterNetworkChange rebuilds every piece of LAN state that was derived
// from the local IP at startup: the A2A agent-card URL, the registered self
// endpoint and roster entry, the mDNS advertisement (sockets + A records) and
// the lanchat seat endpoint plus UDP multicast membership. Without it a seat
// whose machine changed IP or adapter kept announcing - and listening for -
// the address it no longer owned, so lanchat stopped working until the process
// restarted.
func renewAfterNetworkChange(srv *a2a.Server, reg *a2a.Registry, hub *lanchat.Hub) {
	ep, changed := a2a.RenewAfterNetworkChange(srv, reg)
	if changed {
		debug.Log("root", "a2a endpoint refreshed after network change: %s", ep)
		if hub != nil {
			hub.SetEndpoint(ep)
		}
	}
	if hub != nil {
		hub.RefreshNetwork()
	}
}

func init() {
	debug.Init()

	util.SetDebugLogFn(debug.Log)
}

// detectGitStatus is the live repository summary the prompt builders take.
// Outside a repository it is "": vcs.Summary's \"not a version-controlled
// repository\" would have the head claim a repository (any non-empty status
// does), which is how non-repository workspaces read as repositories.
func detectGitStatus(workingDir string) string {
	return agentruntime.GitStatusSummary(workingDir)
}

func toTuiMCPInfos(infos []plugin.MCPServerInfo) []tui.MCPInfo {
	out := make([]tui.MCPInfo, 0, len(infos))
	for _, info := range infos {
		out = append(out, tui.MCPInfo{
			Name:          info.Name,
			ToolNames:     info.ToolNames,
			PromptNames:   info.PromptNames,
			ResourceNames: info.ResourceNames,
			Connected:     info.Status == plugin.MCPStatusConnected,
			Pending:       info.Status == plugin.MCPStatusPending,
			Error:         info.Error,
			Transport:     info.Transport,
			Migrated:      info.Migrated,
		})
	}
	return out
}

func writerIsTerminal(w io.Writer) bool {
	fder, ok := w.(interface{ Fd() uintptr })
	if !ok {
		return false
	}
	return term.IsTerminal(int(fder.Fd()))
}

func parseA2AMaxTasks(n int) int {
	if n <= 0 {
		return 5
	}
	return n
}
