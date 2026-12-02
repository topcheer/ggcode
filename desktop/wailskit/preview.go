package wailskit

import (
	"context"
	"errors"
	"sync"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/tool"
)

// PreviewState is pushed to the frontend as the `preview:state` event and
// returned by App.PreviewState.
//
// Active: the hub is mirroring the agent's browser (frames flow).
// URL: the mirrored tab's location (empty while inactive).
// Closed: why the mirror is not active ("waiting for the agent's first
// browser action", "waiting for the agent's browser tab", "the agent's
// browser was closed"); empty while active.
// Attached: the frontend asked for a mirror (the viewer is registered on
// the browser tool), i.e. the panel is in agent mode.
type PreviewState struct {
	Attached bool   `json:"attached"`
	Active   bool   `json:"active"`
	URL      string `json:"url"`
	Closed   string `json:"closed,omitempty"`
	// VW/VH: the mirrored tab's viewport in CSS pixels (0 while unknown);
	// the panel maps pointer events back to page coordinates with them.
	VW float64 `json:"vw,omitempty"`
	VH float64 `json:"vh,omitempty"`
}

// PreviewHub is the desktop's BrowserViewer (docs/design/desktop-preview-panel.md).
// It relays screencast frames to the MJPEG stream served by the Wails asset
// handler, turns viewer callbacks into `preview:state` events, and installs
// the dev-server detector hook that produces `preview:candidate` events.
//
// Everything the viewer callbacks touch is guarded by mu; Frame is called
// from the browser tool's frame goroutine and must never block, so frames
// go through a size-2 channel with drop-oldest semantics.
type PreviewHub struct {
	bridge *ChatBridge

	mu       sync.Mutex
	detach   *tool.ViewDetach
	attached bool
	frames   chan []byte
	url      string
	active   bool
	closed   string
	vw, vh   float64
}

const previewFrameQueue = 2

// Preview returns the bridge's preview hub, creating it (and installing the
// dev-server hook) on first use.
func (b *ChatBridge) Preview() *PreviewHub {
	b.previewOnce.Do(func() {
		b.preview = &PreviewHub{bridge: b, frames: make(chan []byte, previewFrameQueue)}
		tool.SetDevServerHook(func(ev tool.DevServerEvent) {
			if b.EmitEvent != nil {
				b.EmitEvent("preview:candidate", ev)
			}
		})
	})
	return b.preview
}

// Attach registers the hub as a browser-tool viewer (panel switched to
// agent mode). Idempotent.
func (h *PreviewHub) Attach() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.attached {
		return nil
	}
	if tool.ActiveBrowser() == nil {
		return errors.New("the browser tool is not available in this session")
	}
	detach, err := tool.AttachBrowserViewer(h)
	if err != nil {
		return err
	}
	h.detach = detach
	h.attached = true
	h.closed = ""
	debug.Log("desktop", "preview: attached to the browser tool")
	return nil
}

// Detach unregisters the viewer (panel left agent mode). Idempotent.
func (h *PreviewHub) Detach() {
	h.mu.Lock()
	detach := h.detach
	h.detach = nil
	h.attached = false
	h.active = false
	h.closed = ""
	h.url = ""
	h.mu.Unlock()
	if detach != nil {
		detach.Detach()
		debug.Log("desktop", "preview: detached from the browser tool")
	}
}

// Frames exposes the frame stream for the MJPEG handler. The channel is
// never closed; it stays empty while nothing is mirrored.
func (h *PreviewHub) Frames() <-chan []byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.frames
}

// State snapshots the hub for the frontend.
func (h *PreviewHub) State() PreviewState {
	h.mu.Lock()
	defer h.mu.Unlock()
	return PreviewState{Attached: h.attached, Active: h.active, URL: h.url, Closed: h.closed, VW: h.vw, VH: h.vh}
}

// NextFrame waits for the next screencast frame; false when ctx ended.
func (h *PreviewHub) NextFrame(ctx context.Context) ([]byte, bool) {
	select {
	case <-ctx.Done():
		return nil, false
	case f := <-h.Frames():
		return f, true
	}
}

// --- tool.BrowserViewer ---

// Frame is called from the browser tool's frame goroutine; it must return
// immediately (drop-oldest when the consumer is slow).
func (h *PreviewHub) Frame(jpeg []byte) {
	buf := make([]byte, len(jpeg))
	copy(buf, jpeg)
	h.mu.Lock()
	ch := h.frames
	h.mu.Unlock()
	select {
	case ch <- buf:
	default:
		select {
		case <-ch:
		default:
		}
		select {
		case ch <- buf:
		default:
		}
	}
}

func (h *PreviewHub) Navigated(url string) {
	h.mu.Lock()
	changed := h.url != url
	h.url = url
	h.mu.Unlock()
	if changed {
		h.EmitState()
	}
}

func (h *PreviewHub) Active(profile, session string) {
	h.mu.Lock()
	h.active = profile != ""
	if h.active {
		h.closed = ""
	}
	h.mu.Unlock()
	h.EmitState()
}

func (h *PreviewHub) Closed(reason string) {
	h.mu.Lock()
	h.active = false
	h.closed = reason
	h.mu.Unlock()
	h.EmitState()
}

// Annotate relays an agent action marker (where the agent is about to
// click / type / scroll) to the panel as `preview:annotate`.
func (h *PreviewHub) Annotate(ev tool.ViewAnnotation) {
	if h.bridge != nil && h.bridge.EmitEvent != nil {
		h.bridge.EmitEvent("preview:annotate", ev)
	}
}

// Layout stores the mirrored tab's viewport size (pointer mapping) and
// pushes state; the first report also marks the mirror as active.
func (h *PreviewHub) Layout(vw, vh float64) {
	h.mu.Lock()
	h.vw, h.vh = vw, vh
	if vw > 0 {
		h.active = true
		h.closed = ""
	}
	h.mu.Unlock()
	h.EmitState()
}

// Input forwards a user pointer event to the mirrored tab (co-browsing).
func (h *PreviewHub) Input(kind string, x, y, deltaY float64) error {
	b := tool.ActiveBrowser()
	if b == nil {
		return errors.New("the browser tool is not available in this session")
	}
	return b.DispatchViewInput(kind, x, y, deltaY)
}

// SetDevice resizes the mirrored tab's viewport (phone / tablet / desktop)
// so the user can watch the agent work at that width.
func (h *PreviewHub) SetDevice(width, height int) error {
	b := tool.ActiveBrowser()
	if b == nil {
		return errors.New("the browser tool is not available in this session")
	}
	return b.ApplyViewDevice(width, height)
}

func (h *PreviewHub) EmitState() {
	st := h.State()
	if h.bridge != nil && h.bridge.EmitEvent != nil {
		h.bridge.EmitEvent("preview:state", st)
	}
}
