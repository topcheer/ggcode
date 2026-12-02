//go:build integration

package tool

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// liveViewer records frames/urls with atomic counters (called from the
// browser tool's viewer goroutine).
type liveViewer struct {
	frames atomic.Int64
	urls   atomic.Value // string
}

func (v *liveViewer) Frame(jpeg []byte)    { v.frames.Add(1) }
func (v *liveViewer) Navigated(url string) { v.urls.Store(url) }
func (v *liveViewer) Active(_, _ string)   {}
func (v *liveViewer) Closed(reason string) {}

// End-to-end for the Preview mirror (docs/design/desktop-preview-panel.md):
// with a viewer attached, a real `browser navigate` to a local page must
// (1) produce screencast JPEG frames, (2) report the tab URL, and (3) keep
// producing frames AFTER the action finished - the post-action freeze must
// not put the mirrored tab to sleep.
func TestBrowserIntegration_ViewerMirrorsAgentTab(t *testing.T) {
	if findChromeExecutable() == "" {
		t.Skip("Chrome/Chromium not available")
	}
	// An animated page: screencast only emits frames when the page repaints.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><title>mirror</title><body style="margin:0;background:#123">
<div id="b" style="width:80px;height:80px;background:#e66;border-radius:50%"></div>
<script>let x=0;setInterval(()=>{x=(x+6)%400;document.getElementById('b').style.transform='translateX('+x+'px)'},100)</script>
</body>`))
	}))
	defer srv.Close()

	b := NewBrowser()
	v := &liveViewer{}
	detach := b.attachViewer(v)
	defer detach.Detach()
	defer b.doCloseSession("default", "itest")

	result := runBrowserAction(t, b, "navigate", map[string]interface{}{"url": srv.URL, "wait_for": "body"})
	if result.IsError {
		t.Fatalf("navigate failed: %s", result.Content)
	}

	// (1) frames arrive, (2) URL reported.
	deadline := time.Now().Add(15 * time.Second)
	for v.frames.Load() == 0 || v.urls.Load() == nil {
		if time.Now().After(deadline) {
			t.Fatalf("no mirror output: frames=%d urls=%v", v.frames.Load(), v.urls.Load())
		}
		time.Sleep(50 * time.Millisecond)
	}
	got, _ := v.urls.Load().(string)
	if !strings.HasPrefix(got, srv.URL) {
		t.Fatalf("mirrored URL = %q, want %s", got, srv.URL)
	}
	// (3) the page keeps animating, so frames keep coming after the action.
	first := v.frames.Load()
	time.Sleep(1500 * time.Millisecond)
	if v.frames.Load() <= first {
		t.Fatalf("mirrored tab was frozen after the action: frames stayed at %d", first)
	}
	t.Logf("mirror ok: frames=%d url=%s", v.frames.Load(), got)
}
