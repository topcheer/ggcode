// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package main

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/topcheer/ggcode/desktop/wailskit"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_issue1183_test.go ----

func TestTeardownChatBridgeClearsActiveBridge(t *testing.T) {
	a := &App{chat: mustChatBridge(t)}
	wailskit.SetChatBridge(a.chat)

	a.teardownChatBridge()

	if a.chat != nil {
		t.Fatal("teardownChatBridge left a.chat set: old bridge would leak session lock / A2A port / tunnel (#1183)")
	}
	if wailskit.GetChatBridge() != nil {
		t.Fatal("shared chat bridge pointer still set after teardown: old OnStreamEvent wiring would double-emit (#1183)")
	}
}

func mustChatBridge(t *testing.T) *wailskit.ChatBridge {
	t.Helper()
	b, err := wailskit.NewChatBridge()
	if err != nil {
		t.Skipf("NewChatBridge unavailable in test env: %v", err)
	}
	return b
}

func TestTeardownChatBridgeNilSafe(t *testing.T) {
	a := &App{}
	a.teardownChatBridge()
	if a.chat != nil {
		t.Fatal("a.chat set by teardown on an empty app")
	}
}

// ---- from zz_issue2410_2411_test.go ----

func TestIssue2410EveryNotificationEmitCarriesCount(t *testing.T) {
	b, err := os.ReadFile("notifications.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	emitRe := regexp.MustCompile(`EventsEmit\(wctx, "notification", map\[string\]string\{`)
	n := len(emitRe.FindAllString(s, -1))
	if n < 5 {
		t.Fatalf("expected >=5 notification emit sites, found %d", n)
	}
	if got := strings.Count(s, `"count": itoa(count)`); got != n {
		t.Fatalf("emit sites=%d but count-armed=%d (every emit must carry count)", n, got)
	}
	fe, err := os.ReadFile("frontend/src/components/ChatView.tsx")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(fe), `EventsOn('notification'`) {
		t.Fatal("frontend must subscribe to 'notification' (#2410: zero subscribers was the bug)")
	}
}

func TestIssue2411ApprovalDedicatedLane(t *testing.T) {
	b, err := os.ReadFile("notifications.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		"approvalQueue: make(chan unixToast, 8)",
		`safego.Go("notify-approval-worker", nm.drainApprovalQueue)`,
		"case nm.approvalQueue <-",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing approval fast-lane element: %q", want)
		}
	}

	i := strings.Index(s, "func (nm *NotificationManager) NotifyApprovalNeeded")
	j := strings.Index(s[i+5:], "\nfunc ")
	if j < 0 {
		j = len(s) - i - 5
	} else {
		j += i + 5
	}
	body := s[i:j]
	for _, banned := range []string{"enqueueWinToast(title, body)", "showOSNotification(title, body)"} {
		if strings.Contains(body, banned) {
			t.Fatalf("approval path still uses bulk lane: %q", banned)
		}
	}
	if !strings.Contains(body, "enqueueApproval(title, body)") {
		t.Fatal("approval path must enqueue into the dedicated lane")
	}
}

