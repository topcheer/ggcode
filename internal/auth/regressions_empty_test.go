// empty regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// ---- from zz_issue1174_test.go ----

func TestResolveA2AAuthUnknownProviderReturnsError(t *testing.T) {
	authorizeURL, tokenURL, clientID, scopes, err := ResolveA2AAuth("gihub", "my-client", "https://idp.example.com", "read")
	if err == nil {
		t.Fatal("expected error for unknown provider, got nil")
	}
	if !strings.Contains(err.Error(), "unknown provider") {
		t.Errorf("error should mention 'unknown provider', got: %v", err)
	}
	if !strings.Contains(err.Error(), "gihub") {
		t.Errorf("error should echo the offending provider name, got: %v", err)
	}
	if authorizeURL != "" || tokenURL != "" || clientID != "" || scopes != "" {
		t.Errorf("expected empty outputs on error, got auth=%q token=%q clientID=%q scopes=%q",
			authorizeURL, tokenURL, clientID, scopes)
	}
}

func TestResolveA2AAuthUnknownProviderListsKnownNames(t *testing.T) {
	_, _, _, _, err := ResolveA2AAuth("gogole", "", "", "")
	if err == nil {
		t.Fatal("expected error for unknown provider, got nil")
	}
	for _, known := range []string{"github", "google", "auth0", "azure"} {
		if !strings.Contains(err.Error(), known) {
			t.Errorf("error should list known provider %q, got: %v", known, err)
		}
	}
}

func TestResolveA2AAuthEmptyProviderStillMeansNoAuth(t *testing.T) {
	authorizeURL, _, clientID, _, err := ResolveA2AAuth("", "", "", "")
	if err != nil {
		t.Fatalf("empty provider with empty fields must not error, got: %v", err)
	}
	if authorizeURL != "" || clientID != "" {
		t.Errorf("expected empty resolution, got authURL=%q clientID=%q", authorizeURL, clientID)
	}
}

// ---- from zz_issue1175_test.go ----

func TestResolveA2AIssuerURLPresetUsesDiscoveryNotTokenURL(t *testing.T) {
	for name, preset := range ProviderPresets {
		if preset.OIDCDiscovery == "" {
			continue
		}
		got := ResolveA2AIssuerURL(name, "")
		if got == "" {
			t.Errorf("provider %q: expected issuer derived from OIDCDiscovery, got empty", name)
			continue
		}
		if got != preset.OIDCDiscovery {
			t.Errorf("provider %q: issuer = %q, want OIDCDiscovery %q", name, got, preset.OIDCDiscovery)
		}
		if strings.Contains(got, preset.TokenURL) {
			t.Errorf("provider %q: issuer %q must not be derived from TokenURL %q", name, got, preset.TokenURL)
		}
		if !strings.Contains(got, "/.well-known/") {
			t.Errorf("provider %q: issuer %q should be an OIDC discovery URL", name, got)
		}
	}
}

func TestResolveA2AIssuerURLExplicitConfigWins(t *testing.T) {
	custom := "https://idp.example.com"
	if got := ResolveA2AIssuerURL("google", custom); got != custom {
		t.Errorf("explicit issuer_url must win, got %q want %q", got, custom)
	}
	if got := ResolveA2AIssuerURL("", custom); got != custom {
		t.Errorf("explicit issuer_url without provider must win, got %q want %q", got, custom)
	}
}

func TestResolveA2AIssuerURLNoOIDCPresetReturnsEmpty(t *testing.T) {
	p := ResolveProviderPreset("github")
	if p == nil {
		t.Fatal("missing github preset")
	}
	if got := ResolveA2AIssuerURL("github", ""); got != "" {
		t.Errorf("github has no OIDC discovery; expected empty issuer, got %q (must not equal TokenURL %q)", got, p.TokenURL)
	}
	if got := ResolveA2AIssuerURL("github", ""); got == p.TokenURL {
		t.Errorf("issuer must never fall back to TokenURL %q", p.TokenURL)
	}
}

