package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/tui"
	"github.com/topcheer/ggcode/internal/tui2"
)

type onboardCustomProvider struct {
	Name     string
	Protocol string
	BaseURL  string
	APIKey   string
	Model    string
}

// onboardOutcome is the frontend-neutral result of the setup wizard, shared
// between the legacy Bubble Tea fallback and the default opentui wizard.
type onboardOutcome struct {
	Language       string
	VendorID       string
	EndpointID     string
	APIKey         string
	Model          string
	Mode           string
	A2A            bool
	IMAdapters     map[string]config.IMAdapterConfig
	CustomProvider *onboardCustomProvider
}

func legacyOnboardOutcome(result *tui.OnboardResult) *onboardOutcome {
	if result == nil {
		return nil
	}
	out := &onboardOutcome{
		Language:   result.Language,
		VendorID:   result.VendorID,
		EndpointID: result.EndpointID,
		APIKey:     result.APIKey,
		Model:      result.Model,
		Mode:       result.Mode,
		A2A:        result.A2A,
		IMAdapters: result.IMAdapters,
	}
	if cp := result.CustomProvider; cp != nil {
		out.CustomProvider = &onboardCustomProvider{
			Name: cp.Name, Protocol: cp.Protocol, BaseURL: cp.BaseURL,
			APIKey: cp.APIKey, Model: cp.Model,
		}
	}
	return out
}

func tui2OnboardOutcome(sel *tui2.OnboardSelection) *onboardOutcome {
	if sel == nil {
		return nil
	}
	out := &onboardOutcome{
		Language:   sel.Language,
		VendorID:   sel.VendorID,
		EndpointID: sel.EndpointID,
		APIKey:     sel.APIKey,
		Model:      sel.Model,
		Mode:       sel.Mode,
	}
	if cp := sel.CustomProvider; cp != nil {
		out.CustomProvider = &onboardCustomProvider{
			Name: cp.Name, Protocol: cp.Protocol, BaseURL: cp.BaseURL,
			APIKey: cp.APIKey, Model: cp.Model,
		}
	}
	return out
}

// onboardReexec replaces the process with the post-onboarding handoff command.
// A variable so tests can observe the argv without losing the test process.
var onboardReexec = syscall.Exec

// runOnboardAndRestart is the legacy Bubble Tea setup wizard, kept for the
// explicit --tui=bubbletea fallback and plain/dumb-terminal paths. reexec is
// the automatic first-run handoff: the command the user typed runs again, now
// with a provider.
func runOnboardAndRestart(cfg *config.Config, reexec bool) error {
	if !onboardTTYAvailable() {
		return onboardingNeedsTTYError(cfg)
	}
	result, err := tui.RunOnboard(cfg)
	if err != nil {
		return err
	}
	return finishOnboarding(cfg, legacyOnboardOutcome(result), reexec)
}

// runOpenTUIOnboardAndRestart is the native opentui first-run setup used by
// the default frontend; it never links or launches the Bubble Tea wizard.
func runOpenTUIOnboardAndRestart(cfg *config.Config, reexec bool) error {
	if !onboardTTYAvailable() {
		return onboardingNeedsTTYError(cfg)
	}
	sel, err := tui2.RunOnboardingWizard(cfg)
	if err != nil {
		return err
	}
	return finishOnboarding(cfg, tui2OnboardOutcome(sel), reexec)
}

// finishOnboarding applies the wizard's result to disk. The automatic first-run
// path (reexec) then re-execs the command the user originally typed - argv
// verbatim, so --config and every other flag carry over - so it proceeds with
// the provider that was just configured. The explicit `ggcode onboard`
// subcommand must not re-exec: its argv is the wizard itself, and every
// completion re-opened onboarding (the user could only leave by cancelling).
func finishOnboarding(cfg *config.Config, result *onboardOutcome, reexec bool) error {
	if err := applyOnboardingOutcome(cfg, result); err != nil {
		return err
	}
	if !reexec {
		fmt.Fprintln(os.Stderr, "Onboarding complete.")
		return nil
	}
	return reexecAfterOnboarding()
}

