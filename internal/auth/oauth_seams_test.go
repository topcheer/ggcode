package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// tui2-retirement S5#41: the /connect Claude login exchanges the callback's
// code through ExchangeClaudeCodeForTokensAt, the seam that lets a test
// server stand in for the Claude token endpoint. The exchange must carry the
// code, the PKCE verifier and the localhost redirect the flow started with,
// and hand back the tokens the server returns.

// recordingTransport answers every request with a canned response and keeps
// the URL it was pointed at, so the zero endpoint can be checked without the
// network.
type recordingTransport struct {
	status int
	body   string
	url    string
}

func (rt *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.url = req.URL.String()
	return &http.Response{StatusCode: rt.status, Body: io.NopCloser(strings.NewReader(rt.body)), Header: http.Header{}}, nil
}

func TestExchangeClaudeCodeForTokensAtPostsCodeVerifierAndRedirect(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode exchange body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"at-1","refresh_token":"rt-1","expires_in":3600,"scope":"s"}`))
	}))
	t.Cleanup(srv.Close)

	resp, err := ExchangeClaudeCodeForTokensAt(context.Background(), ClaudeTokenEndpoint{URL: srv.URL, Client: srv.Client()}, "code-1", "verifier-1", false, 43210)
	if err != nil {
		t.Fatalf("ExchangeClaudeCodeForTokensAt: %v", err)
	}
	if resp.AccessToken != "at-1" || resp.RefreshToken != "rt-1" || resp.ExpiresIn != 3600 {
		t.Fatalf("tokens = %+v, want at-1 / rt-1 / 3600", resp)
	}
	for key, want := range map[string]any{
		"grant_type": "authorization_code", "code": "code-1", "code_verifier": "verifier-1",
		"redirect_uri": "http://localhost:43210/callback", "client_id": claudeOAuthClientID,
	} {
		if got[key] != want {
			t.Errorf("exchange body %s = %#v, want %v", key, got[key], want)
		}
	}
}

// The manual flow names the manual redirect instead of the local callback.
func TestExchangeClaudeCodeForTokensAtManualRedirect(t *testing.T) {
	var redirect string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		redirect, _ = body["redirect_uri"].(string)
		_, _ = w.Write([]byte(`{"access_token":"at-2"}`))
	}))
	t.Cleanup(srv.Close)
	if _, err := ExchangeClaudeCodeForTokensAt(context.Background(), ClaudeTokenEndpoint{URL: srv.URL, Client: srv.Client()}, "code-2", "verifier-2", true, 43210); err != nil {
		t.Fatalf("manual exchange: %v", err)
	}
	if redirect != claudeOAuthManualRedirect {
		t.Fatalf("manual redirect_uri = %q, want %q", redirect, claudeOAuthManualRedirect)
	}
}

// A refused exchange surfaces the status and body, never a token.
func TestExchangeClaudeCodeForTokensAtReportsRefusals(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
	}))
	t.Cleanup(srv.Close)
	_, err := ExchangeClaudeCodeForTokensAt(context.Background(), ClaudeTokenEndpoint{URL: srv.URL, Client: srv.Client()}, "code-3", "verifier-3", false, 43210)
	if err == nil || !strings.Contains(err.Error(), "token exchange failed [400]") || !strings.Contains(err.Error(), "invalid_grant") {
		t.Fatalf("refused exchange err = %v, want the status and body", err)
	}
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"refresh_token":"only"}`))
	}))
	t.Cleanup(srv2.Close)
	resp, err := ExchangeClaudeCodeForTokensAt(context.Background(), ClaudeTokenEndpoint{URL: srv2.URL}, "code-4", "verifier-4", false, 43210)
	if err == nil || !strings.Contains(err.Error(), "missing access_token") || resp != nil {
		t.Fatalf("token without access_token: resp = %+v, err = %v", resp, err)
	}
}

// The zero endpoint is the shipped one: the request goes to the Claude token
// URL and a nil client means http.DefaultClient (a recording transport stands
// in for it here).
func TestExchangeClaudeCodeForTokensAtZeroEndpointIsTheShippedOne(t *testing.T) {
	rt := &recordingTransport{status: 200, body: `{"access_token":"at-zero"}`}
	client := &http.Client{Transport: rt}
	resp, err := ExchangeClaudeCodeForTokensAt(context.Background(), ClaudeTokenEndpoint{Client: client}, "code", "verifier", false, 43210)
	if err != nil {
		t.Fatalf("zero endpoint exchange: %v", err)
	}
	if resp.AccessToken != "at-zero" {
		t.Fatalf("access token = %q, want at-zero", resp.AccessToken)
	}
	if rt.url != claudeOAuthTokenURL {
		t.Fatalf("zero endpoint posted to %q, want %q", rt.url, claudeOAuthTokenURL)
	}
	// A cancelled ctx stops the exchange before any request is made.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ExchangeClaudeCodeForTokensAt(cancelled, ClaudeTokenEndpoint{URL: "http://127.0.0.1:1"}, "c", "v", false, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled exchange err = %v, want context.Canceled", err)
	}
}
