// switch regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package wailskit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

// ---- from zz_issue2869_test.go ----

func TestIssue2869_NonCanonicalExistingPlatformIsNotASwitch(t *testing.T) {
	existing := config.IMAdapterConfig{
		Enabled:   true,
		Platform:  "Telegram",
		Transport: "stdio",
		Command:   "/usr/local/bin/tg-bridge",
		Args:      []string{"--listen", "tg"},
		Env:       map[string]string{"TELEGRAM_BOT_TOKEN": "secret-tg"},
		AllowFrom: []string{"@telegram-admin"},
		Extra: map[string]interface{}{
			"legacy_bot_token": "old-secret",
		},
	}

	update := config.IMAdapterConfig{
		Enabled:  true,
		Platform: "telegram",
		Extra: map[string]interface{}{
			"bot_token": "new-secret",
		},
	}

	got := mergeExistingIntoUpdate(update, existing)

	if got.Transport != "stdio" {
		t.Errorf("Transport = %q, want stdio (same platform, only other fields edited)", got.Transport)
	}
	if got.Command != "/usr/local/bin/tg-bridge" {
		t.Errorf("Command = %q, want /usr/local/bin/tg-bridge", got.Command)
	}
	if len(got.Args) != 2 || got.Args[0] != "--listen" {
		t.Errorf("Args = %v, want [--listen tg] preserved", got.Args)
	}
	if got.Env["TELEGRAM_BOT_TOKEN"] != "secret-tg" {
		t.Errorf("Env lost TELEGRAM_BOT_TOKEN (silent credential loss)")
	}
	if len(got.AllowFrom) != 1 || got.AllowFrom[0] != "@telegram-admin" {
		t.Errorf("AllowFrom = %v, want [@telegram-admin] preserved", got.AllowFrom)
	}
	if got.Extra["legacy_bot_token"] != "old-secret" {
		t.Errorf("old Extra key legacy_bot_token dropped: %v", got.Extra)
	}
	if got.Extra["bot_token"] != "new-secret" {
		t.Errorf("update's bot_token must win over old Extra value: %v", got.Extra)
	}
}

func TestIssue2869_PaddedExistingPlatformIsNotASwitch(t *testing.T) {
	existing := config.IMAdapterConfig{
		Enabled:   true,
		Platform:  " Telegram ",
		Transport: "stdio",
	}
	update := config.IMAdapterConfig{
		Enabled:  true,
		Platform: "telegram",
	}

	got := mergeExistingIntoUpdate(update, existing)

	if got.Transport != "stdio" {
		t.Errorf("Transport = %q, want stdio (padded legacy platform is not a switch)", got.Transport)
	}
}

func TestIssue2869_RealPlatformSwitchStillResets(t *testing.T) {
	existing := config.IMAdapterConfig{
		Enabled:   true,
		Platform:  "Telegram",
		Transport: "stdio",
		Command:   "/usr/local/bin/tg-bridge",
		Args:      []string{"--listen"},
		Env:       map[string]string{"TELEGRAM_BOT_TOKEN": "secret-tg"},
		AllowFrom: []string{"@telegram-admin"},
		Extra: map[string]interface{}{
			"legacy_bot_token": "old-secret",
		},
	}
	update := config.IMAdapterConfig{
		Enabled:  true,
		Platform: "discord",
	}

	got := mergeExistingIntoUpdate(update, existing)

	if got.Transport != "" || got.Command != "" || len(got.Args) != 0 || len(got.Env) != 0 || len(got.AllowFrom) != 0 {
		t.Errorf("real switch must reset transport family, got %+v", got)
	}
	if len(got.Extra) != 0 {
		t.Errorf("real switch must drop old Extra (credential leak), got %v", got.Extra)
	}
}

// ---- from zz_issue4497_test.go ----

