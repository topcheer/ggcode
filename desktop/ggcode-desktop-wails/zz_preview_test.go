package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/desktop/wailskit"
	"github.com/topcheer/ggcode/internal/tool"
)

// Preview panel MJPEG stream (preview.go): the token guards the endpoint,
// the response is a multipart stream, and frames pushed on the hub come out
// as JPEG parts. The handler blocks until the request context ends.
func TestServePreviewStream(t *testing.T) {
	app := NewApp()
	if app.previewToken == "" {
		t.Fatal("preview token must be generated at construction")
	}

	// wrong token -> 403, nothing streamed
	req := httptest.NewRequest(http.MethodGet, previewStreamPath+"?token=wrong", nil)
	rec := httptest.NewRecorder()
	app.servePreviewStream(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong token: got %d, want 403", rec.Code)
	}
	// other paths -> 404
	rec = httptest.NewRecorder()
	app.servePreviewStream(rec, httptest.NewRequest(http.MethodGet, "/other", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("other path: got %d, want 404", rec.Code)
	}

	// right token, no chat bridge -> 503 (chat not ready) rather than a hang
	rec = httptest.NewRecorder()
	app.servePreviewStream(rec, httptest.NewRequest(http.MethodGet, previewStreamPath+"?token="+app.previewToken, nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no bridge: got %d, want 503", rec.Code)
	}

	// with a bridge: one frame is written as a JPEG part, then the request
	// context ends and the handler returns.
	bridge, err := wailskit.NewChatBridge()
	if err != nil {
		t.Skipf("chat bridge unavailable in test: %v", err)
	}
	app.chat = bridge
	hub := app.chat.Preview()
	go func() {
		time.Sleep(50 * time.Millisecond)
		hub.Frame([]byte{0xFF, 0xD8, 0xFF, 0xE0, 1, 2, 3})
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rec = httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		app.servePreviewStream(rec, httptest.NewRequest(http.MethodGet, previewStreamPath+"?token="+app.previewToken, nil).WithContext(ctx))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("handler did not return after the request context ended")
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("stream: got %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "multipart/x-mixed-replace; boundary=ggpreviewframe" {
		t.Fatalf("content type = %q", ct)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Content-Type: image/jpeg") || !strings.Contains(body, "\xff\xd8\xff\xe0") {
		t.Fatalf("frame not written as a JPEG part: %q", body)
	}
}

// iframe embedding rules (preview.go): X-Frame-Options and CSP
// frame-ancestors that exclude the app make a URL non-embeddable.
func TestIframeBlockReason(t *testing.T) {
	cases := []struct {
		name    string
		header  http.Header
		blocked bool
	}{
		{"plain", http.Header{"Content-Type": []string{"text/html"}}, false},
		{"xfo deny", http.Header{"X-Frame-Options": []string{"DENY"}}, true},
		{"xfo sameorigin", http.Header{"X-Frame-Options": []string{"SAMEORIGIN"}}, true},
		{"csp excludes", http.Header{"Content-Security-Policy": []string{"default-src 'self'; frame-ancestors 'self' https://owner.example"}}, true},
		{"csp wildcard", http.Header{"Content-Security-Policy": []string{"frame-ancestors *"}}, false},
		{"csp other directive only", http.Header{"Content-Security-Policy": []string{"default-src 'self'"}}, false},
	}
	for _, c := range cases {
		got := iframeBlockReason(c.header) != ""
		if got != c.blocked {
			t.Errorf("%s: blocked=%v, want %v (%q)", c.name, got, c.blocked, iframeBlockReason(c.header))
		}
	}
}

// The hub relays viewer callbacks as preview:state and installs the
// dev-server hook that emits preview:candidate.
func TestPreviewHubEvents(t *testing.T) {
	bridge, err := wailskit.NewChatBridge()
	if err != nil {
		t.Skipf("chat bridge unavailable in test: %v", err)
	}
	var names []string
	var last interface{}
	bridge.EmitEvent = func(name string, payload ...interface{}) {
		names = append(names, name)
		if len(payload) > 0 {
			last = payload[0]
		}
	}
	hub := bridge.Preview()
	hub.Active("sess-1", "default")
	hub.Navigated("http://localhost:3000/")
	if len(names) == 0 || names[0] != "preview:state" {
		t.Fatalf("expected preview:state events, got %v", names)
	}
	st, ok := last.(wailskit.PreviewState)
	if !ok || !st.Active || st.URL != "http://localhost:3000/" {
		t.Fatalf("state = %+v", last)
	}
	tool.SetDevServerHook(nil) // reset the global hook for other tests
}

func TestPreviewProbeURLRejectsNonHTTP(t *testing.T) {
	app := NewApp()
	res, err := app.PreviewProbeURL("javascript:alert(1)")
	if err != nil || res.Embeddable || res.Reason == "" {
		t.Fatalf("non-http must be rejected: %+v err=%v", res, err)
	}
	res, err = app.PreviewProbeURL("file:///etc/passwd")
	if err != nil || res.Embeddable {
		t.Fatalf("file: must be rejected: %+v err=%v", res, err)
	}
}
