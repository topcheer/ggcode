//go:build integration

package tool

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// liveViewer records frames/urls with atomic counters (called from the
// browser tool's viewer goroutine).
type liveViewer struct {
	frames atomic.Int64
	urls   atomic.Value // string
	marks  atomic.Int64
	last   atomic.Value // ViewAnnotation
	vw     atomic.Value // float64
}

func (v *liveViewer) Frame(jpeg []byte)    { v.frames.Add(1) }
func (v *liveViewer) Navigated(url string) { v.urls.Store(url) }
func (v *liveViewer) Active(_, _ string)   {}
func (v *liveViewer) Closed(reason string) {}
func (v *liveViewer) Annotate(ev ViewAnnotation) {
	v.last.Store(ev)
	v.marks.Add(1)
}
func (v *liveViewer) Layout(vw, vh float64) {
	v.vw.Store(vw)
}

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
<div id="b" style="width:80px;height:80px;background:#e66;border-radius:50%" onclick="window.__clicks=(window.__clicks||0)+1"></div>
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

	// (4) a click action is annotated at the button's centre BEFORE it is
	// dispatched, in page CSS pixels with the viewport size.
	v.marks.Store(0)
	result = runBrowserAction(t, b, "click", map[string]interface{}{"selector": "#b"})
	if result.IsError {
		t.Fatalf("click failed: %s", result.Content)
	}
	deadline = time.Now().Add(3 * time.Second)
	for v.marks.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("click produced no annotation for the viewer")
		}
		time.Sleep(20 * time.Millisecond)
	}
	mark, _ := v.last.Load().(ViewAnnotation)
	// The 80x80 button translates 0..400px along x at y=0; its centre is
	// therefore x in [40,440], y in [40]; the viewport is the 1280-wide
	// window minus browser chrome, so only the width is pinned.
	if mark.Kind != "click" || mark.Label != "#b" {
		t.Fatalf("annotation = %+v, want click on #b", mark)
	}
	if mark.X < 40 || mark.X > 440 || mark.Y < 30 || mark.Y > 50 || mark.VW != 1280 || mark.VH <= 0 {
		t.Fatalf("annotation off the button centre / wrong viewport: %+v", mark)
	}
	// (5) the viewport size is reported to viewers (pointer mapping).
	deadline = time.Now().Add(3 * time.Second)
	for {
		if w, ok := v.vw.Load().(float64); ok && w == 1280 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("layout not reported: vw=%v", v.vw.Load())
		}
		time.Sleep(20 * time.Millisecond)
	}
	// (6) co-browsing: a forwarded click at the button's current centre
	// really clicks it in the agent's tab.
	_, tab := b.currentViewTab()
	centerJS := `(() => { const r = document.getElementById('b').getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + r.height / 2 }; })()`
	cctx, ccancel := context.WithTimeout(tab.ctx, 3*time.Second)
	pt, err := chromedp.Run(cctx, chromedp.Evaluate[annotPoint](centerJS))
	ccancel()
	if err != nil {
		t.Fatalf("cannot read button centre: %v", err)
	}
	// The agent's own `browser click` above already counted one; the forwarded
	// click must add exactly one more.
	before := 0
	{
		bctx, bcancel := context.WithTimeout(tab.ctx, 2*time.Second)
		n, _ := chromedp.Run(bctx, chromedp.Evaluate[any](`window.__clicks||0`))
		bcancel()
		if f, ok := n.(float64); ok {
			before = int(f)
		}
	}
	if err := b.DispatchViewInput("click", pt.X, pt.Y, 0); err != nil {
		t.Fatalf("dispatch click: %v", err)
	}
	clicks := before
	for i := 0; i < 20 && clicks == before; i++ {
		time.Sleep(50 * time.Millisecond)
		ectx, ecancel := context.WithTimeout(tab.ctx, 2*time.Second)
		n, _ := chromedp.Run(ectx, chromedp.Evaluate[any](`window.__clicks||0`))
		ecancel()
		if f, ok := n.(float64); ok {
			clicks = int(f)
		}
	}
	if clicks != before+1 {
		t.Fatalf("forwarded click did not reach the page: __clicks=%d (before dispatch %d)", clicks, before)
	}
	t.Logf("mirror ok: frames=%d url=%s marks=%d last=%+v cobrowse-clicks=%d", v.frames.Load(), got, v.marks.Load(), mark, clicks)
}
