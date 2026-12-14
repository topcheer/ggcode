package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/auth/authtest"
	"github.com/topcheer/ggcode/internal/config"
)

// devecoPanel selects DevEco Code in the provider panel; the CLI's login lives in
// configDir, so the test does not depend on the machine it runs on.
func devecoPanel(t *testing.T, configDir string, zh bool) string {
	t.Helper()
	t.Setenv("DEVECO_CONFIG_DIR", configDir)
	m := newTestModel()
	cfg := config.DefaultConfig()
	cfg.Vendor = "deveco"
	cfg.Endpoint = "cn"
	cfg.Model = "DeepSeek-V4.1-Flash-1017"
	m.SetConfig(cfg)
	if zh {
		m.setLanguage(string(LangZhCN))
	}
	m.openProviderPanel()
	return m.renderProviderPanel()
}

func stripPanelStyles(s string) string {
	return strings.NewReplacer("\x1b[0m", "", "\x1b[1m", "").Replace(s)
}

// DevEco Code takes no API key: the panel names its login instead of an env var.
func TestProviderPanelDescribesTheDevEcoLogin(t *testing.T) {
	rendered := stripPanelStyles(devecoPanel(t, t.TempDir(), false))

	if !strings.Contains(rendered, "run deveco auth login") {
		t.Fatalf("expected the panel to say how to log in, got %q", rendered)
	}
	for _, unwanted := range []string{"DEVECO_API_KEY", "API key: missing", "Auth: missing"} {
		if strings.Contains(rendered, unwanted) {
			t.Fatalf("did not expect %q for DevEco Code, got %q", unwanted, rendered)
		}
	}
	if !strings.Contains(rendered, "GLM-5.3") || !strings.Contains(rendered, "DeepSeek-V4.1-Flash-1017") {
		t.Fatalf("expected both DevEco models in the panel, got %q", rendered)
	}
}

func TestProviderPanelSeesTheDevEcoLoginOfTheCLI(t *testing.T) {
	dir := t.TempDir()
	authtest.WriteDevEcoStore(t, dir, authtest.DevEcoJWT(t, time.Now().Add(time.Hour)))
	rendered := stripPanelStyles(devecoPanel(t, dir, false))

	if !strings.Contains(rendered, "DevEco Code login") {
		t.Fatalf("expected the panel to report the CLI's login, got %q", rendered)
	}
	if strings.Contains(rendered, "not logged in") {
		t.Fatalf("the panel did not see the login the CLI stored, got %q", rendered)
	}
}

func TestProviderPanelDescribesTheDevEcoLoginInChinese(t *testing.T) {
	rendered := stripPanelStyles(devecoPanel(t, t.TempDir(), true))

	for _, want := range []string{"华为 DevEco Code", "DevEco Code 内置模型", "请先运行 deveco auth login"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("expected the provider panel to contain %q, got %q", want, rendered)
		}
	}
}

// The channel serves no model list: moving the cursor onto it must not start a fetch.
func TestProviderPanelDoesNotFetchDevEcoModels(t *testing.T) {
	t.Setenv("DEVECO_CONFIG_DIR", t.TempDir())
	m := newTestModel()
	m.SetConfig(config.DefaultConfig())
	m.openProviderPanel()
	if cmd := m.refreshProviderModelsForVendor("deveco"); cmd != nil {
		t.Fatal("expected no model fetch for DevEco Code")
	}
}
