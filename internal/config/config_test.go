package config

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/auth"
	"gopkg.in/yaml.v3"
)

// The Knight feature was removed from ggcode. A stale `knight:` block left in an
// existing user config must never break startup or a later save: yaml.v3 ignores
// unknown keys on Load (no KnownFields/strict decode), and both save paths
// (patchConfigFile's raw-map rewrite and Save()'s deep merge) keep it as an
// unknown raw key instead of erroring or corrupting the file.
func TestLoad_StaleKnightBlockIsLenient(t *testing.T) {
	withTestHome(t)
	path := filepath.Join(t.TempDir(), "ggcode.yaml")
	content := `
vendor: zai
endpoint: cn-coding-openai
model: glm-5-turbo
knight:
  enabled: true
  trust_level: staged
  daily_token_budget: 0
vendors:
  zai:
    api_key: ${ZAI_API_KEY}
    endpoints:
      cn-coding-openai:
        protocol: openai
        base_url: https://example.com
`
	t.Setenv("ZAI_API_KEY", "test-key")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() with a stale knight block error = %v", err)
	}
	if cfg.Model != "glm-5-turbo" || cfg.Vendor != "zai" {
		t.Fatalf("rest of config must still load; vendor=%q model=%q", cfg.Vendor, cfg.Model)
	}

	assertKnightBlockKept := func(step string, extra ...string) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: reading config back: %v", step, err)
		}
		for _, want := range append([]string{"knight:", "enabled: true", "trust_level: staged", "daily_token_budget: 0"}, extra...) {
			if !strings.Contains(string(data), want) {
				t.Errorf("%s: expected %q in saved config (stale knight block must be preserved as an unknown key); file:\n%s", step, want, data)
			}
		}
	}

	if err := cfg.SaveLanguagePreference("en"); err != nil {
		t.Fatalf("patchConfigFile save with a stale knight block error = %v", err)
	}
	assertKnightBlockKept("patch", "language: en")

	if err := cfg.Save(); err != nil {
		t.Fatalf("Save() with a stale knight block error = %v", err)
	}
	assertKnightBlockKept("save")
}

func TestBuildSystemPrompt(t *testing.T) {
	tests := []struct {
		name       string
		basePrompt string
		language   string
		workingDir string
		toolNames  []string
		gitStatus  string
		customCmds []string
		want       []string
	}{
		{
			name:       "default prompt",
			basePrompt: "",
			language:   "en",
			workingDir: "/tmp",
			toolNames:  []string{"read_file", "write_file"},
			want:       []string{"ggcode", "read_file", "write_file", "/tmp", "Tool schemas are attached separately"},
		},
		{
			name:       "extra prompt",
			basePrompt: "Always respond in rhyme.",
			language:   "en",
			workingDir: "/home/user",
			toolNames:  []string{"bash"},
			want:       []string{"ggcode", "rhyme", "bash", "/home/user"},
		},
		{
			name:       "with git status",
			basePrompt: "",
			language:   "en",
			workingDir: "/tmp",
			toolNames:  []string{"git_status"},
			gitStatus:  "main, 2 commits ahead",
			want:       []string{"main", "2 commits ahead"},
		},
		{
			name:       "with custom commands",
			basePrompt: "",
			language:   "en",
			workingDir: "/tmp",
			toolNames:  []string{"bash"},
			customCmds: []string{"/deploy", "/build"},
			want:       []string{"/deploy", "/build"},
		},
		{
			name:       "with zh-CN reply guidance",
			basePrompt: "",
			language:   "zh-CN",
			workingDir: "/tmp",
			toolNames:  []string{"bash"},
			want:       []string{"Default to Simplified Chinese", "follow the user's current request for that turn"},
		},
		{
			name:       "with lsp guidance",
			basePrompt: "",
			language:   "en",
			workingDir: "/tmp",
			toolNames:  []string{"read_file", "lsp_definition", "lsp_symbols"},
			want:       []string{"## LSP Guidance", "prefer lsp_* tools before broad text search", "use lsp_symbols or lsp_workspace_symbols first", "batch them into one turn", "Use read_file or search tools after LSP"},
		},
		{
			name:       "with summarized tools",
			basePrompt: "",
			language:   "en",
			workingDir: "/tmp",
			toolNames:  []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l", "m"},
			want:       []string{"a, b, c, d, e, f, g, h, i, j, k, l (+1 more)"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := BuildSystemPrompt(tt.basePrompt, tt.workingDir, tt.language, tt.toolNames, tt.gitStatus, tt.customCmds, nil)
			for _, substr := range tt.want {
				if !contains(result, substr) {
					t.Errorf("BuildSystemPrompt() missing %q in output", substr)
				}
			}
		})
	}
}

func TestDefaultSystemPromptEncouragesBatchingAndSparseTodoWrites(t *testing.T) {
	for _, substr := range []string{
		"Batch related inspections or validations into a single assistant turn",
		"Reuse existing helpers, patterns, and abstractions before adding new ones",
		"Fix the root cause when you can identify it",
		"Preserve existing behavior, APIs, and UX unless the user asks for a change",
		"run the narrowest existing validation that proves the change works",
		"Do not emit progress-only assistant messages while meaningful work remains",
		"Do not update it after every micro-step",
	} {
		if !contains(DefaultSystemPrompt, substr) {
			t.Fatalf("expected DefaultSystemPrompt to contain %q", substr)
		}
	}
}

func TestDefaultSystemPromptDiscouragesRushing(t *testing.T) {
	if !contains(DefaultSystemPrompt, "Do not rush progress; make each step solid") {
		t.Fatal("expected DefaultSystemPrompt to state the do-not-rush principle")
	}
}

func TestLoad_NonExistent(t *testing.T) {
	withTestHome(t)
	cfg, err := Load("/nonexistent/path/ggcode.yaml")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg == nil {
		t.Fatal("Load() returned nil config")
	}
	if cfg.ExtraPrompt != "" {
		t.Errorf("expected empty extra prompt on first run, got %q", cfg.ExtraPrompt)
	}
	if !cfg.FirstRun {
		t.Fatal("expected missing config to be marked as first run")
	}
}

func TestLoad_A2ADelegationConfig(t *testing.T) {
	withTestHome(t)
	path := filepath.Join(t.TempDir(), "ggcode.yaml")
	yaml := `a2a:
  delegation:
    require_on_behalf_of: true
    max_depth: 3
`
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.A2A.Delegation.RequireOnBehalfOf {
		t.Error("require_on_behalf_of not parsed")
	}
	if cfg.A2A.Delegation.MaxDepth != 3 {
		t.Errorf("max_depth = %d, want 3", cfg.A2A.Delegation.MaxDepth)
	}
}

