package im

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

// ilinkRecorder is a fake iLink host: it records the last request and answers
// with a fixed status code and body.
type ilinkRecorder struct {
	mu          sync.Mutex
	path, query string
	authType    string
	contentType string
	status      int
	body        string
}

func (rec *ilinkRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	rec.path, rec.query = r.URL.Path, r.URL.RawQuery
	rec.authType, rec.contentType = r.Header.Get("AuthorizationType"), r.Header.Get("Content-Type")
	code := rec.status
	if code == 0 {
		code = http.StatusOK
	}
	w.WriteHeader(code)
	_, _ = w.Write([]byte(rec.body))
}

func (rec *ilinkRecorder) request() (path, query, authType, contentType string) {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return rec.path, rec.query, rec.authType, rec.contentType
}

// WechatRequestQRCode asks iLink's get_bot_qrcode with the legacy panel's
// query and headers and returns the poll token plus the QR image content
// (tui2-retirement S4#12).
func TestWechatRequestQRCode(t *testing.T) {
	rec := &ilinkRecorder{body: `{"qrcode":"qr-token-1","qrcode_img_content":"https://weixin.qq.com/x/ABC"}`}
	srv := httptest.NewServer(rec)
	defer srv.Close()

	// A trailing slash on the base URL (how a config value may be written) is tolerated.
	token, img, err := WechatRequestQRCode(context.Background(), srv.URL+"/")
	if err != nil {
		t.Fatalf("WechatRequestQRCode: %v", err)
	}
	if token != "qr-token-1" || img != "https://weixin.qq.com/x/ABC" {
		t.Fatalf("token=%q img=%q, want qr-token-1 / the image content", token, img)
	}
	path, query, authType, contentType := rec.request()
	if path != ilinkGetQRCodePath || query != "bot_type=3" {
		t.Fatalf("request = %s?%s, want %s?bot_type=3", path, query, ilinkGetQRCodePath)
	}
	if authType != "ilink_bot_token" || contentType != "application/json" {
		t.Fatalf("headers AuthorizationType=%q Content-Type=%q, want ilink_bot_token / application/json", authType, contentType)
	}
}

// The adapter method is the same request against the adapter's own base URL.
func TestWechatAdapterAuthenticateQRCodeUsesPackageRequest(t *testing.T) {
	rec := &ilinkRecorder{body: `{"qrcode":"qr-token-2","qrcode_img_content":"img"}`}
	srv := httptest.NewServer(rec)
	defer srv.Close()
	a, err := newWechatAdapter("wx", config.IMConfig{}, config.IMAdapterConfig{Extra: map[string]any{"base_url": srv.URL}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	token, img, err := a.AuthenticateQRCode(context.Background())
	if err != nil || token != "qr-token-2" || img != "img" {
		t.Fatalf("AuthenticateQRCode = %q, %q, %v", token, img, err)
	}
	if path, _, _, _ := rec.request(); path != ilinkGetQRCodePath {
		t.Fatalf("request path = %q", path)
	}
}

// Errors name the step that failed: a non-200 status carries the body, an
// empty token and a non-JSON body are rejected like the legacy panel did.
func TestWechatRequestQRCodeErrors(t *testing.T) {
	cases := []struct {
		name string
		rec  *ilinkRecorder
		want string
	}{
		{"http status", &ilinkRecorder{status: http.StatusInternalServerError, body: `{"ret":1}`}, "status=500"},
		{"empty token", &ilinkRecorder{body: `{"qrcode":"","qrcode_img_content":"x"}`}, "empty qrcode token"},
		{"not json", &ilinkRecorder{body: `not json`}, "decode qrcode response"},
	}
	for _, tc := range cases {
		srv := httptest.NewServer(tc.rec)
		_, _, err := WechatRequestQRCode(context.Background(), srv.URL)
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err = %v, want it to contain %q", tc.name, err, tc.want)
		}
	}
	srv := httptest.NewServer(&ilinkRecorder{})
	url := srv.URL
	srv.Close()
	if _, _, err := WechatRequestQRCode(context.Background(), url); err == nil || !strings.Contains(err.Error(), "qrcode request") {
		t.Fatalf("unreachable host: err = %v, want a qrcode request error", err)
	}
}

// WechatPollQRCode reports each status of a login as iLink returns it, with
// the bot token only once confirmed; the token travels in the query.
func TestWechatPollQRCode(t *testing.T) {
	statuses := []string{"wait", "scanned", "confirmed"}
	var mu sync.Mutex
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != ilinkGetQRCodeStatus || r.URL.RawQuery != "qrcode=qr-token-1" {
			t.Errorf("request = %s?%s, want %s?qrcode=qr-token-1", r.URL.Path, r.URL.RawQuery, ilinkGetQRCodeStatus)
		}
		mu.Lock()
		status := statuses[calls]
		calls++
		mu.Unlock()
		token := ""
		if status == "confirmed" {
			token = "bot-token-1"
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"status": status, "bot_token": token})
	}))
	defer srv.Close()

	want := []struct{ status, token string }{{"wait", ""}, {"scanned", ""}, {"confirmed", "bot-token-1"}}
	for i, w := range want {
		status, token, err := WechatPollQRCode(context.Background(), srv.URL, "qr-token-1")
		if err != nil {
			t.Fatalf("poll %d: %v", i, err)
		}
		if status != w.status || token != w.token {
			t.Fatalf("poll %d = %q, %q, want %q, %q", i, status, token, w.status, w.token)
		}
	}
}

