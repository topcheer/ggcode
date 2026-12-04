package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// seedArkWorkspace writes a minimal global config (main file + vendors.yaml)
// whose active provider is ark/coding-openai, and returns (mainPath, workspace).
func seedArkWorkspace(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	ws := t.TempDir()
	main := filepath.Join(dir, "ggcode.yaml")

	mainYAML := "vendor: ark\nendpoint: coding-openai\nmodel: ark-code-latest\n"
	if err := os.WriteFile(main, []byte(mainYAML), 0o600); err != nil {
		t.Fatalf("write main config: %v", err)
	}
	vendorsYAML := `ark:
    display_name: Volcengine Ark
    endpoints:
        coding-openai:
            protocol: openai
            base_url: https://ark.cn-beijing.volces.com/api/coding/v3
            default_model: ark-code-latest
`
	if err := os.WriteFile(filepath.Join(dir, "vendors.yaml"), []byte(vendorsYAML), 0o600); err != nil {
		t.Fatalf("write vendors.yaml: %v", err)
	}
	return main, ws
}

// A custom endpoint added through the config tool must survive a reload.
// Regression: Save() wrote the provider definitions from the *global snapshot*
// taken at load time, so a newly added endpoint was dropped from vendors.yaml
// while the active selection referencing it was persisted - the next start then
// failed with `endpoint "api" is not configured for vendor "ark"` and ggcode
// refused to boot at all.
func TestAddEndpointAtGlobalScopeSurvivesReload(t *testing.T) {
	withTestHome(t)
	main, ws := seedArkWorkspace(t)

	cfg, err := LoadWithInstance(main, ws)
	if err != nil {
		t.Fatalf("initial load: %v", err)
	}

	if err := cfg.AddEndpoint("ark", "api", "openai", "https://custom.example.com/v1", ""); err != nil {
		t.Fatalf("AddEndpoint: %v", err)
	}
	if err := cfg.SetActiveSelection("ark", "api", "custom-model"); err != nil {
		t.Fatalf("SetActiveSelection: %v", err)
	}
	if err := cfg.SetSaveScope("global"); err != nil {
		t.Fatalf("SetSaveScope: %v", err)
	}
	if err := cfg.SaveScoped("global"); err != nil {
		t.Fatalf("SaveScoped: %v", err)
	}

	reloaded, err := LoadWithInstance(main, ws)
	if err != nil {
		t.Fatalf("reload after adding endpoint must not fail: %v", err)
	}
	if reloaded.Endpoint != "api" {
		t.Fatalf("active endpoint after reload = %q, want %q", reloaded.Endpoint, "api")
	}
	if _, ok := reloaded.Vendors["ark"].Endpoints["api"]; !ok {
		t.Fatalf("custom endpoint %q was not persisted to vendors.yaml", "api")
	}
}

// A dangling active selection (endpoint removed or config hand-edited) must be
// repaired on load instead of aborting startup: a provider selection should
// never be able to brick the whole app.
func TestLoadRepairsDanglingActiveEndpoint(t *testing.T) {
	withTestHome(t)
	main, ws := seedArkWorkspace(t)

	raw, err := os.ReadFile(main)
	if err != nil {
		t.Fatalf("read main: %v", err)
	}
	broken := string(raw) + ""
	broken = replaceOnce(broken, "endpoint: coding-openai", "endpoint: api")
	if err := os.WriteFile(main, []byte(broken), 0o600); err != nil {
		t.Fatalf("write broken main: %v", err)
	}

	cfg, err := LoadWithInstance(main, ws)
	if err != nil {
		t.Fatalf("load must self-heal a missing endpoint, got error: %v", err)
	}
	ep, ok := cfg.Vendors[cfg.Vendor].Endpoints[cfg.Endpoint]
	if !ok {
		t.Fatalf("repaired selection %s/%s still not configured", cfg.Vendor, cfg.Endpoint)
	}
	if cfg.Vendor != "ark" {
		t.Fatalf("repair should keep the vendor, got %q", cfg.Vendor)
	}
	if ep.Protocol == "" {
		t.Fatalf("repaired endpoint has no protocol")
	}
}

// An endpoint added in the INSTANCE scope belongs to the workspace: the shared
// vendors.yaml must not receive it, and the instance file must keep it across a
// reload (it is the reason the workspace can select it at all).
func TestAddEndpointAtInstanceScopeStaysOutOfGlobalVendors(t *testing.T) {
	withTestHome(t)
	main, ws := seedArkWorkspace(t)
	vendorsPath := filepath.Join(filepath.Dir(main), "vendors.yaml")

	cfg, err := LoadWithInstance(main, ws)
	if err != nil {
		t.Fatalf("initial load: %v", err)
	}
	if err := cfg.SetSaveScope("instance"); err != nil {
		t.Fatalf("SetSaveScope: %v", err)
	}
	if err := cfg.AddEndpoint("ark", "ws-only", "openai", "https://ws.example.com/v1", ""); err != nil {
		t.Fatalf("AddEndpoint: %v", err)
	}
	if err := cfg.SaveScoped("instance"); err != nil {
		t.Fatalf("SaveScoped(instance): %v", err)
	}

	globalRaw, err := os.ReadFile(vendorsPath)
	if err != nil {
		t.Fatalf("read vendors.yaml: %v", err)
	}
	if strings.Contains(string(globalRaw), "ws-only") {
		t.Fatalf("instance-scope endpoint leaked into the shared vendors.yaml:\n%s", globalRaw)
	}

	reloaded, err := LoadWithInstance(main, ws)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if _, ok := reloaded.Vendors["ark"].Endpoints["ws-only"]; !ok {
		t.Fatal("instance-scope endpoint lost on reload")
	}
}

func replaceOnce(s, old, new string) string {
	idx := -1
	for i := 0; i+len(old) <= len(s); i++ {
		if s[i:i+len(old)] == old {
			idx = i
			break
		}
	}
	if idx < 0 {
		return s
	}
	return s[:idx] + new + s[idx+len(old):]
}