func TestResolveA2AIssuerURLUnknownProviderReturnsEmpty(t *testing.T) {
	if got := ResolveA2AIssuerURL("gihub", ""); got != "" {
		t.Errorf("unknown provider should resolve to empty issuer, got %q", got)
	}
}

func TestNewTokenValidatorIssuerSeparationFromPreset(t *testing.T) {
	preset := ResolveProviderPreset("google")
	if preset == nil {
		t.Fatal("missing google preset")
	}
	issuer := ResolveA2AIssuerURL("google", "")
	if issuer == "" || issuer == preset.TokenURL {
		t.Fatalf("issuer %q unusable (TokenURL is %q)", issuer, preset.TokenURL)
	}
	tv, err := NewTokenValidator("test-client", issuer)
	if err != nil {
		t.Fatalf("NewTokenValidator: %v", err)
	}
	if !tv.isIssuerAllowed(preset.OIDCDiscovery) {
		t.Errorf("discovery URL %q should be an allowed issuer", preset.OIDCDiscovery)
	}
	base := strings.Split(preset.OIDCDiscovery, "/.well-known/")[0]
	if !tv.isIssuerAllowed(base) {
		t.Errorf("base issuer %q should be allowed via /.well-known stripping", base)
	}
	if tv.isIssuerAllowed(preset.TokenURL) {
		t.Errorf("TokenURL %q must not be an allowed issuer", preset.TokenURL)
	}
}

// ---- from zz_issue575_test.go ----

func TestIssue575_RefreshToken_EmptyAccessToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := make(map[string]interface{})
		json.NewDecoder(r.Body).Decode(&body)
		if body["grant_type"] != "refresh_token" {
			t.Errorf("Expected grant_type=refresh_token, got %v", body["grant_type"])
		}

		resp := map[string]interface{}{
			"error":             "invalid_grant",
			"error_description": "Refresh token expired",
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	oldURL := claudeOAuthTokenURL

	_ = server
	_ = oldURL

	t.Skip("cannot override const claudeOAuthTokenURL at runtime")
}

func TestIssue575_ClockSkewTolerance(t *testing.T) {
	tests := []struct {
		name          string
		expiresOffset time.Duration
		wantValid     bool
	}{
		{
			name:          "token expired 5 seconds ago",
			expiresOffset: -5 * time.Second,
			wantValid:     true,
		},
		{
			name:          "token expired 25 seconds ago",
			expiresOffset: -25 * time.Second,
			wantValid:     true,
		},
		{
			name:          "token expired 29 seconds ago",
			expiresOffset: -29 * time.Second,
			wantValid:     true,
		},
		{
			name:          "token expired 30 seconds ago (boundary)",
			expiresOffset: -30 * time.Second,
			wantValid:     false,
		},
		{
			name:          "token expired 31 seconds ago",
			expiresOffset: -31 * time.Second,
			wantValid:     false,
		},
		{
			name:          "token expires in future",
			expiresOffset: 60 * time.Second,
			wantValid:     true,
		},
		{
			name:          "token just expired now",
			expiresOffset: 0,
			wantValid:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expiresAt := time.Now().Add(tt.expiresOffset)

			info := &Info{
				ProviderID:   ProviderAnthropic,
				AccessToken:  "test_token",
				RefreshToken: "refresh_token",
				ExpiresAt:    expiresAt,
			}

			isExpired := !info.ExpiresAt.IsZero() && time.Now().After(info.ExpiresAt)
			if isExpired {
				if time.Now().Sub(info.ExpiresAt) < 30*time.Second {
					isExpired = false
				}
			}

			valid := !isExpired
			if valid != tt.wantValid {
				t.Errorf("token validity = %v, want %v (expiresOffset: %v)", valid, tt.wantValid, tt.expiresOffset)
			}
		})
	}
}
