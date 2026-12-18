package secretfield

import "testing"

func TestLooksLikeSecretField(t *testing.T) {
	cases := []struct {
		key      string
		expected bool
	}{
		// credential-bearing names, in every naming style
		{"api_key", true},
		{"API_KEY", true},
		{"GITHUB_TOKEN", true},
		{"app_token", true},
		{"client_key", true},
		{"client_secret", true},
		{"private_key", true},
		{"access_key", true},
		{"secret_key", true},
		{"DSN", true},
		{"db_dsn", true},
		{"AK", true},
		{"SK", true},
		{"access_ak", true},
		{"appsecret", true}, // glued
		{"slacktoken", true},
		{"appToken", true}, // camelCase
		{"accessToken", true},
		{"APIKey", true},
		{"SecretKey", true},
		{"bot_token", true},
		{"password", true},
		{"passwd", true},
		{"pwd", true},
		{"db_pass", true},
		{"passphrase", true},
		{"credential", true},
		{"credentials", true},
		{"Authorization", true},
		{"auth", true},
		{"basic_auth", true},
		{"bearer", true},
		{"jwt", true},
		{"jwt_secret", true},
		{"cookie", true},
		{"session_cookie", true},
		{"mcp_servers.github.env.GITHUB_TOKEN", true},
		{"im.adapters.slack.app_token", true},
		{"a.b.client_key", true},
		{"vendors.zai.endpoints.cn.api_key", true},

		// non-secret names that merely contain a credential-like fragment
		{"tokenize", false},
		{"author", false},
		{"oauth", false},
		{"keyboard", false},
		{"keymap", false},
		{"keybindings", false},
		{"task", false},
		{"disk", false},
		{"make", false},
		{"bypass", false},
		{"compass", false},
		{"appid", false},
		{"app_id", false},
		{"client_id", false},
		{"display_name", false},
		{"base_url", false},
		{"relays", false},
		{"", false},

		// credential words qualified by a limit/count or a non-secret attribute
		{"max_tokens", false},
		{"max_completion_tokens", false},
		{"context_tokens", false},
		{"num_tokens", false},
		{"token_count", false},
		{"token_limit", false},
		{"token_budget", false},
		{"token_url", false},
		{"auth_type", false},
		{"auth_mode", false},
		{"auth_url", false},
		{"auth_enabled", false},
		{"auth_provider", false},
		{"key_path", false},
		{"private_key_path", false},
		{"cookie_path", false},
		{"session_cookie_name", false},
	}
	for _, tc := range cases {
		if got := LooksLikeSecretField(tc.key); got != tc.expected {
			t.Errorf("LooksLikeSecretField(%q) = %v, want %v", tc.key, got, tc.expected)
		}
	}
}

func TestSplitWords(t *testing.T) {
	cases := []struct {
		key  string
		want []string
	}{
		{"GITHUB_TOKEN", []string{"github", "token"}},
		{"SecretKey", []string{"secret", "key"}},
		{"APIKey", []string{"api", "key"}},
		{"appToken", []string{"app", "token"}},
		{"mcp_servers.github.env.GITHUB_TOKEN", []string{"mcp", "servers", "github", "env", "github", "token"}},
		{"token2", []string{"token", "2"}},
		{"a.b.client_key", []string{"a", "b", "client", "key"}},
	}
	for _, tc := range cases {
		got := splitWords(tc.key)
		if len(got) != len(tc.want) {
			t.Errorf("splitWords(%q) = %v, want %v", tc.key, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("splitWords(%q) = %v, want %v", tc.key, got, tc.want)
				break
			}
		}
	}
}
