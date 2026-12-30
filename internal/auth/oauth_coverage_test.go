package auth

import (
	"context"
	"testing"
)

func TestValidateJWT_EmptyToken(t *testing.T) {
	tv, err := NewTokenValidator("test-client", "http://127.0.0.1:1")
	if err != nil {
		t.Fatalf("NewTokenValidator error: %v", err)
	}
	_, err = tv.validateJWT(context.Background(), "")
	if err == nil {
		t.Error("expected error for empty token")
	}
}

func TestValidateJWT_InvalidToken(t *testing.T) {
	tv, err := NewTokenValidator("test-client", "http://127.0.0.1:1")
	if err != nil {
		t.Fatalf("NewTokenValidator error: %v", err)
	}
	_, err = tv.validateJWT(context.Background(), "not.a.valid-token")
	if err == nil {
		t.Error("expected error for invalid token")
	}
}

func TestRefreshJWKS_BadURL(t *testing.T) {
	tv, err := NewTokenValidator("test-client", "http://127.0.0.1:1")
	if err != nil {
		t.Fatalf("NewTokenValidator error: %v", err)
	}
	err = tv.refreshJWKS(context.Background())
	if err == nil {
		t.Error("expected error for unreachable JWKS URL")
	}
}

func TestGetPublicKey_BadURL(t *testing.T) {
	tv, err := NewTokenValidator("test-client", "http://127.0.0.1:1")
	if err != nil {
		t.Fatalf("NewTokenValidator error: %v", err)
	}
	_, err = tv.getPublicKey(context.Background(), "some-kid")
	if err == nil {
		t.Error("expected error for unreachable JWKS URL")
	}
}