func TestIssue4497_SetConfigRebaselinesOnWorkspaceSwitch(t *testing.T) {
	dir := t.TempDir()
	pathA := filepath.Join(dir, "a-ggcode.yaml")
	pathB := filepath.Join(dir, "b-ggcode.yaml")
	vendorBlockA := "vendor: va\nendpoint: main\ndefault_mode: auto\nvendors:\n  va:\n    endpoints:\n      main:\n        base_url: https://example.com\n        protocol: openai\n"
	vendorBlockB := "vendor: vb\nendpoint: main\ndefault_mode: bypass\nvendors:\n  vb:\n    endpoints:\n      main:\n        base_url: https://example.com\n        protocol: openai\n"
	if err := os.WriteFile(pathA, []byte(vendorBlockA), 0644); err != nil {
		t.Fatalf("write a: %v", err)
	}
	if err := os.WriteFile(pathB, []byte(vendorBlockB), 0644); err != nil {
		t.Fatalf("write b: %v", err)
	}

	now := time.Now()
	future := now.Add(1 * time.Hour)
	past := now.Add(-1 * time.Hour)

	cfgA, err := config.Load(pathA)
	if err != nil {
		t.Fatalf("load a: %v", err)
	}
	cfgB, err := config.Load(pathB)
	if err != nil {
		t.Fatalf("load b: %v", err)
	}
	if err := os.Chtimes(pathA, future, future); err != nil {
		t.Fatalf("chtimes a: %v", err)
	}
	if err := os.Chtimes(pathB, past, past); err != nil {
		t.Fatalf("chtimes b: %v", err)
	}

	SetConfig(cfgA)
	globalMu.RLock()
	baselineA := cfgFileLastMod
	globalMu.RUnlock()
	if !baselineA.Equal(future) {
		t.Fatalf("baseline after first SetConfig = %v, want A's mtime %v", baselineA, future)
	}

	SetConfig(cfgB)
	globalMu.RLock()
	baselineB := cfgFileLastMod
	globalMu.RUnlock()
	if !baselineB.Equal(past) {
		t.Fatalf("baseline after workspace switch = %v, want B's mtime %v (old baseline kept: #4497)", baselineB, past)
	}

	mid := now.Add(30 * time.Minute)
	if err := os.WriteFile(pathB, []byte("vendor: vb\nendpoint: main\ndefault_mode: supervised\nvendors:\n  vb:\n    endpoints:\n      main:\n        base_url: https://example.com\n        protocol: openai\n"), 0644); err != nil {
		t.Fatalf("external write b: %v", err)
	}
	if err := os.Chtimes(pathB, mid, mid); err != nil {
		t.Fatalf("chtimes b (external): %v", err)
	}
	globalMu.Lock()
	syncCfgFileLocked()
	globalMu.Unlock()

	if got := GetGlobalConfig().DefaultMode; got != "supervised" {
		t.Fatalf("external edit after workspace switch must trigger reload, default_mode=%q (stale baseline suppressed #1847 sync)", got)
	}
}

// ---- from zz_issue4623_test.go ----

func TestIssue4623_SwitchModelSingleCriticalSection(t *testing.T) {
	data, err := os.ReadFile("chat.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	fn := strings.Index(text, "func (b *ChatBridge) SwitchModel")
	if fn < 0 {
		t.Fatal("SwitchModel not found")
	}
	body := text[fn:]
	if end := strings.Index(body, "\n}\n"); end > 0 {
		body = body[:end+2]
	}
	apply := strings.Index(body, "agentruntime.ApplyProviderToAgent")
	if apply < 0 {
		t.Fatal("ApplyProviderToAgent call not found in SwitchModel")
	}
	head := body[:apply]
	unlocks := strings.Count(head, "b.mu.Unlock()")
	if unlocks != 1 {
		t.Fatalf("exactly one Unlock must sit between section start and ApplyProviderToAgent, found %d (#4623)", unlocks)
	}

	if !strings.Contains(head, "ses := b.currentSes") {
		t.Fatal("session pointer must be snapshotted under the lock (#4623)")
	}
	tail := body[apply:]
	if strings.Contains(tail, "b.currentSes.") {
		t.Fatal("SwitchModel tail must use the locked snapshot, not unlocked b.currentSes reads (#4623)")
	}
}

// ---- from zz_issue584_test.go ----

func TestC1_BaseURLInstanceWriteback(t *testing.T) {

	if _, ok := updateConfigInstanceKeys["baseURL"]; !ok {
		t.Error("baseURL must be in updateConfigInstanceKeys mapping (#584 C1)")
	}
}

func TestC3_APIKeySetEnvVarResolution(t *testing.T) {
	cfg := &config.Config{
		Vendor:   "test-vendor",
		Endpoint: "test-endpoint",
		Vendors: map[string]config.VendorConfig{
			"test-vendor": {
				Endpoints: map[string]config.EndpointConfig{
					"test-endpoint": {
						APIKey: "${MISSING_VAR}",
					},
				},
			},
		},
	}

	globalMu.Lock()
	globalCfg = cfg
	globalMu.Unlock()

	fc, err := GetFullConfig()
	if err != nil {
		t.Fatalf("GetFullConfig failed: %v", err)
	}

	if fc.APIKeySet {
		t.Error("apiKeySet should be false for unresolvable ${MISSING_VAR} (#584 C3)")
	}
}

func TestM1_ParseShellArgsUnbalancedQuote(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantErr bool
	}{
		{
			name:    "unbalanced double quote",
			input:   `--config "/Users/John Doe/app.json --verbose`,
			wantErr: true,
		},
		{
			name:    "unbalanced single quote",
			input:   `--config '/Users/John/app.json --verbose`,
			wantErr: true,
		},
		{
			name:    "balanced quotes",
			input:   `--config "/Users/John Doe/app.json" --verbose`,
			wantErr: false,
		},
		{
			name:    "empty string",
			input:   "",
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := parseShellArgs(tt.input)
			if tt.wantErr && err == nil {
				t.Errorf("parseShellArgs(%q): expected error, got result %v", tt.input, result)
			}
			if !tt.wantErr && err != nil {
				t.Errorf("parseShellArgs(%q): unexpected error: %v", tt.input, err)
			}
		})
	}
}