// reexecAfterOnboarding swaps the process for the command the user typed.
func reexecAfterOnboarding() error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("finding executable: %w", err)
	}
	args := os.Args[1:]

	if err := onboardReexec(executable, append([]string{executable}, args...), os.Environ()); err != nil {
		if strings.Contains(err.Error(), "not supported") || runtime.GOOS == "windows" {
			fmt.Fprintln(os.Stderr, "Onboarding complete. Restart ggcode to continue (automatic restart is unavailable on this platform).")
			return nil
		}
		return fmt.Errorf("restarting after onboarding: %w", err)
	}
	return nil
}

// applyOnboardingOutcome applies a completed setup result to cfg and writes it
// to disk (including the API key via keys.env for preset providers).
func applyOnboardingOutcome(cfg *config.Config, result *onboardOutcome) error {
	if result == nil {
		return fmt.Errorf("onboard cancelled")
	}
	cfg.Language = result.Language

	if result.CustomProvider != nil {
		cp := result.CustomProvider

		vendorID := sanitizeVendorID(cp.Name)
		endpointID := "default"

		if err := cfg.AddVendor(vendorID, cp.Name, cp.APIKey); err != nil {
			return fmt.Errorf("creating custom vendor: %w", err)
		}

		if err := cfg.AddEndpoint(vendorID, endpointID, cp.Protocol, cp.BaseURL, cp.APIKey); err != nil {
			return fmt.Errorf("creating custom endpoint: %w", err)
		}

		if vc, ok := cfg.Vendors[vendorID]; ok {
			if ep, ok := vc.Endpoints[endpointID]; ok {
				ep.DefaultModel = cp.Model
				ep.SelectedModel = cp.Model
				vc.Endpoints[endpointID] = ep
				cfg.Vendors[vendorID] = vc
			}
		}

		cfg.Vendor = vendorID
		cfg.Endpoint = endpointID
		cfg.Model = cp.Model
	} else {

		cfg.Vendor = result.VendorID
		cfg.Endpoint = result.EndpointID

		if _, ok := cfg.Vendors[result.VendorID]; !ok {
			dc := config.DefaultConfig()
			if vc, ok := dc.Vendors[result.VendorID]; ok {
				cfg.Vendors[result.VendorID] = vc
			}
		}

		// Mark the vendor edited and persist a newly entered key through
		// AddEndpoint so it lands in keys.env as ${ENV}; a direct field write
		// is dropped by Save's unedited-vendor snapshot.
		if vc, ok := cfg.Vendors[result.VendorID]; ok {
			if _, ok := vc.Endpoints[result.EndpointID]; ok {
				if err := cfg.AddEndpoint(result.VendorID, result.EndpointID, "", "", result.APIKey); err != nil {
					return fmt.Errorf("saving API key: %w", err)
				}
			}
		}

		cfg.Model = result.Model
		vc, ok := cfg.Vendors[result.VendorID]
		if ok {
			if ep, ok := vc.Endpoints[result.EndpointID]; ok {
				ep.SelectedModel = result.Model
				vc.Endpoints[result.EndpointID] = ep
				cfg.Vendors[result.VendorID] = vc
			}
		}
	}

	cfg.DefaultMode = result.Mode
	if result.A2A {

		cfg.A2A.Disabled = false
	}

	if len(result.IMAdapters) > 0 {
		if cfg.IM.Adapters == nil {
			cfg.IM.Adapters = make(map[string]config.IMAdapterConfig)
		}
		for name, acfg := range result.IMAdapters {
			cfg.IM.Adapters[name] = acfg
		}
		cfg.IM.Enabled = true
	}

	if cfg.FilePath == "" {
		dir, _ := os.UserHomeDir()
		cfg.FilePath = filepath.Join(dir, ".ggcode", "ggcode.yaml")
	}

	cfg.FirstRun = false
	if err := cfg.Save(); err != nil {
		return fmt.Errorf("saving config: %w", err)
	}

	if err := persistOnboardOutcome(cfg, os.Stderr); err != nil {
		return err
	}
	return nil
}

func sanitizeVendorID(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = strings.ReplaceAll(s, " ", "-")
	s = strings.ReplaceAll(s, "_", "-")

	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		}
	}
	result := b.String()
	if result == "" {
		result = "custom"
	}
	return result
}