func TestLoad_A2ADelegationZeroValueDisablesChecks(t *testing.T) {
	withTestHome(t)
	path := filepath.Join(t.TempDir(), "ggcode.yaml")
	if err := os.WriteFile(path, []byte("a2a: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.A2A.Delegation.RequireOnBehalfOf || cfg.A2A.Delegation.MaxDepth != 0 {
		t.Errorf("zero value must disable all delegation checks, got %+v", cfg.A2A.Delegation)
	}
}

func TestLoad_NonExistentExpandsEnvDefaults(t *testing.T) {
	withTestHome(t)
	t.Setenv("ZAI_API_KEY", "test-key")
	cfg, err := Load("/nonexistent/path/ggcode.yaml")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got := cfg.Vendors["zai"].APIKey; got != "test-key" {
		t.Fatalf("expected expanded API key, got %q", got)
	}
}

func TestLoad_ExpandsEnvFromShellFilesWhenProcessEnvMissing(t *testing.T) {
	withTestHome(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	original, hadOriginal := os.LookupEnv("ZAI_API_KEY")
	if err := os.Unsetenv("ZAI_API_KEY"); err != nil {
		t.Fatalf("Unsetenv() error = %v", err)
	}
	defer func() {
		if hadOriginal {
			_ = os.Setenv("ZAI_API_KEY", original)
			return
		}
		_ = os.Unsetenv("ZAI_API_KEY")
	}()
	path := filepath.Join(t.TempDir(), "ggcode.yaml")
	content := `
vendor: zai
endpoint: cn-coding-openai
model: glm-5-turbo
vendors:
  zai:
    api_key: ${ZAI_API_KEY}
    endpoints:
      cn-coding-openai:
        protocol: openai
        base_url: https://example.com
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte("export ZAI_API_KEY='shell-value'\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(.zshrc) error = %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got := cfg.Vendors["zai"].APIKey; got != "shell-value" {
		t.Fatalf("expected shell fallback api key, got %q", got)
	}
}

func TestDetectPlaintextAPIKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ggcode.yaml")
	content := `
vendors:
  zai:
    api_key: real-zai
    endpoints:
      cn-coding-openai:
        protocol: openai
        base_url: https://example.com
  openrouter:
    api_key: ${OPENROUTER_API_KEY}
    endpoints:
      api:
        protocol: openai
        base_url: https://example.com
  anthropic:
    endpoints:
      api:
        protocol: anthropic
        base_url: https://example.com
        api_key: endpoint-secret
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	findings, err := DetectPlaintextAPIKeys(path)
	if err != nil {
		t.Fatalf("DetectPlaintextAPIKeys() error = %v", err)
	}
	if len(findings) != 2 {
		t.Fatalf("expected 2 plaintext findings, got %#v", findings)
	}

	foundAnthropic := false
	foundZai := false
	for _, f := range findings {
		if f.Vendor == "anthropic" && f.Endpoint == "api" && f.Section == "vendor" && f.EnvVar == "ANTHROPIC_API_API_KEY" {
			foundAnthropic = true
		}
		if f.Vendor == "zai" && f.Section == "vendor" && f.EnvVar == "ZAI_API_KEY" {
			foundZai = true
		}
	}
	if !foundAnthropic {
		t.Fatalf("missing anthropic endpoint finding in %#v", findings)
	}
	if !foundZai {
		t.Fatalf("missing zai vendor finding in %#v", findings)
	}
}

func TestLoad_NonExistentBootstrapsAnthropicVendorFromEnv(t *testing.T) {
	withTestHome(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANTHROPIC_BASE_URL", "https://open.bigmodel.cn/api/anthropic")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "auth-token")
	t.Setenv("ANTHROPIC_API_KEY", "")

	settingsDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(settingsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	settings := `{"env":{"ANTHROPIC_MODEL":"glm-5-turbo"}}`
	if err := os.WriteFile(filepath.Join(settingsDir, "settings.json"), []byte(settings), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg, err := Load("/nonexistent/path/ggcode.yaml")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Vendor != "zai" {
		t.Fatalf("expected bootstrapped zai vendor, got %q", cfg.Vendor)
	}
	if cfg.Endpoint != "cn-coding-anthropic" {
		t.Fatalf("expected bootstrapped endpoint cn-coding-anthropic, got %q", cfg.Endpoint)
	}
	if cfg.Model != "glm-5-turbo" {
		t.Fatalf("expected model from Claude settings, got %q", cfg.Model)
	}

	ep := cfg.Vendors["zai"].Endpoints["cn-coding-anthropic"]
	if ep.APIKey != "auth-token" {
		t.Fatalf("expected auth token to be used, got %q", ep.APIKey)
	}
}

func TestLoad_NonExistentBootstrapsAnthropicVendorPrefersAuthToken(t *testing.T) {
	withTestHome(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANTHROPIC_BASE_URL", "https://open.bigmodel.cn/api/anthropic")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "auth-token")
	t.Setenv("ANTHROPIC_API_KEY", "api-key")

	cfg, err := Load("/nonexistent/path/ggcode.yaml")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.Vendor != "zai" {
		t.Fatalf("expected zai vendor to be reused, got %q", cfg.Vendor)
	}
	if cfg.Endpoint != "cn-coding-anthropic" {
		t.Fatalf("expected cn-coding-anthropic endpoint, got %q", cfg.Endpoint)
	}
	if got := cfg.Vendors["zai"].Endpoints["cn-coding-anthropic"].APIKey; got != "auth-token" {
		t.Fatalf("expected auth token to be injected, got %q", got)
	}
}

func TestLoad_NonExistentBootstrapsAnthropicVendorDefaultsModel(t *testing.T) {
	withTestHome(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANTHROPIC_BASE_URL", "https://open.bigmodel.cn/api/anthropic")
	t.Setenv("ANTHROPIC_API_KEY", "api-key")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")

	cfg, err := Load("/nonexistent/path/ggcode.yaml")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Model != defaultBootstrapAnthropicModel {
		t.Fatalf("expected default bootstrap model %q, got %q", defaultBootstrapAnthropicModel, cfg.Model)
	}
	if got := cfg.Vendors["zai"].Endpoints["cn-coding-anthropic"].SelectedModel; got != defaultBootstrapAnthropicModel {
		t.Fatalf("expected endpoint selected model %q, got %q", defaultBootstrapAnthropicModel, got)
	}
}

func TestLoad_ExistingLanguageOnlyFileStillBootstrapsAnthropicVendor(t *testing.T) {
	withTestHome(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANTHROPIC_BASE_URL", "https://open.bigmodel.cn/api/anthropic")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "auth-token")
	t.Setenv("ANTHROPIC_API_KEY", "")

	path := filepath.Join(t.TempDir(), "ggcode.yaml")
	if err := os.WriteFile(path, []byte("language: zh-CN\n"), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.FirstRun {
		t.Fatal("expected existing config file not to be marked as first run")
	}
	if cfg.Language != "zh-CN" {
		t.Fatalf("expected persisted language zh-CN, got %q", cfg.Language)
	}
	if cfg.Vendor != "zai" {
		t.Fatalf("expected zai bootstrap vendor, got %q", cfg.Vendor)
	}
}

func TestSaveLanguagePreferenceCreatesMinimalConfig(t *testing.T) {
	withTestHome(t)
	path := filepath.Join(t.TempDir(), "ggcode.yaml")
	cfg := DefaultConfig()
	cfg.FilePath = path
	cfg.FirstRun = true

	if err := cfg.SaveLanguagePreference("zh-CN"); err != nil {
		t.Fatalf("SaveLanguagePreference() error = %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if got := string(data); got != "language: zh-CN\n" {
		t.Fatalf("expected minimal language config, got %q", got)
	}
	if cfg.Language != "zh-CN" {
		t.Fatalf("expected config language to update, got %q", cfg.Language)
	}
	if cfg.FirstRun {
		t.Fatal("expected SaveLanguagePreference to clear first-run flag")
	}
}

func TestSaveLanguagePreferenceSecuresConfigPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not reliable on Windows")
	}

	withTestHome(t)
	dir := filepath.Join(t.TempDir(), "nested")
	path := filepath.Join(dir, "ggcode.yaml")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(path, []byte("language: en\n"), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatalf("Chmod(dir) error = %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("Chmod(path) error = %v", err)
	}

	cfg := DefaultConfig()
	cfg.FilePath = path
	if err := cfg.SaveLanguagePreference("zh-CN"); err != nil {
		t.Fatalf("SaveLanguagePreference() error = %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat(path) error = %v", err)
	}
	if got := info.Mode().Perm(); got != secureConfigFileMode {
		t.Fatalf("config mode = %o, want %o", got, secureConfigFileMode)
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("Stat(dir) error = %v", err)
	}
	if got := dirInfo.Mode().Perm(); got != secureConfigDirMode {
		t.Fatalf("config dir mode = %o, want %o", got, secureConfigDirMode)
	}
}

func TestLoad_BigmodelBaseURLReusesZaiAnthropicEndpoint(t *testing.T) {
	withTestHome(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANTHROPIC_BASE_URL", "https://open.bigmodel.cn/api/anthropic/v1")
	t.Setenv("ANTHROPIC_API_KEY", "test-zai-key")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")

	cfg, err := Load("/nonexistent/path/ggcode.yaml")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Vendor != "zai" {
		t.Fatalf("expected vendor zai for bigmodel URL, got %q", cfg.Vendor)
	}
	if cfg.Endpoint != "cn-coding-anthropic" {
		t.Fatalf("expected endpoint cn-coding-anthropic for bigmodel URL, got %q", cfg.Endpoint)
	}
	ep := cfg.Vendors["zai"].Endpoints["cn-coding-anthropic"]
	if ep.APIKey != "test-zai-key" {
		t.Fatalf("expected API key to be injected into zai endpoint, got %q", ep.APIKey)
	}
}

func TestLoad_BigmodelBaseURLExactMatch(t *testing.T) {
	withTestHome(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANTHROPIC_BASE_URL", "https://open.bigmodel.cn/api/anthropic")
	t.Setenv("ANTHROPIC_API_KEY", "test-zai-key")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")

	cfg, err := Load("/nonexistent/path/ggcode.yaml")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.Vendor != "zai" {
		t.Fatalf("expected vendor zai for exact bigmodel URL, got %q", cfg.Vendor)
	}
	if cfg.Endpoint != "cn-coding-anthropic" {
		t.Fatalf("expected endpoint cn-coding-anthropic for exact bigmodel URL, got %q", cfg.Endpoint)
	}
}

func TestLoad_NonBigmodelURLDoesNotBootstrap(t *testing.T) {
	withTestHome(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANTHROPIC_BASE_URL", "https://api.example.ai")
	t.Setenv("ANTHROPIC_API_KEY", "api-key")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")

	cfg, err := Load("/nonexistent/path/ggcode.yaml")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.Vendor != "zai" {
		t.Fatalf("expected default vendor zai, got %q", cfg.Vendor)
	}
	if cfg.Endpoint != "cn-coding-openai" {
		t.Fatalf("expected default endpoint cn-coding-openai, got %q", cfg.Endpoint)
	}
}

func TestSaveSidebarPreferenceCreatesUIConfig(t *testing.T) {
	withTestHome(t)
	path := filepath.Join(t.TempDir(), "ggcode.yaml")
	cfg := DefaultConfig()
	cfg.FilePath = path

	if err := cfg.SaveSidebarPreference(false); err != nil {
		t.Fatalf("SaveSidebarPreference() error = %v", err)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if loaded.SidebarVisible() {
		t.Fatal("expected persisted sidebar preference to be false")
	}
	if cfg.SidebarVisible() {
		t.Fatal("expected in-memory sidebar preference to update")
	}
}

func TestSidebarVisibleDefaultsToFalse(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.SidebarVisible() {
		t.Fatal("expected sidebar preference to default to false")
	}
}

func TestSaveDefaultModePreferenceCreatesMinimalConfig(t *testing.T) {
	withTestHome(t)
	path := filepath.Join(t.TempDir(), "ggcode.yaml")
	cfg := DefaultConfig()
	cfg.FilePath = path

	if err := cfg.SaveDefaultModePreference("auto"); err != nil {
		t.Fatalf("SaveDefaultModePreference() error = %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if got := string(data); got != "default_mode: auto\n" {
		t.Fatalf("expected minimal default_mode config, got %q", got)
	}
	if cfg.DefaultMode != "auto" {
		t.Fatalf("expected in-memory default mode to update, got %q", cfg.DefaultMode)
	}
}

func TestLoad_InvalidYAML(t *testing.T) {
	withTestHome(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "ggcode.yaml")
	os.WriteFile(path, []byte(":\n  - invalid: ["), 0644)

	_, err := Load(path)
	if err == nil {
		t.Fatal("expected error for invalid YAML")
	}
}

func TestLoad_ValidYAML(t *testing.T) {
	withTestHome(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "ggcode.yaml")
	content := `
extra_prompt: "Custom prompt"
allowed_dirs:
  - /tmp
`
	os.WriteFile(path, []byte(content), 0644)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.ExtraPrompt != "Custom prompt" {
		t.Errorf("expected 'Custom prompt', got %q", cfg.ExtraPrompt)
	}
	if len(cfg.AllowedDirs) != 1 || cfg.AllowedDirs[0] != "/tmp" {
		t.Errorf("expected [/tmp], got %v", cfg.AllowedDirs)
	}
}

func TestLoad_LegacyProviderRejected(t *testing.T) {
	withTestHome(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "ggcode.yaml")
	content := `
provider: unknown
model: test
providers:
  anthropic:
    api_key: key
`
	os.WriteFile(path, []byte(content), 0644)

	_, err := Load(path)
	if err == nil {
		t.Fatal("expected validation error for legacy provider config")
	}
}

func TestLoad_InvalidMaxIterations(t *testing.T) {
	withTestHome(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "ggcode.yaml")
	content := `
vendor: zai
endpoint: cn-coding-openai
model: test
max_iterations: -1
vendors:
  zai:
    api_key: key
    endpoints:
      cn-coding-openai:
        protocol: openai
        base_url: https://example.com
`
	os.WriteFile(path, []byte(content), 0644)

	_, err := Load(path)
	if err == nil {
		t.Fatal("expected validation error for max_iterations")
	}
}

func TestLoad_ZeroMaxIterationsMeansUnlimited(t *testing.T) {
	withTestHome(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "ggcode.yaml")
	content := `
vendor: zai
endpoint: cn-coding-openai
model: test
max_iterations: 0
vendors:
  zai:
    api_key: key
    endpoints:
      cn-coding-openai:
        protocol: openai
        base_url: https://example.com
`
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.MaxIterations != 0 {
		t.Fatalf("expected max_iterations 0 to be preserved, got %d", cfg.MaxIterations)
	}
}

func TestLoad_DefaultUserConfigMigratesLegacyMaxIterations50ToUnlimited(t *testing.T) {
	withTestHome(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	configDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	path := filepath.Join(configDir, "ggcode.yaml")
	content := `
vendor: zai
endpoint: cn-coding-openai
model: test
max_iterations: 50
vendors:
  zai:
    api_key: key
    endpoints:
      cn-coding-openai:
        protocol: openai
        base_url: https://example.com
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg, err := Load(ConfigPath())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.MaxIterations != 0 {
		t.Fatalf("expected legacy max_iterations 50 in default user config to migrate to 0, got %d", cfg.MaxIterations)
	}
}

func TestLoad_ProjectConfigPreservesExplicitMaxIterations50(t *testing.T) {
	withTestHome(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "ggcode.yaml")
	content := `
vendor: zai
endpoint: cn-coding-openai
model: test
max_iterations: 50
vendors:
  zai:
    api_key: key
    endpoints:
      cn-coding-openai:
        protocol: openai
        base_url: https://example.com
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.MaxIterations != 50 {
		t.Fatalf("expected explicit project max_iterations 50 to be preserved, got %d", cfg.MaxIterations)
	}
}

func TestLoad_InvalidDefaultMode(t *testing.T) {
	withTestHome(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "ggcode.yaml")
	content := `
vendor: zai
endpoint: cn-coding-openai
model: test
default_mode: turbo
vendors:
  zai:
    api_key: key
    endpoints:
      cn-coding-openai:
        protocol: openai
        base_url: https://example.com
`
	os.WriteFile(path, []byte(content), 0644)

	_, err := Load(path)
	if err == nil {
		t.Fatal("expected validation error for default_mode")
	}
}

func TestLoad_InvalidToolChoice(t *testing.T) {
	withTestHome(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "ggcode.yaml")
	content := `
vendor: zai
endpoint: cn-coding-openai
model: test
vendors:
  zai:
    api_key: key
    endpoints:
      cn-coding-openai:
        protocol: openai
        base_url: https://example.com
        tool_choice: bogus
`
	os.WriteFile(path, []byte(content), 0644)

	_, err := Load(path)
	if err == nil {
		t.Fatal("expected validation error for tool_choice")
	}
}

func TestLoad_ValidToolChoice(t *testing.T) {
	withTestHome(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "ggcode.yaml")
	content := `
vendor: zai
endpoint: cn-coding-openai
model: test
vendors:
  zai:
    api_key: key
    endpoints:
      cn-coding-openai:
        protocol: openai
        base_url: https://example.com
        tool_choice: required
`
	os.WriteFile(path, []byte(content), 0644)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("unexpected error for valid tool_choice: %v", err)
	}
	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatalf("ResolveActiveEndpoint: %v", err)
	}
	if resolved.ToolChoice != "required" {
		t.Fatalf("expected tool_choice %q, got %q", "required", resolved.ToolChoice)
	}
}

func TestLoad_ValidContextEditing(t *testing.T) {
	withTestHome(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "ggcode.yaml")
	content := `
vendor: zai
endpoint: anthropic-cn
model: test
vendors:
  zai:
    api_key: key
    endpoints:
      anthropic-cn:
        protocol: anthropic
        base_url: https://example.com
        context_editing: all
`
	os.WriteFile(path, []byte(content), 0644)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("unexpected error for valid context_editing: %v", err)
	}
	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatalf("ResolveActiveEndpoint: %v", err)
	}
	if resolved.ContextEditing != "all" {
		t.Fatalf("expected context_editing %q, got %q", "all", resolved.ContextEditing)
	}
}

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	if cfg == nil {
		t.Fatal("DefaultConfig() returned nil")
	}
	if cfg.ExtraPrompt != "" {
		t.Errorf("DefaultConfig() ExtraPrompt should be empty, got %q", cfg.ExtraPrompt)
	}
	if cfg.Vendor == "" || cfg.Endpoint == "" || cfg.Model == "" {
		t.Fatal("DefaultConfig() should set vendor, endpoint, and model")
	}
}

func TestDefaultConfigIncludesBundledVendorCatalog(t *testing.T) {
	cfg := DefaultConfig()

	wantVendors := map[string]string{
		"zai":            "Z.ai",
		"anthropic":      "Anthropic",
		"openai":         "OpenAI",
		"google":         "Google Gemini",
		"groq":           "Groq",
		"mistral":        "Mistral",
		"deepseek":       "DeepSeek",
		"moonshot":       "Moonshot AI",
		"aliyun":         "Aliyun Bailian Coding Plan",
		"kimi":           "Kimi Coding Plan",
		"minimax":        "MiniMax Token Plan",
		"ark":            "Volcengine Ark Coding Plan",
		"github-copilot": "GitHub Copilot",
		"ai-gateway":     "AI Gateway",
	}

	for id, displayName := range wantVendors {
		vendor, ok := cfg.Vendors[id]
		if !ok {
			t.Fatalf("expected default vendor %q to be present", id)
		}
		if vendor.DisplayName != displayName {
			t.Fatalf("expected vendor %q display name %q, got %q", id, displayName, vendor.DisplayName)
		}
		if len(vendor.Endpoints) == 0 {
			t.Fatalf("expected vendor %q to have at least one endpoint", id)
		}
	}

	wantGatewayEndpoints := map[string]string{
		"302ai":          "302.AI",
		"aihubmix":       "AIHubMix",
		"chutes":         "Chutes AI",
		"fireworks":      "Fireworks AI",
		"getgoapi":       "GetGoAPI",
		"nebius":         "Nebius AI Studio",
		"novita":         "Novita AI",
		"nvidia":         "NVIDIA NIM",
		"ollama":         "Ollama Cloud",
		"opencode":       "OpenCode Zen",
		"openrouter":     "OpenRouter",
		"poe":            "Poe",
		"requesty":       "Requesty",
		"siliconflow":    "SiliconFlow",
		"siliconflow-cn": "SiliconFlow (CN)",
		"together":       "Together AI",
		"perplexity":     "Perplexity",
		"vercel":         "Vercel AI Gateway",
	}
	gw := cfg.Vendors["ai-gateway"]
	for id, displayName := range wantGatewayEndpoints {
		ep, ok := gw.Endpoints[id]
		if !ok {
			t.Fatalf("expected ai-gateway endpoint %q to be present", id)
		}
		if ep.DisplayName != displayName {
			t.Fatalf("expected ai-gateway endpoint %q display name %q, got %q", id, displayName, ep.DisplayName)
		}
	}

	if got := cfg.Vendors["google"].Endpoints["api"].Protocol; got != "gemini" {
		t.Fatalf("expected google vendor to use gemini protocol, got %q", got)
	}
	if got := cfg.Vendors["anthropic"].Endpoints["api"].Protocol; got != "anthropic" {
		t.Fatalf("expected anthropic vendor to use anthropic protocol, got %q", got)
	}
	if got := cfg.Vendors["ai-gateway"].Endpoints["openrouter"].Protocol; got != "openai" {
		t.Fatalf("expected openrouter endpoint to use openai-compatible protocol, got %q", got)
	}
}

func TestResolveActiveEndpointUsesExplicitContextWindow(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Vendor = "openai"
	cfg.Endpoint = "api"
	cfg.Model = "gpt-4o-mini"
	cfg.Vendors["openai"].Endpoints["api"] = EndpointConfig{
		DisplayName:   "OpenAI API",
		Protocol:      "openai",
		BaseURL:       "https://api.openai.com/v1",
		DefaultModel:  "gpt-4o-mini",
		SelectedModel: "gpt-4o-mini",
		ContextWindow: 64000,
		MaxTokens:     4096,
	}

	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatalf("ResolveActiveEndpoint() error = %v", err)
	}
	if resolved.ContextWindow != 64000 {
		t.Fatalf("expected explicit context window 64000 to override inferred model value, got %d", resolved.ContextWindow)
	}
}

func TestResolveActiveEndpointInfersContextWindowFromModel(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Vendor = "ai-gateway"
	cfg.Endpoint = "perplexity"
	cfg.Model = "llama-3.1-sonar-small-128k-online"

	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatalf("ResolveActiveEndpoint() error = %v", err)
	}
	if resolved.ContextWindow != 128000 {
		t.Fatalf("expected inferred context window 128000, got %d", resolved.ContextWindow)
	}
}

func TestResolveActiveEndpointInfersGLMCapabilities(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Vendor = "zai"
	cfg.Endpoint = "cn-coding-openai"
	cfg.Model = "glm-5.1"
	cfg.Vendors["zai"].Endpoints["cn-coding-openai"] = EndpointConfig{
		DisplayName:   "CN Coding Plan",
		Protocol:      "openai",
		BaseURL:       "https://open.bigmodel.cn/api/coding/paas/v4",
		DefaultModel:  "glm-5-turbo",
		SelectedModel: "glm-5-turbo",
		Models:        []string{"glm-5.1"},
	}

	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatalf("ResolveActiveEndpoint() error = %v", err)
	}
	if resolved.ContextWindow != 204800 {
		t.Fatalf("expected GLM context window 204800, got %d", resolved.ContextWindow)
	}
	if resolved.MaxTokens != 131072 {
		t.Fatalf("expected GLM max output 131072, got %d", resolved.MaxTokens)
	}
	if resolved.SupportsVision {
		t.Fatal("expected GLM coding endpoint to default to non-vision")
	}
}

func TestResolveActiveEndpointInfersVisionSupport(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Vendor = "openai"
	cfg.Endpoint = "api"
	cfg.Model = "gpt-4o"

	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatalf("ResolveActiveEndpoint() error = %v", err)
	}
	if !resolved.SupportsVision {
		t.Fatal("expected gpt-4o endpoint to infer vision support")
	}
}

func TestResolveActiveEndpointInfersKimiVisionSupport(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Vendor = "kimi"
	cfg.Endpoint = "coding-openai"
	cfg.Model = "kimi-k2.5"

	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatalf("ResolveActiveEndpoint() error = %v", err)
	}
	if !resolved.SupportsVision {
		t.Fatal("expected kimi-k2.5 endpoint to infer vision support")
	}
}

func TestResolveActiveEndpointInfersQwenVisionSupport(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Vendor = "openai"
	cfg.Endpoint = "api"
	cfg.Model = "qwen3.6-plus"

	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatalf("ResolveActiveEndpoint() error = %v", err)
	}
	if !resolved.SupportsVision {
		t.Fatal("expected qwen3.6-plus endpoint to infer vision support")
	}
}

func TestResolveActiveEndpointInfersGLMVVisionSupport(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Vendor = "openai"
	cfg.Endpoint = "api"
	cfg.Model = "glm-4v-plus"

	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatalf("ResolveActiveEndpoint() error = %v", err)
	}
	if !resolved.SupportsVision {
		t.Fatal("expected glm-4v-plus endpoint to infer vision support")
	}
}

func TestResolveActiveEndpointInfersXiaoMiMIMOCapabilities(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Vendor = "xiaomi-mimo"
	cfg.Endpoint = "cn-openai"
	cfg.Model = "MiMo-V2.5"

	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatalf("ResolveActiveEndpoint() error = %v", err)
	}
	if resolved.ContextWindow != 1_048_576 {
		t.Fatalf("expected MiMo-V2.5 context window 1048576, got %d", resolved.ContextWindow)
	}
	if !resolved.SupportsVision {
		t.Fatal("expected MiMo-V2.5 endpoint to infer vision support")
	}
}

func TestDefaultConfigUsesGLMCapabilitiesForZaiCatalog(t *testing.T) {
	cfg := DefaultConfig()
	// Endpoint-level limits stay automatic (#limits-precedence): the default
	// model's capabilities must come out of the resolution chain.
	if cw, mt := resolvedDefaultLimits(t, cfg, "zai", "cn-coding-openai"); cw != 200000 || mt != 131072 {
		t.Fatalf("expected default ZAI coding model glm-5-turbo to resolve to 200000 / 131072, got %d / %d", cw, mt)
	}
	if cfg.Vendors["zai"].Endpoints["cn-coding-anthropic"].DefaultModel != "glm-5-turbo" {
		t.Fatalf("expected anthropic endpoint default model glm-5-turbo")
	}
}

func TestDefaultConfigIncludesKimiCodingPlanCapabilities(t *testing.T) {
	cfg := DefaultConfig()
	ep := cfg.Vendors["kimi"].Endpoints["coding-openai"]
	if ep.DefaultModel != "kimi-for-coding" {
		t.Fatalf("expected kimi default model kimi-for-coding, got %q", ep.DefaultModel)
	}
	if cw, mt := resolvedDefaultLimits(t, cfg, "kimi", "coding-openai"); cw != 1048576 || mt != 32768 {
		t.Fatalf("expected kimi default model to resolve to context 1048576 / max 32768, got %d / %d", cw, mt)
	}
}

func TestDefaultConfigIncludesAliyunBailianCodingPlanCapabilities(t *testing.T) {
	cfg := DefaultConfig()
	openai := cfg.Vendors["aliyun"].Endpoints["coding-openai"]
	if openai.BaseURL != "https://coding.dashscope.aliyuncs.com/v1" {
		t.Fatalf("expected aliyun openai base url, got %q", openai.BaseURL)
	}
	if openai.DefaultModel != "qwen3-coder-plus" {
		t.Fatalf("expected aliyun default model qwen3-coder-plus, got %q", openai.DefaultModel)
	}
	if openai.Protocol != "openai" {
		t.Fatalf("expected aliyun openai protocol, got %q", openai.Protocol)
	}
	anthropic := cfg.Vendors["aliyun"].Endpoints["coding-anthropic"]
	if anthropic.BaseURL != "https://coding.dashscope.aliyuncs.com/apps/anthropic" {
		t.Fatalf("expected aliyun anthropic base url, got %q", anthropic.BaseURL)
	}
	if anthropic.Protocol != "anthropic" {
		t.Fatalf("expected aliyun anthropic protocol, got %q", anthropic.Protocol)
	}
}

func TestDefaultConfigIncludesAdditionalOpenAICompatibleVendors(t *testing.T) {
	cfg := DefaultConfig()
	gw := cfg.Vendors["ai-gateway"]
	cases := map[string]string{
		"aihubmix": "https://aihubmix.com/v1",
		"getgoapi": "https://api.getgoapi.com/v1",
		"novita":   "https://api.novita.ai/openai/v1",
		"requesty": "https://router.requesty.ai/v1",
		"vercel":   "https://ai-gateway.vercel.sh/v1",
	}
	for epID, baseURL := range cases {
		ep := gw.Endpoints[epID]
		if ep.Protocol != "openai" {
			t.Fatalf("expected %s protocol openai, got %q", epID, ep.Protocol)
		}
		if ep.BaseURL != baseURL {
			t.Fatalf("expected %s base url %q, got %q", epID, baseURL, ep.BaseURL)
		}
	}
}

func TestResolveActiveEndpointLoadsCopilotOAuthState(t *testing.T) {
	withTestHome(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	store := auth.DefaultStore()
	if err := store.Save(&auth.Info{
		ProviderID:    auth.ProviderGitHubCopilot,
		Type:          "oauth",
		AccessToken:   "copilot-token",
		EnterpriseURL: "ghe.example.com",
	}); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	cfg := DefaultConfig()
	cfg.Vendor = auth.ProviderGitHubCopilot
	cfg.Endpoint = "enterprise"
	cfg.Model = "gpt-4o"

	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatalf("ResolveActiveEndpoint() error = %v", err)
	}
	if resolved.Protocol != "copilot" {
		t.Fatalf("expected copilot protocol, got %q", resolved.Protocol)
	}
	if resolved.AuthType != "oauth" {
		t.Fatalf("expected oauth auth type, got %q", resolved.AuthType)
	}
	if resolved.APIKey != "copilot-token" {
		t.Fatalf("expected oauth access token, got %q", resolved.APIKey)
	}
	if resolved.BaseURL != "https://copilot-api.ghe.example.com" {
		t.Fatalf("expected enterprise copilot base URL, got %q", resolved.BaseURL)
	}
}

func TestDefaultConfigIncludesMiniMaxTokenPlanCapabilities(t *testing.T) {
	cfg := DefaultConfig()
	ep := cfg.Vendors["minimax"].Endpoints["token-plan-openai"]
	if ep.DefaultModel != "MiniMax-M2.7" {
		t.Fatalf("expected minimax default model MiniMax-M2.7, got %q", ep.DefaultModel)
	}
	if cw, mt := resolvedDefaultLimits(t, cfg, "minimax", "token-plan-openai"); cw != 204800 || mt != 131072 {
		t.Fatalf("expected minimax token plan default to resolve to context 204800 / max 131072, got %d / %d", cw, mt)
	}
	global := cfg.Vendors["minimax"].Endpoints["global-openai"]
	if global.BaseURL != "https://api.minimax.io/v1" {
		t.Fatalf("expected minimax global openai base url, got %q", global.BaseURL)
	}
	if global.DefaultModel != "MiniMax-M2.7" {
		t.Fatalf("expected minimax global default model MiniMax-M2.7, got %q", global.DefaultModel)
	}
	if cw, mt := resolvedDefaultLimits(t, cfg, "minimax", "global-openai"); cw != 204800 || mt != 131072 {
		t.Fatalf("expected minimax global default to resolve to context 204800 / max 131072, got %d / %d", cw, mt)
	}
}

func TestDefaultConfigIncludesArkCodingPlanCapabilities(t *testing.T) {
	cfg := DefaultConfig()
	openai := cfg.Vendors["ark"].Endpoints["coding-openai"]
	if openai.BaseURL != "https://ark.cn-beijing.volces.com/api/coding/v3" {
		t.Fatalf("expected ark openai base url, got %q", openai.BaseURL)
	}
	if openai.DefaultModel != "ark-code-latest" {
		t.Fatalf("expected ark default model ark-code-latest, got %q", openai.DefaultModel)
	}
	if cw, mt := resolvedDefaultLimits(t, cfg, "ark", "coding-openai"); cw != 200000 || mt != 16384 {
		t.Fatalf("expected ark default model to resolve to context 200000 / max 16384, got %d / %d", cw, mt)
	}
	anthropic := cfg.Vendors["ark"].Endpoints["coding-anthropic"]
	if anthropic.BaseURL != "https://ark.cn-beijing.volces.com/api/coding" {
		t.Fatalf("expected ark anthropic base url, got %q", anthropic.BaseURL)
	}
	if cw, _ := resolvedDefaultLimits(t, cfg, "ark", "coding-anthropic"); cw != 200000 {
		t.Fatalf("expected ark anthropic default model to resolve to context 200000, got %d", cw)
	}
}

func TestUpsertMCPServerReplacesByName(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MCPServers = []MCPServerConfig{{
		Name:    "12306-mcp",
		Type:    "stdio",
		Command: "old",
	}}

	replaced := cfg.UpsertMCPServer(MCPServerConfig{
		Name:    "12306-mcp",
		Type:    "stdio",
		Command: "npx",
		Args:    []string{"-y", "12306-mcp", "stdio"},
	})
	if !replaced {
		t.Fatal("expected existing MCP server to be replaced")
	}
	if len(cfg.MCPServers) != 1 || cfg.MCPServers[0].Command != "npx" {
		t.Fatalf("unexpected MCP server list after replace: %+v", cfg.MCPServers)
	}
}

func TestRemoveMCPServerRemovesByName(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MCPServers = []MCPServerConfig{
		{Name: "one", Type: "stdio", Command: "a"},
		{Name: "two", Type: "stdio", Command: "b"},
	}

	if !cfg.RemoveMCPServer("one") {
		t.Fatal("expected RemoveMCPServer to remove existing server")
	}
	if len(cfg.MCPServers) != 1 || cfg.MCPServers[0].Name != "two" {
		t.Fatalf("unexpected MCP servers after remove: %+v", cfg.MCPServers)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && searchString(s, sub)
}

func searchString(s, sub string) bool {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func testConfigWithVendor() *Config {
	cfg := DefaultConfig()
	cfg.Vendors = map[string]VendorConfig{
		"zai": {
			DisplayName: "Z.ai",
			APIKey:      "${ZAI_API_KEY}",
			Endpoints: map[string]EndpointConfig{
				"cn-coding-openai": {
					Protocol: "openai",
					BaseURL:  "https://open.bigmodel.cn/api/paas/v4",
					APIKey:   "${ZAI_API_KEY}",
				},
			},
		},
	}
	return cfg
}

func TestAddEndpoint(t *testing.T) {
	cfg := testConfigWithVendor()
	if err := cfg.AddEndpoint("zai", "my-custom", "openai", "https://api.example.com/v1", "sk-test-key"); err != nil {
		t.Fatal(err)
	}
	ep, ok := cfg.Vendors["zai"].Endpoints["my-custom"]
	if !ok {
		t.Fatal("endpoint not created")
	}
	if ep.Protocol != "openai" {
		t.Errorf("expected protocol=openai, got %s", ep.Protocol)
	}
	if ep.BaseURL != "https://api.example.com/v1" {
		t.Errorf("unexpected base_url: %s", ep.BaseURL)
	}

	if ep.APIKey == "" {
		t.Error("expected non-empty api_key")
	}
}

func TestAddEndpointWithoutAPIKey(t *testing.T) {
	cfg := testConfigWithVendor()
	if err := cfg.AddEndpoint("zai", "no-key", "anthropic", "https://api.anthropic.com", ""); err != nil {
		t.Fatal(err)
	}
	ep := cfg.Vendors["zai"].Endpoints["no-key"]
	if ep.APIKey != "" {
		t.Errorf("expected empty api_key, got %s", ep.APIKey)
	}
}

func TestAddEndpointInvalidVendor(t *testing.T) {
	cfg := testConfigWithVendor()
	err := cfg.AddEndpoint("nonexistent", "ep", "openai", "https://example.com", "")
	if err == nil {
		t.Error("expected error for nonexistent vendor")
	}
}

func TestAddEndpointWithEnvRef(t *testing.T) {
	cfg := testConfigWithVendor()
	if err := cfg.AddEndpoint("zai", "envref", "openai", "https://example.com", "${MY_KEY}"); err != nil {
		t.Fatal(err)
	}
	ep := cfg.Vendors["zai"].Endpoints["envref"]
	if ep.APIKey != "${MY_KEY}" {
		t.Errorf("expected env ref to pass through, got %s", ep.APIKey)
	}
}

func TestRemoveEndpoint(t *testing.T) {
	cfg := testConfigWithVendor()

	cfg.AddEndpoint("zai", "temp", "openai", "https://example.com", "sk-test")
	if _, ok := cfg.Vendors["zai"].Endpoints["temp"]; !ok {
		t.Fatal("endpoint not created")
	}
	if err := cfg.RemoveEndpoint("zai", "temp"); err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Vendors["zai"].Endpoints["temp"]; ok {
		t.Error("endpoint should be removed")
	}
}

func TestRemoveEndpointNonExistent(t *testing.T) {
	cfg := testConfigWithVendor()
	err := cfg.RemoveEndpoint("zai", "nonexistent")
	if err == nil {
		t.Error("expected error for nonexistent endpoint")
	}
}

func TestEndpointAPIKeyFallbackToVendor(t *testing.T) {
	cfg := testConfigWithVendor()

	t.Setenv("ZAI_API_KEY", "sk-vendor-test-key")
	vc := cfg.Vendors["zai"]
	vc.APIKey = "${ZAI_API_KEY}"

	vc.Endpoints["fallback-ep"] = EndpointConfig{Protocol: "openai", BaseURL: "https://example.com"}
	cfg.Vendors["zai"] = vc

	cfg.Vendor = "zai"
	cfg.Endpoint = "fallback-ep"

	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatal(err)
	}

	if resolved.APIKey != "sk-vendor-test-key" {
		t.Errorf("expected expanded vendor key, got %s", resolved.APIKey)
	}
}

func TestEndpointAPIKeyOverridesVendor(t *testing.T) {
	cfg := testConfigWithVendor()
	vc := cfg.Vendors["zai"]
	vc.APIKey = "${ZAI_API_KEY}"

	t.Setenv("ENDPOINT_OVERRIDDEN_KEY", "sk-endpoint-override-value")
	vc.Endpoints["override-ep"] = EndpointConfig{
		Protocol: "openai",
		BaseURL:  "https://example.com",
		APIKey:   "${ENDPOINT_OVERRIDDEN_KEY}",
	}
	cfg.Vendors["zai"] = vc

	cfg.Vendor = "zai"
	cfg.Endpoint = "override-ep"

	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatal(err)
	}

	if resolved.APIKey != "sk-endpoint-override-value" {
		t.Errorf("expected expanded endpoint key, got %s", resolved.APIKey)
	}
}

func TestEndpointAPIKeyUnresolvableFallsBackToVendor(t *testing.T) {
	cfg := testConfigWithVendor()
	t.Setenv("ZAI_API_KEY", "sk-vendor-fallback-key")
	vc := cfg.Vendors["zai"]
	vc.APIKey = "${ZAI_API_KEY}"

	vc.Endpoints["broken-ep"] = EndpointConfig{
		Protocol: "openai",
		BaseURL:  "https://example.com",
		APIKey:   "${NONEXISTENT_ENDPOINT_KEY}",
	}
	cfg.Vendors["zai"] = vc

	cfg.Vendor = "zai"
	cfg.Endpoint = "broken-ep"

	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatal(err)
	}

	if resolved.APIKey != "sk-vendor-fallback-key" {
		t.Errorf("expected expanded vendor fallback key, got %s", resolved.APIKey)
	}
}

func TestMergeDefaultEndpoints_AddsMissingEndpoint(t *testing.T) {
	cfg := DefaultConfig()

	delete(cfg.Vendors["zai"].Endpoints, "global-api-openai")

	mergeDefaultEndpoints(cfg, DefaultConfig())

	ep, ok := cfg.Vendors["zai"].Endpoints["global-api-openai"]
	if !ok {
		t.Fatal("expected global-api-openai to be added back")
	}
	if ep.BaseURL != "https://api.z.ai/api/paas/v4" {
		t.Fatalf("expected correct base_url, got %s", ep.BaseURL)
	}
}

func TestMergeDefaultEndpoints_FixesPlaceholderURL(t *testing.T) {
	cfg := DefaultConfig()
	vc := cfg.Vendors["zai"]

	vc.Endpoints["global-api-openai"] = EndpointConfig{
		Protocol: "openai",
		BaseURL:  "https://your-global-api-endpoint.example.com/v1",
		Models:   []string{"glm-5-turbo", "custom-model"},
	}
	cfg.Vendors["zai"] = vc

	mergeDefaultEndpoints(cfg, DefaultConfig())

	ep := cfg.Vendors["zai"].Endpoints["global-api-openai"]
	if ep.BaseURL != "https://api.z.ai/api/paas/v4" {
		t.Fatalf("expected placeholder to be fixed, got %s", ep.BaseURL)
	}

	found := false
	for _, m := range ep.Models {
		if m == "custom-model" {
			found = true
		}
	}
	if !found {
		t.Fatal("expected user model customizations to be preserved")
	}
}

func TestMergeDefaultEndpoints_PreservesRealURL(t *testing.T) {
	cfg := DefaultConfig()
	vc := cfg.Vendors["zai"]

	vc.Endpoints["global-api-openai"] = EndpointConfig{
		Protocol: "openai",
		BaseURL:  "https://my-custom-proxy.example.com/v1",
		Models:   []string{"glm-5-turbo"},
	}
	cfg.Vendors["zai"] = vc

	mergeDefaultEndpoints(cfg, DefaultConfig())

	ep := cfg.Vendors["zai"].Endpoints["global-api-openai"]
	if ep.BaseURL != "https://my-custom-proxy.example.com/v1" {
		t.Fatalf("expected custom URL to be preserved, got %s", ep.BaseURL)
	}
}

func TestResolveEndpointExpandsEnvRef(t *testing.T) {

	cfg := testConfigWithVendor()
	t.Setenv("MY_TEST_EP_KEY", "sk-actual-ep-value")
	vc := cfg.Vendors["zai"]
	vc.Endpoints["test-ep"] = EndpointConfig{
		Protocol: "openai",
		BaseURL:  "https://example.com",
		APIKey:   "${MY_TEST_EP_KEY}",
	}
	cfg.Vendors["zai"] = vc
	cfg.Vendor = "zai"
	cfg.Endpoint = "test-ep"

	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatal(err)
	}
	if resolved.APIKey != "sk-actual-ep-value" {
		t.Errorf("expected expanded key, got %q", resolved.APIKey)
	}
}

