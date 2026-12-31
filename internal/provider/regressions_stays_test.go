// stays regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	anthropic "github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
)

// ---- from zz_issue3933_test.go ----

func TestIssue3933_SkippedEntryStaysReachable(t *testing.T) {
	tp := &TapeProvider{mode: "replay", order: []*llmTapeEntry{
		{Key: "A", Kind: "chat"},
		{Key: "B", Kind: "chat"},
		{Key: "A", Kind: "chat"},
	}}
	if e := tp.take("A"); e == nil || e.Key != "A" {
		t.Fatal("first take(A) failed")
	}
	if e := tp.take("A"); e == nil || e.Key != "A" {
		t.Fatal("second take(A) failed")
	}

	if e := tp.take("B"); e == nil || e.Key != "B" {
		t.Fatalf("skipped B must stay reachable, got %+v", e)
	}

	if e := tp.take("A"); e != nil {
		t.Fatalf("exhausted tape must return nil, got %+v", e)
	}
}

func TestIssue3933_FIFOFallbackServesEarliest(t *testing.T) {
	tp := &TapeProvider{mode: "replay", order: []*llmTapeEntry{
		{Key: "A", Kind: "chat"},
		{Key: "B", Kind: "chat"},
	}}
	if e := tp.take("Z"); e == nil || e.Key != "A" {
		t.Fatalf("FIFO fallback must serve the earliest entry, got %+v", e)
	}
}

type zeroEventProvider struct{ fakeTapeProvider }

func (z *zeroEventProvider) ChatStream(ctx context.Context, messages []Message, tools []ToolDefinition) (<-chan StreamEvent, error) {
	out := make(chan StreamEvent)
	close(out)
	return out, nil
}

func TestIssue3933_ZeroEventStreamRecorded(t *testing.T) {
	dir := t.TempDir()
	tape := filepath.Join(dir, "tape.jsonl")
	t.Setenv("GGCODE_LLM_TAPE", "record:"+tape)
	rp, ok := WrapLLMTapeFromEnv(&zeroEventProvider{}).(*TapeProvider)
	if !ok {
		t.Fatal("record mode must wrap")
	}
	msgs := []Message{{Role: "user", Content: []ContentBlock{TextBlock("q")}}}
	out, err := rp.ChatStream(context.Background(), msgs, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range out {
	}

	raw, err := os.ReadFile(tape)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 || !contains3933(string(raw), `"stream"`) {
		t.Fatalf("zero-event stream must be recorded as a placeholder, tape=%q", raw)
	}
}

func contains3933(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

var _ = os.Getenv

// ---- from zz_review_files_400_test.go ----

func anthropicAPIError(t *testing.T, status int, body string) *anthropic.Error {
	t.Helper()
	var apiErr anthropic.Error
	if err := apiErr.UnmarshalJSON([]byte(body)); err != nil {
		t.Fatalf("UnmarshalJSON: %v", err)
	}
	apiErr.StatusCode = status
	return &apiErr
}

// A 400 whose body says the endpoint has no Files API is the one 400 that may
// disable uploads for the provider lifetime.
func TestFilesAPI_400UnsupportedIsPermanent(t *testing.T) {
	u := newFileUploader(&anthropic.Client{}, "")
	u.noteFailure("k1", anthropicAPIError(t, 400,
		`{"type":"error","error":{"type":"invalid_request_error","message":"Files API is not supported on this endpoint"}}`))
	u.mu.Lock()
	broken := u.endpointBroken
	failedN := len(u.failed)
	u.mu.Unlock()
	if !broken {
		t.Fatal("400 'Files API not supported' must disable Files API for the provider lifetime")
	}
	if failedN != 0 {
		t.Fatalf("permanent failure must not be recorded per-hash, failed=%d", failedN)
	}
}

// Any other 400 is content-level: a rejected image on the very first upload
// used to switch the Files API off for good. It must stay per-hash transient
// so the next image still tries to upload.
func TestFilesAPI_Plain400OnFirstUploadStaysTransient(t *testing.T) {
	var uploads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/files" || r.Method != http.MethodPost {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if uploads.Add(1) == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"image exceeds the maximum allowed size"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"file_ok","type":"file","filename":"a.png","file_size":10,"created_at":"2024-01-01T00:00:00Z"}`))
	}))
	defer srv.Close()

	t.Setenv("GGCODE_FILES_API", "1")
	client := anthropic.NewClient(option.WithAPIKey("k"), option.WithBaseURL(srv.URL))
	u := newFileUploader(&client, srv.URL)
	if !u.enabled {
		t.Fatal("precondition: uploader must be enabled")
	}

	if id, ok := u.resolve(context.Background(), "image/png", []byte("first-image-bytes")); ok || id != "" {
		t.Fatalf("first upload should fail, got (%q, %v)", id, ok)
	}
	u.mu.Lock()
	broken := u.endpointBroken
	failedN := len(u.failed)
	u.mu.Unlock()
	if broken {
		t.Fatal("content-level 400 on the first upload disabled Files API for the provider lifetime")
	}
	if failedN != 1 {
		t.Fatalf("content-level 400 not recorded per-hash: failed=%d", failedN)
	}

	id, ok := u.resolve(context.Background(), "image/png", []byte("second-image-bytes"))
	if !ok || id != "file_ok" {
		t.Fatalf("second image must still be uploaded after a content-level 400, got (%q, %v)", id, ok)
	}
	if n := uploads.Load(); n != 2 {
		t.Fatalf("upload attempts = %d, want 2", n)
	}
}

func TestFilesAPI_UnsupportedClassifier(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"files api not supported", `{"error":{"message":"Files API is not supported"}}`, true},
		{"unknown files route", `{"error":{"message":"Invalid URL (POST /v1/files)"}}`, true},
		{"image too large", `{"error":{"message":"image exceeds the maximum allowed size"}}`, false},
		{"image type unsupported", `{"error":{"message":"unsupported image file type"}}`, false},
		{"empty body", ``, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := filesAPIUnsupported(anthropicAPIError(t, 400, tc.body)); got != tc.want {
				t.Errorf("filesAPIUnsupported(%s) = %v, want %v", tc.body, got, tc.want)
			}
		})
	}
}
