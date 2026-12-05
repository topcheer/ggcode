package config

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/topcheer/ggcode/internal/util"
)

const defaultBootstrapAnthropicModel = "opus-4.6"

var bootstrapVendorIDSanitizer = regexp.MustCompile(`[^a-z0-9]+`)

type claudeSettingsFile struct {
	Env map[string]string `json:"env"`
}

func applyFirstLaunchAnthropicBootstrapWith(cfg *Config, lookup func(string) (string, bool)) bool {
	if cfg == nil {
		return false
	}

	if skipAutoConfig() {
		return false
	}

	envOr := func(name string) string {
		if lookup != nil {
			if v, ok := lookup(name); ok {
				return v
			}
		}
		return os.Getenv(name)
	}

	baseURL := strings.TrimSpace(envOr("ANTHROPIC_BASE_URL"))
	authVar, authValue := preferredAnthropicCredentialWith(envOr)
	if baseURL == "" || authValue == "" {
		return false
	}

	if !isBootstrapKnownHost(baseURL) {
		return false
	}

	claudeEnv := loadClaudeEnv()
	model := util.FirstNonEmpty(
		strings.TrimSpace(envOr("ANTHROPIC_MODEL")),
		strings.TrimSpace(claudeEnv["ANTHROPIC_MODEL"]),
		strings.TrimSpace(claudeEnv["ANTHROPIC_DEFAULT_OPUS_MODEL"]),
		defaultBootstrapAnthropicModel,
	)

	vendorID, endpointID := upsertAnthropicBootstrapVendor(cfg, baseURL, authValue, model, authVar)
	if vendorID == "" || endpointID == "" {
		return false
	}
	cfg.Vendor = vendorID
	cfg.Endpoint = endpointID
	cfg.Model = model
	return true
}

func isBootstrapKnownHost(rawURL string) bool {
	for _, p := range knownAnthropicHostPatterns {
		if strings.Contains(strings.ToLower(rawURL), p.substring) {
			return true
		}
	}
	return false
}

func preferredAnthropicCredentialWith(envOr func(string) string) (string, string) {
	if value := strings.TrimSpace(envOr("ANTHROPIC_AUTH_TOKEN")); value != "" {
		return "ANTHROPIC_AUTH_TOKEN", value
	}
	if value := strings.TrimSpace(envOr("ANTHROPIC_API_KEY")); value != "" {
		return "ANTHROPIC_API_KEY", value
	}
	return "", ""
}

func loadClaudeEnv() map[string]string {
	out := map[string]string{}
	for _, path := range knownClaudeSettingsPaths() {
		data, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			continue
		}
		var parsed claudeSettingsFile
		if err := json.Unmarshal(data, &parsed); err != nil {
			continue
		}
		for key, value := range parsed.Env {
			if _, exists := out[key]; exists {
				continue
			}
			out[key] = strings.TrimSpace(value)
		}
	}
	return out
}

func knownClaudeSettingsPaths() []string {
	home := HomeDir()
	if strings.TrimSpace(home) == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".claude", "settings.json"),
		filepath.Join(home, ".claude.json"),
	}
}

func upsertAnthropicBootstrapVendor(cfg *Config, baseURL, apiKey, model, authVar string) (string, string) {
	normalizedBaseURL := normalizeBaseURL(baseURL)
	if normalizedBaseURL == "" {
		normalizedBaseURL = strings.TrimSpace(baseURL)
	}

	for vendorID, vendor := range cfg.Vendors {
		for endpointID, ep := range vendor.Endpoints {
			if strings.TrimSpace(ep.Protocol) != "anthropic" {
				continue
			}
			if normalizeBaseURL(ep.BaseURL) != normalizedBaseURL {
				continue
			}
			ep.APIKey = apiKey
			if ep.DefaultModel == "" {
				ep.DefaultModel = model
			}
			ep.SelectedModel = model
			if !slices.Contains(ep.Models, model) {
				ep.Models = append(ep.Models, model)
			}
			vendor.Endpoints[endpointID] = ep
			cfg.Vendors[vendorID] = vendor
			return vendorID, endpointID
		}
	}

	if vendorID, endpointID := matchKnownAnthropicEndpoint(cfg, normalizedBaseURL, apiKey, model); vendorID != "" {
		return vendorID, endpointID
	}

	return "", ""
}

var knownAnthropicHostPatterns = []struct {
	substring  string
	vendorID   string
	endpointID string
}{
	{"bigmodel", "zai", "cn-coding-anthropic"},
}

func matchKnownAnthropicEndpoint(cfg *Config, baseURL, apiKey, model string) (string, string) {
	lower := strings.ToLower(strings.TrimSpace(baseURL))
	for _, p := range knownAnthropicHostPatterns {
		if !strings.Contains(lower, p.substring) {
			continue
		}
		vendor, ok := cfg.Vendors[p.vendorID]
		if !ok {
			continue
		}
		ep, ok := vendor.Endpoints[p.endpointID]
		if !ok {
			continue
		}
		ep.APIKey = apiKey
		if ep.DefaultModel == "" {
			ep.DefaultModel = model
		}
		ep.SelectedModel = model
		if !slices.Contains(ep.Models, model) {
			ep.Models = append(ep.Models, model)
		}
		vendor.Endpoints[p.endpointID] = ep
		cfg.Vendors[p.vendorID] = vendor
		return p.vendorID, p.endpointID
	}
	return "", ""
}

func normalizeBaseURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return strings.TrimRight(raw, "/")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return strings.TrimRight(parsed.String(), "/")
}