func TestResolveEndpointEmptyEndpointKeyUsesVendorKey(t *testing.T) {

	cfg := testConfigWithVendor()
	t.Setenv("VENDOR_KEY_TEST", "sk-vendor-expanded")
	vc := cfg.Vendors["zai"]
	vc.APIKey = "${VENDOR_KEY_TEST}"
	vc.Endpoints["no-key-ep"] = EndpointConfig{
		Protocol: "openai",
		BaseURL:  "https://example.com",
	}
	cfg.Vendors["zai"] = vc
	cfg.Vendor = "zai"
	cfg.Endpoint = "no-key-ep"

	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatal(err)
	}
	if resolved.APIKey != "sk-vendor-expanded" {
		t.Errorf("expected expanded vendor key, got %q", resolved.APIKey)
	}
}

func TestResolveEndpointBothKeysUnresolvable(t *testing.T) {

	cfg := testConfigWithVendor()
	vc := cfg.Vendors["zai"]
	vc.APIKey = "${TOTALLY_MISSING_VENDOR_KEY}"
	vc.Endpoints["bad-ep"] = EndpointConfig{
		Protocol: "openai",
		BaseURL:  "https://example.com",
		APIKey:   "${TOTALLY_MISSING_EP_KEY}",
	}
	cfg.Vendors["zai"] = vc
	cfg.Vendor = "zai"
	cfg.Endpoint = "bad-ep"

	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatal(err)
	}

	if resolved.APIKey == "" {
		t.Error("expected non-empty key ref, got empty string")
	}
	if resolved.APIKey == "${TOTALLY_MISSING_EP_KEY}" {

		t.Logf("unresolvable key remains as ref: %s", resolved.APIKey)
	}
}

