// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package stt

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---- from zz_1560_fallback_test.go ----

type stub1560 struct {
	text  string
	err   error
	calls int
}

func (s *stub1560) Transcribe(ctx context.Context, req Request) (Result, error) {
	s.calls++
	return Result{Text: s.text, Provider: "stub"}, s.err
}

func TestIssue1560DEmptySuccessDoesNotFallThrough(t *testing.T) {
	primary := &stub1560{text: ""}
	secondary := &stub1560{text: "Thank you."}
	f := NewFallback(primary, secondary)
	res, err := f.Transcribe(context.Background(), Request{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "" {
		t.Fatalf("empty success must stand, got hallucination %q", res.Text)
	}
	if secondary.calls != 0 {
		t.Fatal("secondary must not run on primary success")
	}
}

func TestIssue1560DRealErrorFallsThrough(t *testing.T) {
	primary := &stub1560{err: errors.New("boom")}
	secondary := &stub1560{text: "rescued"}
	f := NewFallback(primary, secondary)
	res, err := f.Transcribe(context.Background(), Request{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "rescued" || secondary.calls != 1 {
		t.Fatalf("real error must fall through, got %q calls=%d", res.Text, secondary.calls)
	}
}

// ---- from zz_issue2055_test.go ----

func writeAudioFile(t *testing.T, size int) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "audio.mp3")
	buf := make([]byte, 1024*1024)
	if err := os.WriteFile(p, buf, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(p, os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(int64(size-1024*1024), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(buf); err != nil {
		t.Fatal(err)
	}
	f.Close()
	fi, _ := os.Stat(p)
	if int(fi.Size()) != size {
		t.Fatalf("setup: wrote %d bytes, want %d", fi.Size(), size)
	}
	return p
}

func TestTranscribeAcceptsAudioAboveImageCeiling(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"text":"ok"}`)
	}))
	defer srv.Close()

	audio := writeAudioFile(t, 25*1024*1024)
	c := NewOpenAICompatible(srv.URL, "k", "whisper-1", "openai")
	res, err := c.Transcribe(context.Background(), Request{Path: audio})
	if err != nil {
		t.Fatalf("25MB audio must transcribe (old 20MB image ceiling regression): %v", err)
	}
	if res.Text != "ok" {
		t.Fatalf("unexpected transcript: %+v", res)
	}
}

func TestTranscribeRejectsAudioAboveAudioLimit(t *testing.T) {
	audio := writeAudioFile(t, MaxAudioSize+1024*1024)
	c := NewOpenAICompatible("http://127.0.0.1:1", "k", "whisper-1", "openai")
	_, err := c.Transcribe(context.Background(), Request{Path: audio})
	if err == nil {
		t.Fatal("oversized audio must fail")
	}
	if !strings.Contains(err.Error(), "exceeds limit") || !strings.Contains(err.Error(), fmt.Sprint(int64(MaxAudioSize))) {
		t.Fatalf("error must name size and limit, got: %v", err)
	}
}
