package agentruntime

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

func TestConfigAccess_FallbacksAppendSucceeds(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeConfig(t, cfgPath, "")
	access := newTestAccess(t, cfgPath)

	access.cfg.Fallbacks = []config.FallbackConfig{
		{Enabled: true, Vendor: "anthropic", Endpoint: "default", Model: "m1"},
	}

	entry := `{"enabled":true,"vendor":"anthropic","endpoint":"default","model":"m2"}`
	if err := access.Set("fallbacks.append", entry); err != nil {
		t.Fatalf("fallbacks.append failed (shadowed by fallbacks.<N> case?): %v", err)
	}

	if got := len(access.cfg.Fallbacks); got != 2 {
		t.Fatalf("want 2 fallbacks after append, got %d", got)
	}
	appended := access.cfg.Fallbacks[1]
	if appended.Model != "m2" || appended.Vendor != "anthropic" {
		t.Fatalf("appended entry wrong: %+v", appended)
	}

	v, err := access.Get("fallbacks.1.model")
	if err != nil {
		t.Fatalf("read fallbacks.1.model: %v", err)
	}
	if v != "m2" {
		t.Fatalf("fallbacks.1.model = %q, want m2", v)
	}
}

func TestConfigAccess_GetMCPServerDoesNotPolluteConfig(t *testing.T) {
	t.Setenv("GGCODE_TEST_MCP_TOKEN", "sk-test-secret-value-1234")
	cfg := &config.Config{
		MCPServers: []config.MCPServerConfig{{
			Name: "test-server",
			Type: "stdio",
			Env: map[string]string{
				"API_TOKEN": "${GGCODE_TEST_MCP_TOKEN}",
			},
			Headers: map[string]string{
				"Authorization": "${GGCODE_TEST_MCP_TOKEN}",
			},
		}},
	}
	access := NewConfigAccess(cfg, t.TempDir())

	out, err := access.Get("mcp_servers.test-server")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !strings.Contains(out, "****") {
		t.Fatalf("output should contain masked secret, got: %s", out)
	}

	if got := cfg.MCPServers[0].Env["API_TOKEN"]; got != "${GGCODE_TEST_MCP_TOKEN}" {
		t.Fatalf("Env[API_TOKEN] polluted by Get: %q", got)
	}
	if got := cfg.MCPServers[0].Headers["Authorization"]; got != "${GGCODE_TEST_MCP_TOKEN}" {
		t.Fatalf("Headers[Authorization] polluted by Get: %q", got)
	}
}

func TestConfigAccess_GetIMAdapterDoesNotPolluteConfig(t *testing.T) {
	t.Setenv("GGCODE_TEST_IM_SECRET", "im-secret-value-abcdef")
	cfg := &config.Config{
		IM: config.IMConfig{
			Adapters: map[string]config.IMAdapterConfig{
				"tg": {
					Enabled:  true,
					Platform: "telegram",
					Extra: map[string]interface{}{
						"app_secret": "${GGCODE_TEST_IM_SECRET}",
						"plain":      "not-a-secret",
					},
				},
			},
		},
	}
	access := NewConfigAccess(cfg, t.TempDir())

	out, err := access.Get("im.adapters.tg")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !strings.Contains(out, "****") {
		t.Fatalf("output should contain masked secret, got: %s", out)
	}

	if got := cfg.IM.Adapters["tg"].Extra["app_secret"]; got != "${GGCODE_TEST_IM_SECRET}" {
		t.Fatalf("Extra[app_secret] polluted by Get: %v", got)
	}
	if got := cfg.IM.Adapters["tg"].Extra["plain"]; got != "not-a-secret" {
		t.Fatalf("Extra[plain] unexpectedly changed: %v", got)
	}
}

func TestConfigAccess_ListConcurrentHotReload(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeConfig(t, cfgPath, "")
	access := newTestAccess(t, cfgPath)
	w := NewConfigHotReload(cfgPath, access)

	fresh, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	fresh.MaxIterations = 42

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 300; j++ {
				_, _ = access.List("all")
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 300; j++ {
			w.applyFreshConfig(fresh)
		}
	}()
	wg.Wait()
}

func TestConfigAccess_DeleteConcurrentHotReload(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeConfig(t, cfgPath, "")
	access := newTestAccess(t, cfgPath)
	w := NewConfigHotReload(cfgPath, access)

	fresh, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	fresh.MaxIterations = 42

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 300; j++ {

			_ = access.Delete("mcp_servers.no-such-server")
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 300; j++ {
			w.applyFreshConfig(fresh)
		}
	}()
	wg.Wait()
}

func TestConfigAccess_SetModelProbeDoesNotBlockGet(t *testing.T) {
	cfg := &config.Config{
		Vendor:   "v",
		Endpoint: "e",
		Model:    "m1",
		FilePath: filepath.Join(t.TempDir(), "ggcode.yaml"),
		Vendors: map[string]config.VendorConfig{
			"v": {Endpoints: map[string]config.EndpointConfig{
				"e": {Protocol: "openai", BaseURL: "http://127.0.0.1:1/v1", DefaultModel: "m1", APIKey: "k"},
			}},
		},
	}
	access := NewConfigAccess(cfg, t.TempDir())

	probeStarted := make(chan struct{})
	release := make(chan struct{})
	orig := probeProviderFn
	probeProviderFn = func(r *config.ResolvedEndpoint) error {
		close(probeStarted)
		<-release
		return nil
	}
	t.Cleanup(func() { probeProviderFn = orig })

	setDone := make(chan error, 1)
	go func() {
		setDone <- access.Set("model", "m2")
	}()

	select {
	case <-probeStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("probe never started")
	}

	getDone := make(chan struct{})
	go func() {
		_, _ = access.Get("vendor")
		close(getDone)
	}()
	select {
	case <-getDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Get blocked while probe in flight - probe runs under cfgMu")
	}

	close(release)
	if err := <-setDone; err != nil {
		t.Fatalf("Set(model) failed: %v", err)
	}
}

func TestConfigAccess_DeleteEtunnel(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeConfig(t, cfgPath, "")
	if err := os.WriteFile(cfgPath, []byte("language: en\netunnel:\n    subdomain: meidcool\n    token: tok-1\n    plan: free\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	access := newTestAccess(t, cfgPath)

	if err := access.Delete("etunnel"); err != nil {
		t.Fatalf("Delete(etunnel): %v", err)
	}
	// 盘上节应消失（零值 + 全 omitempty）
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("meidcool")) || bytes.Contains(raw, []byte("etunnel:")) {
		t.Errorf("etunnel node not cleared on disk:\n%s", raw)
	}
	// 再删应幂等成功（零值重复清理）
	if err := access.Delete("etunnel"); err != nil {
		t.Fatalf("second Delete(etunnel): %v", err)
	}
}

// probe_context configured the retired proactive context probe (v1.3.311) and
// was dropped from the config struct: both accessors must keep reporting it
// as an unknown key, so a re-add cannot slip back in silently.
func TestConfigAccess_ProbeContextKeyStaysGone(t *testing.T) {
	access := NewConfigAccess(&config.Config{}, t.TempDir())
	if _, err := access.Get("probe_context"); err == nil || !strings.Contains(err.Error(), "unknown config key") {
		t.Fatalf("Get(probe_context) = %v, want the unknown-key error", err)
	}
	if err := access.Set("probe_context", "true"); err == nil || !strings.Contains(err.Error(), "unknown config key") {
		t.Fatalf("Set(probe_context) = %v, want the unknown-key error", err)
	}
}
