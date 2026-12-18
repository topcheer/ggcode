package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

type mockConfigAccess struct {
	data      map[string]string
	listData  string
	setErr    error
	deleteErr error
}

func (m *mockConfigAccess) Get(key string) (string, error) {
	v, ok := m.data[key]
	if !ok {
		return "", errNotFound(key)
	}
	return v, nil
}

func (m *mockConfigAccess) Set(key, value string) error {
	if m.setErr != nil {
		return m.setErr
	}
	m.data[key] = value
	return nil
}

func (m *mockConfigAccess) List(section string) (string, error) {
	return m.listData, nil
}

func (m *mockConfigAccess) Delete(key string) error {
	if m.deleteErr != nil {
		return m.deleteErr
	}
	delete(m.data, key)
	return nil
}

type errNotFound string

func (e errNotFound) Error() string { return "not found: " + string(e) }

func newMockConfigAccess() *mockConfigAccess {
	return &mockConfigAccess{
		data: map[string]string{
			"vendor":   "zai",
			"endpoint": "test",
			"model":    "gpt-4",
			"language": "en",
		},
		listData: "== Core ==\n  vendor: zai\n",
	}
}

func TestConfigToolGet(t *testing.T) {
	acc := newMockConfigAccess()
	ct := ConfigTool{Access: acc}

	input, _ := json.Marshal(map[string]string{
		"setting":     "vendor",
		"description": "test",
	})
	result, err := ct.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsError {
		t.Errorf("unexpected error result: %s", result.Content)
	}
	if result.Content != "vendor = zai\n" {
		t.Errorf("expected 'vendor = zai\\n', got %q", result.Content)
	}
}

func TestConfigToolSet(t *testing.T) {
	acc := newMockConfigAccess()
	ct := ConfigTool{Access: acc}

	input, _ := json.Marshal(map[string]string{
		"setting":     "language",
		"value":       "zh-CN",
		"description": "test",
	})
	result, err := ct.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsError {
		t.Errorf("unexpected error result: %s", result.Content)
	}
	if acc.data["language"] != "zh-CN" {
		t.Errorf("expected language to be zh-CN, got %q", acc.data["language"])
	}
}

func TestConfigToolSetError(t *testing.T) {
	acc := newMockConfigAccess()
	acc.setErr = errNotFound("blocked")
	ct := ConfigTool{Access: acc}

	input, _ := json.Marshal(map[string]string{
		"setting":     "vendor",
		"value":       "bad",
		"description": "test",
	})
	result, err := ct.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.IsError {
		t.Error("expected error result")
	}
}

func TestConfigToolList(t *testing.T) {
	acc := newMockConfigAccess()
	ct := ConfigTool{Access: acc}

	input, _ := json.Marshal(map[string]interface{}{
		"list":        true,
		"description": "test",
	})
	result, err := ct.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsError {
		t.Errorf("unexpected error result: %s", result.Content)
	}
}

func TestConfigToolDelete(t *testing.T) {
	acc := newMockConfigAccess()
	ct := ConfigTool{Access: acc}

	input, _ := json.Marshal(map[string]interface{}{
		"setting":     "mcp_servers.test",
		"delete":      true,
		"description": "test",
	})
	result, err := ct.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsError {
		t.Errorf("unexpected error result: %s", result.Content)
	}
}

func TestConfigToolMissingSetting(t *testing.T) {
	acc := newMockConfigAccess()
	ct := ConfigTool{Access: acc}

	input, _ := json.Marshal(map[string]string{
		"description": "test",
	})
	result, err := ct.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.IsError {
		t.Error("expected error for missing setting")
	}
}

func TestConfigToolSetValueEmpty(t *testing.T) {
	acc := newMockConfigAccess()
	ct := ConfigTool{Access: acc}

	for name, inputMap := range map[string]map[string]string{
		"omitted value": {
			"setting":     "vendor",
			"description": "test",
		},
		"explicit empty value": {
			"setting":     "vendor",
			"value":       "",
			"description": "test",
		},
	} {
		t.Run(name, func(t *testing.T) {
			input, _ := json.Marshal(inputMap)
			result, err := ct.Execute(context.Background(), input)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if result.IsError {
				t.Errorf("unexpected error result: %s", result.Content)
			}
			if result.Content != "vendor = zai\n" {
				t.Errorf("expected read mode, got %q", result.Content)
			}
			if acc.data["vendor"] != "zai" {
				t.Fatalf("empty value should not clear config, got %q", acc.data["vendor"])
			}
		})
	}
}