func TestM1_ParseShellArgsEscapedQuotes(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected []string
	}{
		{
			name:     "escaped double quotes",
			input:    `-c "hello \"world\""`,
			expected: []string{"-c", `hello "world"`},
		},
		{
			name:     "escaped single quotes",
			input:    `-c 'hello \'world\''`,
			expected: []string{"-c", `hello 'world'`},
		},
		{
			name:     "backslash before non-quote",
			input:    `path\\to\\file`,
			expected: []string{`path\\to\\file`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := parseShellArgs(tt.input)
			if err != nil {
				t.Fatalf("parseShellArgs(%q) failed: %v", tt.input, err)
			}
			if len(result) != len(tt.expected) {
				t.Errorf("got %d args, want %d", len(result), len(tt.expected))
				return
			}
			for i := range result {
				if result[i] != tt.expected[i] {
					t.Errorf("arg[%d]: got %q, want %q", i, result[i], tt.expected[i])
				}
			}
		})
	}
}

func TestC2_GhostEndpointInstantiation(t *testing.T) {
	cfg := &config.Config{
		Vendor:   "test-vendor",
		Endpoint: "nonexistent-endpoint",
		Vendors: map[string]config.VendorConfig{
			"test-vendor": {
				Endpoints: map[string]config.EndpointConfig{
					"real-endpoint": {
						BaseURL:  "https://api.example.com",
						Protocol: "openai",
						Models:   []string{"model1"},
					},
				},
			},
		},
	}

	globalMu.Lock()
	globalCfg = cfg
	globalMu.Unlock()

	err := UpdateConfig(map[string]interface{}{
		"baseURL": "https://new-url.example.com",
	})

	if err == nil {
		t.Error("UpdateConfig should return error for nonexistent endpoint (#584 C2)")
	}
}

func TestM2_TypeSwitchFieldCleanup(t *testing.T) {
	base := config.MCPServerConfig{
		Name:    "test-server",
		Type:    "stdio",
		Command: "npx",
		Args:    []string{"-y", "srv"},
		Env:     map[string]string{"NODE_ENV": "production"},
	}

	cfg := &config.Config{
		MCPServers: []config.MCPServerConfig{base},
	}

	patch := config.MCPServerConfig{
		Name: "test-server",
		Type: "http",
		URL:  "http://localhost:3000",
		Env:  map[string]string{"API_KEY": "secret"},
	}

	cfg.UpsertMCPServer(patch)

	var merged *config.MCPServerConfig
	for i := range cfg.MCPServers {
		if cfg.MCPServers[i].Name == "test-server" {
			merged = &cfg.MCPServers[i]
			break
		}
	}

	if merged == nil {
		t.Fatal("server not found after upsert")
	}

	if merged.Command != "" {
		t.Errorf("Command should be empty for http type, got %q", merged.Command)
	}
	if len(merged.Args) > 0 {
		t.Errorf("Args should be empty for http type, got %v", merged.Args)
	}
	if merged.URL != patch.URL {
		t.Errorf("URL should be %q, got %q", patch.URL, merged.URL)
	}
	if len(merged.Env) == 0 {
		t.Error("Env should be preserved (type-agnostic field)")
	}
}

