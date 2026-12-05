package tool

import (
	"strings"
	"testing"
)

func TestConfigSetDisplayValue_Whitelist(t *testing.T) {
	if got := configSetDisplayValue("max_tokens", "8192"); got == "(secret stored securely)" {
		t.Errorf("max_tokens must display its value, got masked")
	}
	if got := configSetDisplayValue("context_tokens", "1000"); got == "(secret stored securely)" {
		t.Errorf("context_tokens must display its value, got masked")
	}
	for _, k := range []string{"api_key", "auth_token", "github_api_key", "PASSWORD"} {
		if got := configSetDisplayValue(k, "x"); got != "(secret stored securely)" {
			t.Errorf("%s must be masked, got %q", k, got)
		}
	}
}

func TestMatchDoubleStar_MultiSegmentSuffix(t *testing.T) {
	ok, err := matchDoubleStar("src/**/gen/config.yaml", "src/a/gen/config.yaml")
	if err != nil || !ok {
		t.Errorf("multi-segment suffix failed: ok=%v err=%v", ok, err)
	}
}

func TestMatchStarStarSuffix_Semantics(t *testing.T) {
	if !matchStarStarSuffix("*.go", "sub/nested.go") {
		t.Errorf("*.go must match base of sub/nested.go")
	}
	if !matchStarStarSuffix("gen/config.yaml", "a/b/gen/config.yaml") {
		t.Errorf("multi-segment suffix must match tail")
	}
}

func TestCheckSensitiveFiles_Anchored(t *testing.T) {
	if w := checkSensitiveFiles([]string{"app.environment.go"}); strings.Contains(w, "app.environment.go") {
		t.Errorf("app.environment.go must not be flagged as .env: %s", w)
	}
}
