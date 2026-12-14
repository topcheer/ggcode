package config

import (
	"strings"
	"testing"
)

// DevEco Code's built-in model channel ships as a vendor that needs no API key.
func TestDevEcoVendorIsBuiltin(t *testing.T) {
	cfg := DefaultConfig()
	vc, ok := cfg.Vendors["deveco"]
	if !ok {
		t.Fatal("vendor deveco is not registered")
	}
	if vc.DisplayName != "DevEco Code" {
		t.Fatalf("display name = %q, want DevEco Code", vc.DisplayName)
	}
	ep, ok := vc.Endpoints["cn"]
	if !ok {
		t.Fatal("endpoint cn is not registered")
	}
	if ep.AuthType != "oauth" {
		t.Fatalf("auth type = %q, want oauth (the channel has no API key)", ep.AuthType)
	}
	if ep.Protocol != "openai" {
		t.Fatalf("protocol = %q, want openai", ep.Protocol)
	}
	if want := "https://cn.devecostudio.huawei.com/sse/codeGenie/maas/v2"; ep.BaseURL != want {
		t.Fatalf("base URL = %q, want %q", ep.BaseURL, want)
	}
	if len(ep.Models) < 2 || ep.Models[0] != "DeepSeek-V4.1-Flash-1017" || ep.Models[1] != "GLM-5.3" {
		t.Fatalf("models = %v, want the DeepSeek default first and GLM-5.3 second", ep.Models)
	}
	if ep.DefaultModel != "DeepSeek-V4.1-Flash-1017" || ep.SelectedModel != ep.DefaultModel {
		t.Fatalf("default/selected model = %q/%q", ep.DefaultModel, ep.SelectedModel)
	}
}

// Limits come from DevEco's model catalog, not from name-based guessing.
func TestDevEcoVendorResolvesCatalogLimits(t *testing.T) {
	want := map[string][2]int{
		"DeepSeek-V4.1-Flash-1017": {1048576, 131072},
		"GLM-5.3":                  {170000, 32000},
	}
	for model, limits := range want {
		cfg := DefaultConfig()
		vc := cfg.Vendors["deveco"]
		ep := vc.Endpoints["cn"]
		// A static key keeps the test off the network; see TestDevEcoVendorWithoutALogin.
		ep.APIKey = "static-token"
		vc.Endpoints["cn"] = ep
		cfg.Vendors["deveco"] = vc

		resolved, err := cfg.ResolveEndpointSelection("deveco", "cn", model)
		if err != nil {
			t.Fatalf("resolve %s: %v", model, err)
		}
		if resolved.APIKey != "static-token" {
			t.Fatalf("%s: APIKey = %q, want the static key left alone", model, resolved.APIKey)
		}
		if resolved.AuthType != "oauth" || resolved.Protocol != "openai" {
			t.Fatalf("%s: auth/protocol = %q/%q", model, resolved.AuthType, resolved.Protocol)
		}
		if resolved.ContextWindow != limits[0] || resolved.MaxTokens != limits[1] {
			t.Fatalf("%s: context/max = %d/%d, want %d/%d", model, resolved.ContextWindow, resolved.MaxTokens, limits[0], limits[1])
		}
	}
}

func TestDevEcoVendorWithoutALoginNamesTheFix(t *testing.T) {
	t.Setenv("DEVECO_CONFIG_DIR", t.TempDir())
	_, err := DefaultConfig().ResolveEndpointSelection("deveco", "cn", "")
	if err == nil || !strings.Contains(err.Error(), "deveco auth login") {
		t.Fatalf("error = %v, want it to name `deveco auth login`", err)
	}
}

func TestDevEcoVendorHasChineseDisplayNames(t *testing.T) {
	if builtinVendorDisplayZh["deveco"] == "" || builtinEndpointDisplayZh["deveco/cn"] == "" {
		t.Fatal("the deveco vendor and endpoint need Chinese display names")
	}
	if !strings.Contains(builtinVendorDisplayZh["deveco"], "DevEco Code") {
		t.Fatal("the Chinese vendor name should keep the DevEco Code brand")
	}
}
