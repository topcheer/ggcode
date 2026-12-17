package main

import (
	"os"
	"path/filepath"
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
