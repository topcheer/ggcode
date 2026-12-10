package acp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPollForTokenZeroExpiresInFallsBack(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"access_token":"tok","token_type":"bearer"}`))
	}))
	defer srv.Close()

	ah := &AuthHandler{accessTokenURL: srv.URL}
	tok, err := ah.pollForToken(context.Background(), &DeviceCodeResponse{
		DeviceCode: "dc",
		Interval:   1,
		ExpiresIn:  0,
	})
	if err != nil {
		t.Fatalf("ExpiresIn=0 with instantly-granting token endpoint: expected success, got %v", err)
	}
	if tok != "tok" {
		t.Fatalf("expected token %q, got %q", "tok", tok)
	}
}