func TestConfigToolDescriptionWarnsBeforeProviderChanges(t *testing.T) {
	desc := ConfigTool{}.Description()
	for _, want := range []string{"Provider settings", "Provider settings", "discover all keys", "probed before committing", "probed before committing"} {
		if !strings.Contains(desc, want) {
			t.Fatalf("config description should mention %q, got %q", want, desc)
		}
	}
	params := string(ConfigTool{}.Parameters())
	for _, want := range []string{"Provider settings are critical", "discover available models", "failed probes leave the current working config unchanged", "not echoed back"} {
		if !strings.Contains(params, want) {
			t.Fatalf("config schema should mention %q, got %s", want, params)
		}
	}
}

func TestConfigToolSetSecretDoesNotEchoValue(t *testing.T) {
	acc := newMockConfigAccess()
	ct := ConfigTool{Access: acc}

	input, _ := json.Marshal(map[string]string{
		"setting":     "api_key",
		"value":       "secret-token-value",
		"description": "test",
	})
	result, err := ct.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected error result: %s", result.Content)
	}
	if strings.Contains(result.Content, "secret-token-value") {
		t.Fatalf("secret should not be echoed in set result: %q", result.Content)
	}
	if !strings.Contains(result.Content, "secret stored securely") {
		t.Fatalf("expected secret storage message, got %q", result.Content)
	}
}

// Regression: the config tool's set echo relied on an inline secret-key list
// that missed GITHUB_TOKEN / app_token / client_key / DSN / AK / SK, so those
// values were echoed back in plaintext. Classification now goes through
// secretfield, with word matching so "tokenize" / "author" are not masked.
func TestConfigSetDisplayValueMasksSecretKeys(t *testing.T) {
	const secret = "SUPERSECRET-value-1234"
	for _, k := range []string{
		"mcp_servers.github.env.GITHUB_TOKEN",
		"im.adapters.slack.app_token",
		"a.b.client_key",
		"db_dsn",
		"DSN",
		"aliyun.AK",
		"aws.SK",
		"api_key",
		"auth_token",
		"access_token",
		"refresh_token",
		"client_secret",
		"secret_key",
		"private_key",
		"password",
		"passwd",
		"token",
		"vendors.zai.endpoints.cn.api_key",
	} {
		got := configSetDisplayValue(k, secret)
		if strings.Contains(got, secret) {
			t.Errorf("configSetDisplayValue(%q) leaked secret: %q", k, got)
		}
	}
	for _, k := range []string{
		"tokenize", "author", "display_name", "base_url", "app_id",
		"max_tokens", "auth_type", "model", "vendor",
	} {
		if got := configSetDisplayValue(k, "plain"); got != "plain" {
			t.Errorf("configSetDisplayValue(%q) masked a non-secret: %q", k, got)
		}
	}
}

func TestConfigToolSetDoesNotEchoEnvToken(t *testing.T) {
	acc := newMockConfigAccess()
	ct := ConfigTool{Access: acc}
	for _, k := range []string{"mcp_servers.github.env.GITHUB_TOKEN", "im.adapters.slack.app_token", "a.b.client_key"} {
		input, _ := json.Marshal(map[string]string{"setting": k, "value": "ghp_SUPERSECRET1234"})
		result, err := ct.Execute(context.Background(), input)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", k, err)
		}
		if result.IsError {
			t.Fatalf("%s: unexpected error result: %s", k, result.Content)
		}
		if strings.Contains(result.Content, "ghp_SUPERSECRET1234") {
			t.Errorf("%s: secret echoed in set result: %q", k, result.Content)
		}
		if acc.data[k] != "ghp_SUPERSECRET1234" {
			t.Errorf("%s: stored value altered: %q", k, acc.data[k])
		}
	}
}