func TestIssue2411ApprovalWorkerNeverReentersBulkLane(t *testing.T) {
	b, err := os.ReadFile("notifications.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "func (nm *NotificationManager) drainApprovalQueue")
	if i < 0 {
		t.Fatal("drainApprovalQueue not found")
	}
	j := strings.Index(s[i:], "\nfunc ")
	if j < 0 {
		j = len(s) - i
	} else {
		j += i
	}
	body := s[i:j]
	for _, banned := range []string{
		"showOSNotification",
		"enqueueUnixToast",
		"enqueueWinToast",
	} {
		if strings.Contains(body, banned) {
			t.Fatalf("approval worker re-enters the bulk lane: %q", banned)
		}
	}
	for _, want := range []string{
		"deliverUnix",
		"runWinToast",
		`safego.Run("notify-approval-toast"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("approval worker missing direct-delivery element: %q", want)
		}
	}
}

// ---- from zz_issue671_test.go ----

func utf16LEWithBOM(s string) []byte {
	u := utf16.Encode([]rune(s))
	out := []byte{0xFF, 0xFE}
	for _, r := range u {
		out = append(out, byte(r), byte(r>>8))
	}
	return out
}

func TestIssue671_UTF16TxtNotLabelledTextPlain(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "utf16.txt")
	if err := os.WriteFile(p, utf16LEWithBOM("hello world"), 0644); err != nil {
		t.Fatal(err)
	}

	att := readClipboardFileAttachment(p)
	if att.Error == "" {
		t.Fatalf("UTF-16 content must still be rejected as binary (intentional heuristic), got %+v", att)
	}
	if att.Kind != "binary" {
		t.Fatalf("expected Kind=binary, got %q", att.Kind)
	}
	if strings.HasPrefix(att.MimeType, "text/") {
		t.Fatalf("#671 regression: binary-rejected attachment still labelled %q while Kind=%q Error=%q — fields contradict",
			att.MimeType, att.Kind, att.Error)
	}
	if att.MimeType != "application/octet-stream" {
		t.Fatalf("expected sniffed-and-downgraded application/octet-stream, got %q", att.MimeType)
	}
}

func TestIssue671_RenamedImageExtNotTrusted(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "fake.png")

	if err := os.WriteFile(p, []byte{0x00, 0x01, 0x02, 0x03, 0xFE, 0xFF}, 0644); err != nil {
		t.Fatal(err)
	}

	att := readClipboardFileAttachment(p)
	if att.Error == "" {
		t.Fatalf("expected binary rejection, got %+v", att)
	}
	if strings.HasPrefix(att.MimeType, "image/") {
		t.Fatalf("#671 regression: extension-derived %q kept for non-image content", att.MimeType)
	}
	if att.MimeType != "application/octet-stream" {
		t.Fatalf("expected application/octet-stream, got %q", att.MimeType)
	}
}

func TestIssue671_UTF8TextKeepsRicherExtMime(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "data.csv")
	if err := os.WriteFile(p, []byte("a,b\n1,2\n"), 0644); err != nil {
		t.Fatal(err)
	}

	att := readClipboardFileAttachment(p)
	if att.Error != "" {
		t.Fatalf("UTF-8 CSV must paste as text, got error %q", att.Error)
	}
	if att.Kind != "text" {
		t.Fatalf("expected Kind=text, got %q", att.Kind)
	}
	if !strings.HasPrefix(att.MimeType, "text/csv") {
		t.Fatalf("expected richer extension mime text/csv to be kept, got %q", att.MimeType)
	}
}

func TestIssue671_UTF8TextUnknownExtSniffed(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "notes.weirdext")
	if err := os.WriteFile(p, []byte("plain utf-8 text"), 0644); err != nil {
		t.Fatal(err)
	}

	att := readClipboardFileAttachment(p)
	if att.Kind != "text" || att.Error != "" {
		t.Fatalf("expected accepted text, got Kind=%q Error=%q", att.Kind, att.Error)
	}
	if !strings.HasPrefix(att.MimeType, "text/plain") {
		t.Fatalf("expected sniffed text/plain, got %q", att.MimeType)
	}
}

func TestIssue671_ImageBranchUnchanged(t *testing.T) {
	dir := t.TempDir()

	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "dot.txt")
	if err := os.WriteFile(p, buf.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}

	att := readClipboardFileAttachment(p)
	if att.Error != "" {
		t.Fatalf("real image must attach, got error %q", att.Error)
	}
	if att.Kind != "image" {
		t.Fatalf("expected Kind=image (content wins over extension), got %q", att.Kind)
	}
	if !strings.HasPrefix(att.MimeType, "image/png") {
		t.Fatalf("expected content-sniffed image/png, got %q", att.MimeType)
	}
	if att.Data == "" {
		t.Fatal("expected base64 data payload")
	}
}

func TestIssue671_NoSelfContradictionOnAnyPath(t *testing.T) {
	dir := t.TempDir()
	cases := map[string][]byte{
		"utf8.txt":     []byte("hello"),
		"utf16.txt":    utf16LEWithBOM("hello"),
		"binary.bin":   {0x00, 0x01, 0xFF, 0xFE, 0x7F},
		"misext.csv":   {0xDE, 0xAD, 0xBE, 0xEF, 0x00},
		"misext2.json": utf16LEWithBOM(`{"a":1}`),
	}
	for name, data := range cases {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0644); err != nil {
			t.Fatal(err)
		}
		att := readClipboardFileAttachment(p)
		if att.Kind == "binary" && strings.HasPrefix(att.MimeType, "text/") {
			t.Errorf("%s: binary rejection with text/* mime %q — fields contradict", name, att.MimeType)
		}
		if att.Kind == "text" && !strings.HasPrefix(att.MimeType, "text/") {
			t.Errorf("%s: accepted text with non-text mime %q — fields contradict", name, att.MimeType)
		}
	}
}

// ---- from zz_issue675_test.go ----

func writeFixture(t *testing.T, name string, content []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("writing fixture %s: %v", name, err)
	}
	return path
}

func TestIssue675_XMLFamilyExtensionMimesPreserved(t *testing.T) {
	cases := []struct {
		ext     string
		content []byte
	}{
		{".svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)},
		{".xml", []byte(`<?xml version="1.0"?><root/>`)},
		{".json", []byte(`{"a": 1}`)},
		{".csv", []byte("a,b\n1,2\n")},
		{".txt", []byte("plain hello\n")},
		{".yaml", []byte("a: 1\n")},

		{".png", []byte("this is really just plain text, not a png image\n")},
	}
	for _, tc := range cases {
		t.Run(tc.ext, func(t *testing.T) {
			path := writeFixture(t, "f"+tc.ext, tc.content)
			att := readClipboardFileAttachment(path)
			if att.Kind != "text" || att.Error != "" {
				t.Fatalf("%s content must classify as clean text, got kind=%q err=%q", tc.ext, att.Kind, att.Error)
			}
			extMime := mime.TypeByExtension(tc.ext)
			qualifies := extMime != "" && isTextualExtensionMime(extMime)
			if qualifies {
				if att.MimeType != extMime {
					t.Fatalf("%s: textual extension mime %q must be kept, got %q", tc.ext, extMime, att.MimeType)
				}
			} else {
				if extMime != "" && att.MimeType == extMime {
					t.Fatalf("%s: non-textual extension mime %q must NOT be kept in the text branch", tc.ext, extMime)
				}
				if !strings.HasPrefix(att.MimeType, "text/") {
					t.Fatalf("%s: fallback mime must be the sniffed text/* value, got %q", tc.ext, att.MimeType)
				}
			}
		})
	}
}

func TestIssue675_IsTextualExtensionMime(t *testing.T) {
	for _, m := range []string{
		"text/plain", "text/csv", "text/html; charset=utf-8",
		"image/svg+xml", "application/xml", "text/xml", "application/rss+xml",
		"application/json", "application/javascript", "application/yaml",
		"application/x-yaml", "application/toml",
	} {
		if !isTextualExtensionMime(m) {
			t.Errorf("%q must be textual (#675)", m)
		}
	}
	for _, m := range []string{
		"image/png", "image/jpeg", "application/pdf", "application/zip",
		"application/octet-stream", "audio/mpeg", "video/mp4", "",
	} {
		if isTextualExtensionMime(m) {
			t.Errorf("%q must NOT be textual", m)
		}
	}
}

// ---- from zz_issue700_test.go ----

// #700: lastCloseAttempt is shared between the hotkey tray goroutine and the
// UI thread; it must stay an atomic. Every value a reader observes under the
// storm is a live timestamp (a torn read of a plain pointer would surface as
// a zero or garbage time), and the slot is still usable once the storm is over.
func TestIssue700LastCloseAttemptConcurrentAccess(t *testing.T) {
	a := NewApp()

	const goroutines = 8
	const ops = 200
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for g := 0; g < goroutines; g++ {
		go func(g int) {
			defer wg.Done()
			for i := 0; i < ops; i++ {
				if g%2 == 0 {
					now := time.Now()
					a.lastCloseAttempt.Store(&now)
				} else {
					a.lastCloseAttempt.Store(nil)
				}

				if got := a.lastCloseAttempt.Load(); got != nil && (got.IsZero() || got.Year() < 2024) {
					t.Errorf("loaded lastCloseAttempt = %v, want a live timestamp or nil", got)
					return
				}
			}
		}(g)
	}
	wg.Wait()

	a.lastCloseAttempt.Store(nil)
	if a.lastCloseAttempt.Load() != nil {
		t.Fatal("lastCloseAttempt must be clearable after the concurrent storm")
	}
	now := time.Now()
	a.lastCloseAttempt.Store(&now)
	if got := a.lastCloseAttempt.Load(); got == nil || !got.Equal(now) {
		t.Fatalf("lastCloseAttempt after the storm = %v, want the freshly stored %v", got, now)
	}
}

func TestIssue700LastCloseAttemptSemantics(t *testing.T) {
	a := NewApp()
	if a.lastCloseAttempt.Load() != nil {
		t.Fatal("fresh App should have nil lastCloseAttempt")
	}
	now := time.Now()
	a.lastCloseAttempt.Store(&now)
	got := a.lastCloseAttempt.Load()
	if got == nil || !got.Equal(now) {
		t.Fatalf("Load after Store mismatch: got %v want %v", got, now)
	}
	a.lastCloseAttempt.Store(nil)
	if a.lastCloseAttempt.Load() != nil {
		t.Fatal("Store(nil) should clear lastCloseAttempt")
	}
}

// ---- from zz_preview_test.go ----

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
