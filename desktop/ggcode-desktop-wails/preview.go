package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/topcheer/ggcode/desktop/wailskit"
	"github.com/topcheer/ggcode/internal/debug"
)

// Desktop Preview panel (docs/design/desktop-preview-panel.md).
//
// Go side of the panel:
//   - previewToken guards the MJPEG stream served from the Wails asset
//     server at /__preview/stream (same origin as the app, 127.0.0.1 only
//     by construction, token per process).
//   - PreviewAttach/Detach register the hub as a viewer on the browser tool
//     (agent mode); frames then flow to the stream.
//   - PreviewProbeURL tells the frontend whether a dev server can be
//     embedded in the iframe (X-Frame-Options / CSP frame-ancestors).
const previewStreamPath = "/__preview/stream"

const previewKeepAlive = 2 * time.Second

func newPreviewToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString([]byte(time.Now().String()))[:32]
	}
	return hex.EncodeToString(b)
}

// PreviewStreamURL returns the same-origin MJPEG URL for the agent mirror.
func (a *App) PreviewStreamURL() string {
	return previewStreamPath + "?token=" + a.previewToken
}

// PreviewAttach switches the panel to agent mode: the hub starts following
// the tab the agent's browser tool drives.
func (a *App) PreviewAttach() error {
	if a.chat == nil {
		return errors.New("chat is not ready")
	}
	if err := a.chat.Preview().Attach(); err != nil {
		return err
	}
	a.chat.Preview().EmitState()
	return nil
}

// PreviewDetach leaves agent mode.
func (a *App) PreviewDetach() {
	if a.chat != nil {
		a.chat.Preview().Detach()
	}
}

// PreviewSetDevice sets the mirrored tab's viewport (agent mode): the
// agent's following browser actions see the same width.
func (a *App) PreviewSetDevice(width, height int) error {
	if a.chat == nil {
		return errors.New("chat is not ready")
	}
	return a.chat.Preview().SetDevice(width, height)
}

// PreviewInput forwards a pointer event from the mirror to the agent's tab
// (co-browsing, agent mode): kind move|down|up|click|wheel, x/y in page
// CSS pixels, deltaY for wheel.
func (a *App) PreviewInput(kind string, x, y, deltaY float64) error {
	if a.chat == nil {
		return errors.New("chat is not ready")
	}
	return a.chat.Preview().Input(kind, x, y, deltaY)
}

// PreviewState snapshots the mirror for the panel.
func (a *App) PreviewState() wailskit.PreviewState {
	if a.chat == nil {
		return wailskit.PreviewState{}
	}
	return a.chat.Preview().State()
}

// PreviewProbeResult reports whether a URL can live in the panel's iframe.
type PreviewProbeResult struct {
	URL         string `json:"url"`
	Embeddable  bool   `json:"embeddable"`
	Reason      string `json:"reason,omitempty"`
	StatusCode  int    `json:"statusCode"`
	ContentType string `json:"contentType,omitempty"`
}

// PreviewProbeURL fetches the URL and checks the headers that would make a
// browser refuse to render it in an iframe. Network failures are reported
// as not embeddable with the error text, so the panel can fall back to the
// agent mirror or show the reason.
func (a *App) PreviewProbeURL(rawURL string) (PreviewProbeResult, error) {
	res := PreviewProbeResult{URL: rawURL}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		res.Reason = "only http(s) URLs can be previewed"
		return res, nil
	}
	client := &http.Client{Timeout: 4 * time.Second}
	resp, err := client.Get(u.String())
	if err != nil {
		res.Reason = err.Error()
		return res, nil
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32<<10))
	res.StatusCode = resp.StatusCode
	res.ContentType = resp.Header.Get("Content-Type")
	if reason := iframeBlockReason(resp.Header); reason != "" {
		res.Reason = reason
		return res, nil
	}
	res.Embeddable = true
	return res, nil
}

// iframeBlockReason returns why a response cannot be framed, or "".
func iframeBlockReason(h http.Header) string {
	xfo := strings.ToLower(strings.TrimSpace(h.Get("X-Frame-Options")))
	switch {
	case strings.HasPrefix(xfo, "deny"):
		return "the page sends X-Frame-Options: DENY"
	case strings.HasPrefix(xfo, "sameorigin"):
		return "the page sends X-Frame-Options: SAMEORIGIN"
	case strings.HasPrefix(xfo, "allow-from"):
		return "the page sends X-Frame-Options: ALLOW-FROM"
	}
	for _, csp := range h.Values("Content-Security-Policy") {
		for _, directive := range strings.Split(csp, ";") {
			parts := strings.Fields(directive)
			if len(parts) == 0 || !strings.EqualFold(parts[0], "frame-ancestors") {
				continue
			}
			for _, src := range parts[1:] {
				if src == "*" {
					return ""
				}
			}
			return "the page's Content-Security-Policy frame-ancestors excludes the app"
		}
	}
	return ""
}

// servePreviewStream is the Wails asset-server handler: the MJPEG stream
// consumed by the panel's <img>. Requests without the process token get 403.
func (a *App) servePreviewStream(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != previewStreamPath {
		http.NotFound(w, r)
		return
	}
	if a.previewToken == "" || r.URL.Query().Get("token") != a.previewToken {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	if a.chat == nil {
		http.Error(w, "chat not ready", http.StatusServiceUnavailable)
		return
	}
	hub := a.chat.Preview()
	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=ggpreviewframe")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ctx := r.Context()
	var last []byte
	write := func(jpeg []byte) {
		if _, err := fmt.Fprintf(w, "--ggpreviewframe\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n", len(jpeg)); err != nil {
			return
		}
		_, _ = w.Write(jpeg)
		_, _ = w.Write([]byte("\r\n"))
		flusher.Flush()
	}
	debug.Log("desktop", "preview: stream opened")
	defer debug.Log("desktop", "preview: stream closed")
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		waitCtx, cancel := context.WithTimeout(ctx, previewKeepAlive)
		frame, ok := hub.NextFrame(waitCtx)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if ok {
			last = frame
			write(frame)
			continue
		}
		// No new frame within the keep-alive window: repeat the last one so
		// the <img> never shows a stale connection as a dead stream.
		if last != nil {
			write(last)
		}
	}
}