// newOnboardCmd exposes the onboarding flow on demand. It exists because owner
// invariant #1865 forbids re-opening onboarding automatically once a config
// file exists: without an explicit entry point, an install whose key never made
// it to disk (or that needs a different provider) had no way back except
// deleting the config file.
func newOnboardCmd(cfgFile *string) *cobra.Command {
	return &cobra.Command{
		Use:   "onboard",
		Short: "Re-run the setup wizard (provider, API key, model, options)",
		Long: "Re-run the interactive onboarding: choose the provider and endpoint, paste the API key, pick the model. " +
			"Use it when the wizard skipped the API key or when you want to switch provider. " +
			"The key is written to keys.env and the vendor file stores only a ${ENV} reference.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			path := *cfgFile
			if path == "" {
				resolved, err := resolveConfigFilePath()
				if err != nil {
					return fmt.Errorf("resolving config path: %w", err)
				}
				path = resolved
			}
			wd, _ := os.Getwd()
			cfg, err := config.LoadWithInstance(path, wd)
			if err != nil {
				return fmt.Errorf("loading config: %w", err)
			}
			if !onboardTTYAvailable() {
				return onboardingNeedsTTYError(cfg)
			}
			// A user explicitly asking for onboarding overrides the marker that
			// suppresses the automatic prompt. No re-exec afterwards: os.Args is
			// `onboard` itself, so re-running it would loop the wizard.
			cfg.OnboardIncomplete = false
			if legacyBubbleTeaFrontend() {
				return runOnboardAndRestart(cfg, false)
			}
			if isDumbTerminal() {
				// No screen frontend on a dumb terminal: the line-oriented
				// wizard (Phase 0 B3) instead of the Bubble Tea one.
				return runPlainOnboardAndRestart(cfg, false)
			}
			return runOpenTUIOnboardAndRestart(cfg, false)
		},
	}
}

// persistOnboardOutcome records whether the wizard actually configured a
// usable provider. A key that never reached disk is the one onboarding failure
// the user cannot see: the config file exists, so #1865 keeps onboarding from
// running again, and every request fails 401 "API 密钥无效或未配置". In that
// case the marker is persisted (NeedsOnboard honours it) and the remedies are
// printed instead of leaving the user with a green wizard and a dead provider.
func persistOnboardOutcome(cfg *config.Config, w io.Writer) error {
	if cfg == nil {
		return fmt.Errorf("config is nil")
	}
	if cfg.ActiveEndpointUsable() {
		return nil
	}
	cfg.OnboardIncomplete = true
	if err := cfg.Save(); err != nil {
		return fmt.Errorf("saving config: %w", err)
	}
	vendor, endpoint, envHint := cfg.Vendor, cfg.Endpoint, ""
	if resolved, err := cfg.ResolveActiveEndpoint(); err == nil && resolved != nil {
		vendor, endpoint = resolved.VendorID, resolved.EndpointID
		envHint = config.PreferredVendorAPIKeyEnvVar(resolved.VendorID)
	}
	fmt.Fprintf(w,
		"Warning: onboarding finished without a usable API key for %s/%s.\n"+
			"  Fix it by re-running the wizard (`ggcode onboard`), or without it:\n"+
			"    - export %s in your shell/profile, or\n"+
			"    - add it to %s as: export %s='<your key>'\n",
		vendor, endpoint, envHint, config.KeysEnvPath(), envHint)
	return nil
}

// onboardingNeedsTTYError explains, instead of hanging, what to do when the
// wizard is started without an interactive terminal (a non-TTY SSH command, a
// container exec, a systemd unit). Without this guard the tea program blocked
// forever with no output.
func onboardingNeedsTTYError(cfg *config.Config) error {
	vendor, envHint := "", ""
	if cfg != nil {
		vendor = cfg.Vendor
		if resolved, err := cfg.ResolveActiveEndpoint(); err == nil && resolved != nil {
			vendor = resolved.VendorID
			envHint = config.PreferredVendorAPIKeyEnvVar(resolved.VendorID)
		}
	}
	if envHint == "" {
		envHint = "DEEPSEEK_API_KEY"
	}
	return fmt.Errorf("onboarding needs an interactive terminal (no TTY on stdin/stdout).\n"+
		"Set the API key non-interactively instead:\n"+
		"    export %s='<your key>'\n"+
		"  or add it to %s as: export %s='<your key>'\n"+
		"  (provider in effect: %s)", envHint, config.KeysEnvPath(), envHint, orUnknown(vendor))
}

func orUnknown(s string) string {
	if strings.TrimSpace(s) == "" {
		return "none"
	}
	return s
}

func onboardTTYAvailable() bool {
	return writerIsTerminal(os.Stdin) && writerIsTerminal(os.Stdout)
}
