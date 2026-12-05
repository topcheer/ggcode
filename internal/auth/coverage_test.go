package auth

import (
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/util"
)

func TestDefaultStore(t *testing.T) {
	store := DefaultStore()
	if store == nil {
		t.Error("expected non-nil store")
	}
}

func TestNewStore(t *testing.T) {
	store := NewStore(t.TempDir() + "/test.json")
	if store == nil {
		t.Error("expected non-nil store")
	}
}

func TestInfoIsExpired(t *testing.T) {
	tests := []struct {
		name     string
		info     Info
		expected bool
	}{
		{"expired", Info{ExpiresAt: time.Now().Add(-time.Hour)}, true},
		{"valid", Info{ExpiresAt: time.Now().Add(time.Hour)}, false},
		{"zero", Info{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.info.IsExpired()
			if got != tt.expected {
				t.Errorf("IsExpired() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestStoreHasUsableToken_NoToken(t *testing.T) {
	store := NewStore(t.TempDir() + "/test.json")
	ok, err := store.HasUsableToken("test-provider")
	if err != nil {
		t.Logf("HasUsableToken error (expected): %v", err)
	}
	if ok {
		t.Error("expected false with no token")
	}
}

func TestHomeDir(t *testing.T) {
	dir := util.HomeDir()
	if dir == "" {
		t.Error("expected non-empty home dir")
	}
}

func TestCopilotClientID(t *testing.T) {
	id := copilotClientID()
	if id == "" {
		t.Error("expected non-empty client ID")
	}
}

func TestGenerateCodeVerifier(t *testing.T) {
	v1, err := GenerateCodeVerifier()
	if err != nil {
		t.Fatalf("GenerateCodeVerifier error: %v", err)
	}
	v2, _ := GenerateCodeVerifier()
	if v1 == "" {
		t.Error("expected non-empty verifier")
	}
	if v1 == v2 {
		t.Error("expected different verifiers")
	}
}

func TestGenerateCodeChallenge(t *testing.T) {
	verifier, _ := GenerateCodeVerifier()
	challenge := GenerateCodeChallenge(verifier)
	if challenge == "" {
		t.Error("expected non-empty challenge")
	}
	challenge2 := GenerateCodeChallenge(verifier)
	if challenge != challenge2 {
		t.Error("expected deterministic challenge")
	}
}

func TestGenerateState(t *testing.T) {
	s1, err := GenerateState()
	if err != nil {
		t.Fatalf("GenerateState error: %v", err)
	}
	s2, _ := GenerateState()
	if s1 == "" {
		t.Error("expected non-empty state")
	}
	if s1 == s2 {
		t.Error("expected different states")
	}
}

func TestStoreLoadNoFile(t *testing.T) {
	store := NewStore(t.TempDir() + "/nonexistent.json")
	_, err := store.Load("any")
	_ = err
}

func TestBase64urlEncode(t *testing.T) {
	got := base64urlEncode([]byte("hello"))
	if got == "" {
		t.Error("expected non-empty encoded string")
	}
}
