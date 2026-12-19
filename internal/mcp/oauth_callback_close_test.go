package mcp

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/auth"
)

// The browser-flow callback listener is a real loopback port. WaitForCallback
// timing out (user never finished the login) must not leave it bound: Close has
// to hand the port back immediately so a retry flow can bind it again.
func TestCallbackServerPortReleasedAfterTimeout(t *testing.T) {
	h := NewOAuthHandler("port-release", "https://example.com", nil)
	if err := h.prepareCallbackServer(); err != nil {
		t.Fatalf("prepareCallbackServer: %v", err)
	}
	h.mu.Lock()
	port := h.state.callbackPort
	h.mu.Unlock()
	addr := fmt.Sprintf("127.0.0.1:%d", port)

	if ln, err := net.Listen("tcp", addr); err == nil {
		ln.Close()
		t.Fatalf("precondition: %s must be bound by the callback server", addr)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := h.WaitForCallback(ctx); err == nil {
		t.Fatal("precondition: WaitForCallback must fail on ctx timeout")
	}

	h.ShutdownCallbackServer()

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("%s must be reusable right after ShutdownCallbackServer: %v", addr, err)
	}
	ln.Close()
}

// SaveToken writes the credential under both the legacy per-server key and the
// shared issuer|resource key. DeleteServerToken used to remove only the legacy
// one, so a fresh handler (no skipCanonical flag) happily loaded the shared
// copy and the "logout" never stuck.
func TestDeleteServerTokenRemovesCanonicalVariant(t *testing.T) {
	h, store := sa144OAuthHandler(t)
	seedState := func(h *OAuthHandler) {
		h.mu.Lock()
		h.state = &oauthState{
			authorizationServerMeta: &AuthorizationServerMetadata{Issuer: "https://issuer.example.com"},
			protectedResourceMeta:   &ProtectedResourceMetadata{Resource: StringOrArray{"https://resource.example.com/mcp"}},
		}
		h.mu.Unlock()
	}
	seedState(h)
	canonical := h.canonicalProviderID()
	legacy := h.legacyProviderID()
	if canonical == "" || canonical == legacy {
		t.Fatalf("precondition: expected distinct canonical id, legacy=%q canonical=%q", legacy, canonical)
	}
	for _, key := range []string{legacy, canonical} {
		if err := store.Save(&auth.Info{ProviderID: key, Type: "oauth", AccessToken: "at-" + key, UpdatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}

	if err := h.DeleteServerToken(); err != nil {
		t.Fatalf("DeleteServerToken: %v", err)
	}

	fresh := NewOAuthHandler("sa144-srv", "https://resource.example.com/mcp", store)
	seedState(fresh)
	if info, key, err := fresh.loadStoredInfo(); err != nil || info != nil {
		t.Fatalf("fresh handler still loads a deleted token: key=%q info=%+v err=%v", key, info, err)
	}
}
