package auth

import (
	"testing"
)

func TestMTLSConfigBuildMissingFiles(t *testing.T) {
	cfg := &MTLSConfig{
		CertFile: "/nonexistent/server.crt",
		KeyFile:  "/nonexistent/server.key",
		CAFile:   "/nonexistent/ca.crt",
	}
	_, err := cfg.BuildTLSConfig()
	if err == nil {
		t.Error("expected error for missing cert files")
	}
}

func TestNewTokenValidator(t *testing.T) {
	v, err := NewTokenValidator("test-client", "https://example.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if v == nil {
		t.Fatal("expected non-nil validator")
	}
}
