package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/tui2"
)

func nativeOnboardTestConfig(t *testing.T) (*config.Config, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GGCODE_SKIP_AUTOCONFIG", "")
	workspace := filepath.Join(home, "work")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".ggcode", "ggcode.yaml")
	cfg, err := config.LoadWithInstance(path, workspace)
	if err != nil {
		t.Fatalf("LoadWithInstance: %v", err)
	}
	return cfg, home
}

func TestApplyOnboardingOutcomePresetPersistsKeyAndSelection(t *testing.T) {
	cfg, home := nativeOnboardTestConfig(t)
	out := tui2OnboardOutcome(&tui2.OnboardSelection{
		Language: "zh-CN", VendorID: "deepseek", EndpointID: "api",
		APIKey: "sk-native-wizard", Model: "deepseek-chat", Mode: "bypass",
	})
	if err := applyOnboardingOutcome(cfg, out); err != nil {
		t.Fatalf("applyOnboardingOutcome: %v", err)
	}
	reloaded, err := config.Load(cfg.FilePath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if reloaded.Language != "zh-CN" || reloaded.Vendor != "deepseek" || reloaded.Endpoint != "api" || reloaded.Model != "deepseek-chat" || reloaded.DefaultMode != "bypass" {
		t.Fatalf("reloaded selection = lang:%q vendor:%q endpoint:%q model:%q mode:%q",
			reloaded.Language, reloaded.Vendor, reloaded.Endpoint, reloaded.Model, reloaded.DefaultMode)
	}
	keysData, err := os.ReadFile(filepath.Join(home, ".ggcode", "keys.env"))
	if err != nil {
		t.Fatalf("keys.env not written: %v", err)
	}
	if !strings.Contains(string(keysData), "sk-native-wizard") {
		t.Fatalf("keys.env missing wizard key:\n%s", keysData)
	}
	vendorsData, err := os.ReadFile(filepath.Join(home, ".ggcode", "vendors.yaml"))
	if err != nil {
		t.Fatalf("vendors.yaml not written: %v", err)
	}
	if !strings.Contains(string(vendorsData), "selected_model: deepseek-chat") {
		t.Fatalf("vendors.yaml missing selected model:\n%s", vendorsData)
	}
}

func TestApplyOnboardingOutcomeCustomProvider(t *testing.T) {
	cfg, _ := nativeOnboardTestConfig(t)
	out := tui2OnboardOutcome(&tui2.OnboardSelection{
		Language: "en", Mode: "supervised", Model: "acme-1",
		CustomProvider: &tui2.OnboardCustomProvider{
			Name: "Acme AI", Protocol: "openai", BaseURL: "https://api.acme.test/v1",
			APIKey: "sk-acme", Model: "acme-1",
		},
	})
	if err := applyOnboardingOutcome(cfg, out); err != nil {
		t.Fatalf("applyOnboardingOutcome: %v", err)
	}
	if cfg.Vendor != "acme-ai" || cfg.Endpoint != "default" || cfg.Model != "acme-1" {
		t.Fatalf("custom selection = vendor:%q endpoint:%q model:%q", cfg.Vendor, cfg.Endpoint, cfg.Model)
	}
	vc, ok := cfg.Vendors["acme-ai"]
	if !ok {
		t.Fatal("custom vendor was not added")
	}
	ep, ok := vc.Endpoints["default"]
	if !ok || ep.BaseURL != "https://api.acme.test/v1" || ep.DefaultModel != "acme-1" || ep.SelectedModel != "acme-1" {
		t.Fatalf("custom endpoint = %#v (ok=%v)", ep, ok)
	}
}

// `ggcode onboard` used to re-exec os.Args once the wizard was done - and
// os.Args is the wizard itself, so every completion re-opened onboarding and
// the user could only leave by cancelling. The explicit command now applies
// the outcome and returns; only the automatic first-run path re-execs.
func TestFinishOnboardingExplicitCommandDoesNotReexec(t *testing.T) {
	cfg, _ := nativeOnboardTestConfig(t)
	out := tui2OnboardOutcome(&tui2.OnboardSelection{
		VendorID: "deepseek", EndpointID: "api", APIKey: "sk-explicit-wizard", Model: "deepseek-chat",
	})

	origExec := onboardReexec
	t.Cleanup(func() { onboardReexec = origExec })
	execCalls := 0
	onboardReexec = func(_ string, _ []string, _ []string) error {
		execCalls++
		return nil
	}

	if err := finishOnboarding(cfg, out, false); err != nil {
		t.Fatalf("finishOnboarding: %v", err)
	}
	if execCalls != 0 {
		t.Fatalf("explicit `ggcode onboard` re-exec'd itself %d time(s): the wizard would reopen", execCalls)
	}
	reloaded, err := config.Load(cfg.FilePath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if reloaded.Vendor != "deepseek" || reloaded.Model != "deepseek-chat" {
		t.Fatalf("the outcome must still be applied without a re-exec: vendor=%q model=%q", reloaded.Vendor, reloaded.Model)
	}
}

// The automatic first-run wizard hands control to the command the user typed
// with argv verbatim, so --config and every other flag carry over.
func TestFinishOnboardingAutoRunReexecsOriginalArgv(t *testing.T) {
	cfg, _ := nativeOnboardTestConfig(t)
	out := tui2OnboardOutcome(&tui2.OnboardSelection{
		VendorID: "deepseek", EndpointID: "api", APIKey: "sk-auto-wizard", Model: "deepseek-chat",
	})

	origExec := onboardReexec
	t.Cleanup(func() { onboardReexec = origExec })
	var gotArgv []string
	onboardReexec = func(_ string, argv []string, _ []string) error {
		gotArgv = append([]string(nil), argv...)
		return nil
	}

	origArgs := os.Args
	t.Cleanup(func() { os.Args = origArgs })
	os.Args = []string{"ggcode", "--config", "/tmp/custom.yaml", "--resume", "s1"}

	if err := finishOnboarding(cfg, out, true); err != nil {
		t.Fatalf("finishOnboarding: %v", err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want := append([]string{exe}, os.Args[1:]...)
	if !slices.Equal(gotArgv, want) {
		t.Fatalf("re-exec argv = %q, want the original command verbatim %q", gotArgv, want)
	}
}
