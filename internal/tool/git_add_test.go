package tool

import (
	"testing"
)

func TestMatchSensitivePathSegments1687(t *testing.T) {
	positive := []string{
		".env", "config/.env", "prod.env", "server.pem", "id_rsa",
		".aws/credentials", "home/.aws/credentials", "creds.pem",
	}
	negative := []string{
		"foo/.envrc", "foo/.env.example", "dir.env/x", "app.environment.go",
		"main.go", "README.md",
	}
	for _, p := range positive {
		if !matchSensitivePath(p) {
			t.Errorf("expected sensitive match for %q", p)
		}
	}
	for _, p := range negative {
		if matchSensitivePath(p) {
			t.Errorf("unexpected sensitive match for %q", p)
		}
	}
}