// A poll against a dead host and a non-JSON answer are errors, not statuses.
func TestWechatPollQRCodeErrors(t *testing.T) {
	srv := httptest.NewServer(&ilinkRecorder{body: `not json`})
	if _, _, err := WechatPollQRCode(context.Background(), srv.URL, "tok"); err == nil || !strings.Contains(err.Error(), "decode status response") {
		t.Fatalf("not json: err = %v", err)
	}
	url := srv.URL
	srv.Close()
	if _, _, err := WechatPollQRCode(context.Background(), url, "tok"); err == nil || !strings.Contains(err.Error(), "status request") {
		t.Fatalf("unreachable host: err = %v", err)
	}
}

// The poll token travels in the query escaped: iLink issues tokens the user
// never types, and a reserved character in one must not split the query or
// end the URL. The raw query is the escaped form and the server sees the
// original token through r.URL.Query() (#6221 follow-up).
func TestWechatPollQRCodeEscapesReservedTokenCharacters(t *testing.T) {
	const token = "a b&c=d/e?f"
	var mu sync.Mutex
	var raw, seen string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		raw, seen = r.URL.RawQuery, r.URL.Query().Get("qrcode")
		mu.Unlock()
		_, _ = w.Write([]byte(`{"status":"wait"}`))
	}))
	defer srv.Close()
	if _, _, err := WechatPollQRCode(context.Background(), srv.URL, token); err != nil {
		t.Fatalf("WechatPollQRCode: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if raw != "qrcode=a+b%26c%3Dd%2Fe%3Ff" {
		t.Fatalf("raw query = %q, want the escaped token", raw)
	}
	if seen != token {
		t.Fatalf("the server saw qrcode = %q, want the original token %q", seen, token)
	}
}

// An empty base URL means the public iLink host; a configured one is used as
// written (surrounding slashes trimmed).
func TestWechatQRURL(t *testing.T) {
	if got := wechatQRURL("", ilinkGetQRCodePath); got != ilinkBaseURL+ilinkGetQRCodePath {
		t.Fatalf("default = %q", got)
	}
	if got := wechatQRURL(" https://ilink.example.com/ ", ilinkGetQRCodeStatus); got != "https://ilink.example.com"+ilinkGetQRCodeStatus {
		t.Fatalf("custom = %q", got)
	}
}
