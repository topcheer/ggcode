package im

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
)

// The Telegram bot token lives in the request path (/bot<token>/method), so
// any error that echoes the URL must strip it before it reaches logs or the
// adapter status line.
func TestTGAPIRequest_APIErrorDoesNotLeakBotToken(t *testing.T) {
	const token = "123456:SECRETTOKEN-do-not-log"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/bot"+token+"/") {
			t.Errorf("request path %q does not carry the token", r.URL.Path)
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"ok":false,"description":"Bad Request: chat not found"}`))
	}))
	defer srv.Close()

	a := &tgAdapter{name: "tg-redact", httpClient: srv.Client(), botToken: token, apiBase: srv.URL}

	_, err := a.apiRequest(context.Background(), http.MethodGet, "/bot"+token+"/getMe", nil, nil)
	if err == nil {
		t.Fatal("expected error from 400 response")
	}
	msg := err.Error()
	if strings.Contains(msg, token) {
		t.Fatalf("apiRequest error leaks bot token: %s", msg)
	}
	if !strings.Contains(msg, "[redacted]") || !strings.Contains(msg, "chat not found") {
		t.Fatalf("apiRequest error lost useful context: %s", msg)
	}
}

func TestTGAPIRequest_TransportErrorDoesNotLeakBotToken(t *testing.T) {
	const token = "123456:SECRETTOKEN-transport"
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close() // connection refused: net/http wraps it in *url.Error with the full URL

	a := &tgAdapter{name: "tg-redact", httpClient: &http.Client{}, botToken: token, apiBase: url}
	_, err := a.apiRequest(context.Background(), http.MethodGet, "/bot"+token+"/getMe", nil, nil)
	if err == nil {
		t.Fatal("expected transport error")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("transport error leaks bot token: %s", err.Error())
	}
}

func TestTGRedactError_KeepsContextCancellationChain(t *testing.T) {
	const token = "123456:SECRETTOKEN-cancel"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()

	a := &tgAdapter{name: "tg-redact", httpClient: srv.Client(), botToken: token, apiBase: srv.URL}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := a.apiRequest(ctx, http.MethodGet, "/bot"+token+"/getMe", nil, nil)
		errCh <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	err := <-errCh
	if err == nil {
		t.Fatal("expected error after cancel")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("redaction broke the error chain: %v", err)
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("cancelled error leaks bot token: %s", err.Error())
	}
}

func TestTGRedactToken(t *testing.T) {
	cases := []struct{ in, token, want string }{
		{"", "tok", ""},
		{"/bot123/getMe", "", "/bot123/getMe"},
		{"/bot123/getMe", "123", "/bot[redacted]/getMe"},
		{"no match", "123", "no match"},
		{"x123y123z", "123", "x[redacted]y[redacted]z"},
	}
	for _, tc := range cases {
		if got := tgRedactToken(tc.in, tc.token); got != tc.want {
			t.Errorf("tgRedactToken(%q, %q) = %q, want %q", tc.in, tc.token, got, tc.want)
		}
	}
}

func TestWechatHandleMessage_LogDoesNotLeakContextToken(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	debug.SetLiveSink(func(_ string, msg string) {
		mu.Lock()
		lines = append(lines, msg)
		mu.Unlock()
	})
	t.Cleanup(func() { debug.SetLiveSink(nil) })

	mgr, _ := newWechatTestManager(t, "user-1")
	a, _ := newWechatTestAdapter(t, mgr, nil)

	const ctxToken = "ctx-secret-token-0123456789abcdef"
	a.handleMessage(context.Background(), wechatInboundMsg("user-1", "hello", ctxToken, 777))

	mu.Lock()
	defer mu.Unlock()
	if len(lines) == 0 {
		t.Fatal("expected handleMessage to log at least one line")
	}
	var handleLine string
	for _, line := range lines {
		if strings.Contains(line, ctxToken) {
			t.Fatalf("debug log leaks context_token: %s", line)
		}
		if strings.Contains(line, "handleMessage:") {
			handleLine = line
		}
	}
	if handleLine == "" {
		t.Fatalf("expected handleMessage debug line, got %q", lines)
	}
	// redactSecret keeps a 4+4 fingerprint so operators can still correlate.
	if !strings.Contains(handleLine, "context_token=ctx-...cdef") {
		t.Fatalf("expected masked context_token fingerprint in log line: %s", handleLine)
	}
}