func TestResolveEndpointPlaintextKeyNotExpanded(t *testing.T) {

	cfg := testConfigWithVendor()
	vc := cfg.Vendors["zai"]
	vc.Endpoints["plain-ep"] = EndpointConfig{
		Protocol: "openai",
		BaseURL:  "https://example.com",
		APIKey:   "sk-plain-text-key-12345",
	}
	cfg.Vendors["zai"] = vc
	cfg.Vendor = "zai"
	cfg.Endpoint = "plain-ep"

	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatal(err)
	}
	if resolved.APIKey != "sk-plain-text-key-12345" {
		t.Errorf("expected plain key, got %q", resolved.APIKey)
	}
}

func TestResolveEndpointSetEndpointAPIKeyThenResolve(t *testing.T) {
	withTestHome(t)

	cfg := testConfigWithVendor()
	vc := cfg.Vendors["zai"]
	vc.Endpoints["live-ep"] = EndpointConfig{
		Protocol: "openai",
		BaseURL:  "https://example.com",
	}
	cfg.Vendors["zai"] = vc
	cfg.Vendor = "zai"
	cfg.Endpoint = "live-ep"

	err := cfg.SetEndpointAPIKey("zai", "live-ep", "sk-user-input-key", false)
	if err != nil {
		t.Fatal(err)
	}

	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatal(err)
	}
	if resolved.APIKey != "sk-user-input-key" {
		t.Errorf("expected expanded user key, got %q", resolved.APIKey)
	}
}

