package agentruntime

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

// The config tool's real write path (configAccess.Set -> setVendorPath ->
// AddEndpoint -> SaveScoped, then Set("endpoint")) must keep a custom endpoint
// across a restart. Regression for "I added an endpoint under ark and ggcode
// never started again": the definition was dropped from vendors.yaml while the
// selection referencing it survived, so the next boot died on
// `endpoint "api" is not configured for vendor "ark"`.
func TestConfigToolAddEndpointSurvivesReload(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GGCODE_SKIP_FIRST_LAUNCH_BOOTSTRAP", "1")

	// No network in this environment: the provider probe is not what is under
	// test, and a real probe would only time out.
	origProbe := probeProviderFn
	probeProviderFn = func(*config.ResolvedEndpoint) error { return nil }
	t.Cleanup(func() { probeProviderFn = origProbe })

	dir := t.TempDir()
	main := filepath.Join(dir, "ggcode.yaml")
	ws := t.TempDir()
	if err := os.WriteFile(main, []byte("vendor: ark\nendpoint: coding-openai\nmodel: ark-code-latest\n"), 0o600); err != nil {
		t.Fatalf("write main: %v", err)
	}
	vendors := `ark:
    display_name: Volcengine Ark
    endpoints:
        coding-openai:
            protocol: openai
            base_url: https://ark.cn-beijing.volces.com/api/coding/v3
            default_model: ark-code-latest
`
	if err := os.WriteFile(filepath.Join(dir, "vendors.yaml"), []byte(vendors), 0o600); err != nil {
		t.Fatalf("write vendors: %v", err)
	}

	cfg, err := config.LoadWithInstance(main, ws)
	if err != nil {
		t.Fatalf("initial load: %v", err)
	}
	acc := NewConfigAccess(cfg, ws)

	if err := acc.Set("vendors.ark.endpoints.api", `{"protocol":"openai","base_url":"https://custom.example.com/v1"}`); err != nil {
		t.Fatalf("config tool: add endpoint: %v", err)
	}
	if err := acc.Set("endpoint", "api"); err != nil {
		t.Fatalf("config tool: select endpoint: %v", err)
	}

	reloaded, err := config.LoadWithInstance(main, ws)
	if err != nil {
		t.Fatalf("reload must not fail: %v", err)
	}
	if reloaded.Endpoint != "api" {
		t.Fatalf("endpoint after reload = %q, want api", reloaded.Endpoint)
	}
	if _, ok := reloaded.Vendors["ark"].Endpoints["api"]; !ok {
		t.Fatal("custom endpoint was not persisted")
	}
}