func TestM2_StdioTypeSwitchCleanup(t *testing.T) {
	base := config.MCPServerConfig{
		Name:    "test-server",
		Type:    "http",
		URL:     "http://localhost:3000",
		Headers: map[string]string{"Authorization": "Bearer token"},
		Env:     map[string]string{"API_KEY": "secret"},
	}

	cfg := &config.Config{
		MCPServers: []config.MCPServerConfig{base},
	}

	patch := config.MCPServerConfig{
		Name:    "test-server",
		Type:    "stdio",
		Command: "npx",
		Args:    []string{"-y", "srv"},
		Env:     map[string]string{"NODE_ENV": "production"},
	}

	cfg.UpsertMCPServer(patch)

	var merged *config.MCPServerConfig
	for i := range cfg.MCPServers {
		if cfg.MCPServers[i].Name == "test-server" {
			merged = &cfg.MCPServers[i]
			break
		}
	}

	if merged == nil {
		t.Fatal("server not found after upsert")
	}

	if merged.URL != "" {
		t.Errorf("URL should be empty for stdio type, got %q", merged.URL)
	}
	if len(merged.Headers) > 0 {
		t.Errorf("Headers should be empty for stdio type, got %v", merged.Headers)
	}
	if merged.Command != patch.Command {
		t.Errorf("Command should be %q, got %q", patch.Command, merged.Command)
	}
	if len(merged.Args) != len(patch.Args) {
		t.Errorf("Args should be %v, got %v", patch.Args, merged.Args)
	}
	if len(merged.Env) == 0 {
		t.Error("Env should be preserved (type-agnostic field)")
	}
}

// ---- from zz_issue690_test.go ----

func TestIssue690_PlatformSwitchResetsTransportFields(t *testing.T) {
	existing := config.IMAdapterConfig{
		Enabled:   true,
		Platform:  "telegram",
		Transport: "stdio",
		Command:   "/usr/local/bin/tg-bridge",
		Args:      []string{"--listen", "tg"},
		Env:       map[string]string{"TELEGRAM_BOT_TOKEN": "secret-tg"},
		AllowFrom: []string{"@telegram-admin"},
	}
	update := config.IMAdapterConfig{
		Enabled:  true,
		Platform: "discord",
	}

	got := mergeExistingIntoUpdate(update, existing)

	if got.Transport != "" {
		t.Errorf("Transport inherited across platform switch: %q", got.Transport)
	}
	if got.Command != "" {
		t.Errorf("Command inherited across platform switch: %q (old platform's bridge binary would be launched)", got.Command)
	}
	if len(got.Args) != 0 {
		t.Errorf("Args inherited across platform switch: %v", got.Args)
	}
	if len(got.Env) != 0 {
		t.Errorf("Env inherited across platform switch (credential leak): %v", got.Env)
	}
	if len(got.AllowFrom) != 0 {
		t.Errorf("AllowFrom inherited across platform switch: %v", got.AllowFrom)
	}
}

func TestIssue690_SamePlatformStillInheritsTransportFields(t *testing.T) {
	existing := config.IMAdapterConfig{
		Enabled:   true,
		Platform:  "telegram",
		Transport: "stdio",
		Command:   "/usr/local/bin/tg-bridge",
		Args:      []string{"--listen", "tg"},
		Env:       map[string]string{"TELEGRAM_BOT_TOKEN": "secret-tg"},
		AllowFrom: []string{"@telegram-admin"},
	}
	update := config.IMAdapterConfig{
		Enabled:  true,
		Platform: "telegram",
	}

	got := mergeExistingIntoUpdate(update, existing)

	if got.Transport != "stdio" {
		t.Errorf("same-platform Transport = %q, want stdio", got.Transport)
	}
	if got.Command != "/usr/local/bin/tg-bridge" {
		t.Errorf("same-platform Command = %q, want /usr/local/bin/tg-bridge", got.Command)
	}
	if len(got.Args) != 2 || got.Args[0] != "--listen" {
		t.Errorf("same-platform Args = %v, want [--listen tg]", got.Args)
	}
	if got.Env["TELEGRAM_BOT_TOKEN"] != "secret-tg" {
		t.Errorf("same-platform Env lost TELEGRAM_BOT_TOKEN")
	}
	if len(got.AllowFrom) != 1 || got.AllowFrom[0] != "@telegram-admin" {
		t.Errorf("same-platform AllowFrom = %v, want [@telegram-admin]", got.AllowFrom)
	}
}