func TestResolveEndpointSetVendorAPIKeyThenResolve(t *testing.T) {
	withTestHome(t)

	cfg := testConfigWithVendor()
	vc := cfg.Vendors["zai"]
	vc.Endpoints["vendor-ep"] = EndpointConfig{
		Protocol: "openai",
		BaseURL:  "https://example.com",
	}
	cfg.Vendors["zai"] = vc
	cfg.Vendor = "zai"
	cfg.Endpoint = "vendor-ep"

	err := cfg.SetEndpointAPIKey("zai", "vendor-ep", "sk-vendor-input-key", true)
	if err != nil {
		t.Fatal(err)
	}

	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatal(err)
	}
	if resolved.APIKey != "sk-vendor-input-key" {
		t.Errorf("expected expanded vendor key, got %q", resolved.APIKey)
	}
}

func TestNormalizedConfigLanguage(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{

		{"zh", "zh-CN"},
		{"zh-CN", "zh-CN"},
		{"zh_HANS", "zh-CN"},
		{"cn", "zh-CN"},

		{"zh-TW", "zh-TW"},
		{"zh_HK", "zh-TW"},
		{"tw", "zh-TW"},

		{"fr", "fr"},
		{"fr-FR", "fr"},
		{"french", "fr"},
		{"fr_FR.UTF-8", "fr"},

		{"ja", "ja"},
		{"ko-KR", "ko"},
		{"es", "es"},
		{"de-DE", "de"},
		{"ru", "ru"},
		{"pt-BR", "pt"},
		{"vi", "vi"},

		{"", "en"},
		{"xx", "en"},
		{"klingon", "en"},
	}
	for _, tc := range cases {
		if got := normalizedConfigLanguage(tc.in); got != tc.want {
			t.Errorf("normalizedConfigLanguage(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestBuildReplyLanguageGuidance(t *testing.T) {
	cases := []struct {
		lang    string
		wantSub string
	}{
		{"zh", "Simplified Chinese"},
		{"zh-TW", "Traditional Chinese"},
		{"fr", "French"},
		{"fr-FR", "French"},
		{"de", "German"},
		{"ja", "Japanese"},
		{"ko", "Korean"},
		{"es", "Spanish"},
		{"ru", "Russian"},
		{"pt", "Portuguese"},
		{"vi", "Vietnamese"},
		{"", "English"},
		{"unknown-lang", "English"},
	}
	for _, tc := range cases {
		got := buildReplyLanguageGuidance(tc.lang)
		if got == "" {
			t.Errorf("buildReplyLanguageGuidance(%q) returned empty", tc.lang)
			continue
		}
		if !strings.Contains(got, tc.wantSub) {
			t.Errorf("buildReplyLanguageGuidance(%q) = %q, want substring %q", tc.lang, got, tc.wantSub)
		}

		if !strings.Contains(got, "follow the user's current request") {
			t.Errorf("buildReplyLanguageGuidance(%q) missing per-turn override clause: %q", tc.lang, got)
		}
	}
}

func TestMergeDefaultEndpointsDeterministic(t *testing.T) {
	build := func() *Config {
		cfg := DefaultConfig()
		def := DefaultConfig()
		cfg.Vendors["openrouter"] = VendorConfig{Endpoints: map[string]EndpointConfig{
			"beta": {Protocol: "openai"}, "alpha": {Protocol: "openai"}, "zeta": {Protocol: "openai"},
		}}
		cfg.Vendors["ai-gateway"] = VendorConfig{Endpoints: map[string]EndpointConfig{}}
		mergeDefaultEndpoints(cfg, def)
		return cfg
	}
	first := build()
	ep, ok := first.Vendors["ai-gateway"].Endpoints["openrouter"]
	if !ok {
		t.Fatal("openrouter endpoint not merged")
	}

	for i := 0; i < 50; i++ {
		again := build()
		got := again.Vendors["ai-gateway"].Endpoints["openrouter"]
		if got.BaseURL != ep.BaseURL || got.Protocol != ep.Protocol {
			t.Fatalf("nondeterministic merge: run %d picked %v/%v, want %v/%v", i, got.BaseURL, got.Protocol, ep.BaseURL, ep.Protocol)
		}
	}
}

func TestConfigSandboxSectionParse(t *testing.T) {
	src := `
vendor: zai
sandbox:
  enabled: true
  allow_network: false
  extra_write_paths:
    - ~/go/pkg/mod
    - ~/.cache/go-build
`
	var cfg Config
	if err := yaml.Unmarshal([]byte(src), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !cfg.Sandbox.Enabled {
		t.Fatal("sandbox.enabled must parse")
	}
	if cfg.Sandbox.AllowNetwork == nil || *cfg.Sandbox.AllowNetwork {
		t.Fatalf("sandbox.allow_network: false must parse as false, got %v", cfg.Sandbox.AllowNetwork)
	}
	if len(cfg.Sandbox.ExtraWritePaths) != 2 || cfg.Sandbox.ExtraWritePaths[0] != "~/go/pkg/mod" {
		t.Fatalf("extra_write_paths parse mismatch: %v", cfg.Sandbox.ExtraWritePaths)
	}

	var def Config
	if err := yaml.Unmarshal([]byte("vendor: zai\n"), &def); err != nil {
		t.Fatalf("unmarshal default: %v", err)
	}
	if def.Sandbox.Enabled || def.Sandbox.AllowNetwork != nil || len(def.Sandbox.ExtraWritePaths) != 0 {
		t.Fatalf("absent sandbox section must be zero value, got %+v", def.Sandbox)
	}
}

func TestResolveEndpointLogprobsPassThrough(t *testing.T) {
	cfg := testConfigWithVendor()
	vc := cfg.Vendors["zai"]
	vc.Endpoints["lp-ep"] = EndpointConfig{
		Protocol: "openai",
		BaseURL:  "https://example.com",
		Logprobs: true,
	}
	cfg.Vendors["zai"] = vc
	cfg.Vendor = "zai"
	cfg.Endpoint = "lp-ep"

	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatal(err)
	}
	if !resolved.Logprobs {
		t.Fatal("expected resolved endpoint Logprobs=true")
	}

	cfg.Endpoint = "cn-coding-openai"
	resolved2, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		t.Fatal(err)
	}
	if resolved2.Logprobs {
		t.Fatal("expected Logprobs=false by default")
	}
}

func TestLoad_WatchSection(t *testing.T) {
	withTestHome(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "ggcode.yaml")
	yaml := "watch:\n" +
		"  - globs: [\"internal/permission/*_test.go\", \"cmd/*.go\"]\n" +
		"    prompt: \"run tests for {files}\"\n" +
		"    queue_if_busy: true\n" +
		"    cooldown_sec: 30\n"
	if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(cfg.Watch) != 1 {
		t.Fatalf("expected 1 watch trigger, got %d", len(cfg.Watch))
	}
	w := cfg.Watch[0]
	if len(w.Globs) != 2 || w.Globs[0] != "internal/permission/*_test.go" {
		t.Errorf("globs not parsed: %v", w.Globs)
	}
	if w.Prompt != "run tests for {files}" || !w.QueueIfBusy || w.CooldownSec != 30 {
		t.Errorf("trigger fields wrong: %+v", w)
	}
}

// S6#39 (D5): idle maintenance was removed, so a config file that still
// carries `idle:` must load (never reject the file), ignore the key, warn on
// stderr and record a startup notice naming the key and the fix; a file
// without the key records nothing.
func TestLoad_IdleKeyIsIgnoredWithNotice(t *testing.T) {
	withTestHome(t)
	// Drain any notice an earlier Load in this process recorded.
	_ = DeprecatedKeyNotices()
	dir := t.TempDir()
	path := filepath.Join(dir, "ggcode.yaml")
	yaml := "idle:\n" +
		"  enabled: true\n" +
		"  after_min: 15\n" +
		"  precompact_ratio: 0.7\n"
	if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	stderr := captureStderr(t)
	cfg, err := Load(path)
	stderrDone := stderr()
	if err != nil {
		t.Fatalf("Load() with a stale idle section must succeed, error = %v", err)
	}
	if cfg == nil {
		t.Fatal("Load() returned no config")
	}
	for _, want := range []string{"warning:", "'idle'", "ignored", path} {
		if !strings.Contains(stderrDone, want) {
			t.Errorf("stderr must contain %q, got:\n%s", want, stderrDone)
		}
	}
	notices := DeprecatedKeyNotices()
	if len(notices) != 1 {
		t.Fatalf("deprecated-key notices = %q, want exactly one", notices)
	}
	for _, want := range []string{"idle", "ignored", "remove", path} {
		if !strings.Contains(notices[0], want) {
			t.Errorf("notice must contain %q, got %q", want, notices[0])
		}
	}
	// Consumed once: the accessor clears what it returned.
	if again := DeprecatedKeyNotices(); len(again) != 0 {
		t.Fatalf("notices after consuming = %q, want none", again)
	}

	path2 := filepath.Join(dir, "empty.yaml")
	if err := os.WriteFile(path2, []byte("extra_prompt: \"x\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stderr = captureStderr(t)
	if _, err := Load(path2); err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got := stderr(); strings.Contains(got, "idle") {
		t.Errorf("a config without the idle key must not warn about it, got:\n%s", got)
	}
	if notices := DeprecatedKeyNotices(); len(notices) != 0 {
		t.Fatalf("a config without the idle key recorded notices %q", notices)
	}
}

// D5 follow-up: a config that still carries `idle` is Load-ed again on every
// hot reload. Each Load still warns on stderr (the user may have missed the
// earlier one), but the startup notice is recorded once per file and key -
// after startup drained the notices once, reloads must not grow the slice
// again.
func TestLoad_IdleKeyNoticeIsRecordedOnceAcrossReloads(t *testing.T) {
	withTestHome(t)
	// Drain any notice an earlier Load in this process recorded.
	_ = DeprecatedKeyNotices()
	path := filepath.Join(t.TempDir(), "ggcode.yaml")
	if err := os.WriteFile(path, []byte("idle:\n  enabled: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stderr := captureStderr(t)
	for i := 1; i <= 2; i++ {
		if _, err := Load(path); err != nil {
			t.Fatalf("Load #%d error = %v", i, err)
		}
	}
	got := stderr()
	if n := strings.Count(got, "is ignored"); n != 2 {
		t.Fatalf("stderr must warn once per Load (2), got %d:\n%s", n, got)
	}
	notices := DeprecatedKeyNotices()
	if len(notices) != 1 {
		t.Fatalf("deprecated-key notices after two Loads of the same file = %q, want exactly one", notices)
	}
	for _, want := range []string{"'idle'", path} {
		if !strings.Contains(notices[0], want) {
			t.Errorf("notice must contain %q, got %q", want, notices[0])
		}
	}
	// A different file with the same key is a different notice.
	other := filepath.Join(t.TempDir(), "other.yaml")
	if err := os.WriteFile(other, []byte("idle:\n  enabled: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stderr = captureStderr(t)
	if _, err := Load(other); err != nil {
		t.Fatalf("Load(other) error = %v", err)
	}
	stderr()
	if notices := DeprecatedKeyNotices(); len(notices) != 1 || !strings.Contains(notices[0], other) {
		t.Fatalf("a second file must record its own notice, got %q", notices)
	}
}

// captureStderr redirects os.Stderr for the duration of the returned probe
// and returns the function that restores it and yields what was written.
func captureStderr(t *testing.T) (stop func() string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	t.Cleanup(func() { os.Stderr = old })
	return func() string {
		os.Stderr = old
		w.Close()
		out, _ := io.ReadAll(r)
		return string(out)
	}
}

// #5340 prompt-quality pins: dependency wording must not regress to the
// old "never pin" absolutism that contradicted manifest pinning reality.
func TestDefaultSystemPromptDependencyWording(t *testing.T) {
	if contains(DefaultSystemPrompt, "Never pin or accept outdated") {
		t.Fatal("old absolutist dependency wording regressed")
	}
	for _, want := range []string{
		"never silently downgrade",
		"change them deliberately as the task's goal",
	} {
		if !contains(DefaultSystemPrompt, want) {
			t.Fatalf("expected dependency wording %q", want)
		}
	}
}
