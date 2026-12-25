//go:build darwin && cgo

package screencap

import (
	"context"
	"image"

	"github.com/topcheer/ggcode/internal/screen"
	"github.com/topcheer/ggcode/internal/screen/mac"
)

// platformBackend serves ScreenCaptureKit inside the helper process. The
// capture-path gate of #6316 does not apply here on purpose: the helper is
// the recyclable process that may hold the ReplayKit proxy, and its copy
// lives on the boot disk anyway (see ensure.go).
func platformBackend() Backend { return macBackend{} }

type macBackend struct{}

// Ping reports what macOS granted to the helper process. The answer follows
// the responsible-process chain (the terminal the seat runs in), so a
// helper copied to another path inherits the seat's Screen Recording grant.
func (macBackend) Ping() *Response {
	p := mac.Permissions()
	return &Response{OK: true, Version: buildVersion(), Perms: &Perms{ScreenCapture: p.ScreenCapture, Accessibility: p.Accessibility}}
}

// Grab captures one display through ScreenCaptureKit; the bridge returns
// RGBA with alpha 255, which is exactly image.NRGBA's layout.
func (macBackend) Grab(ctx context.Context, req *Request) ([]byte, int, int, int, error) {
	ctx, cancel := requestTimeout(ctx, req.TimeoutMs)
	defer cancel()
	g := &mac.Grabber{Backend: req.Backend, HideCursor: !req.ShowCursor}
	img, err := g.Grab(ctx, screen.DisplayGeometry{ID: req.DisplayID}, req.MaxEdge)
	if err != nil {
		return nil, 0, 0, 0, err
	}
	n, ok := img.(*image.NRGBA)
	if !ok {
		return nil, 0, 0, 0, errUnsupportedImage
	}
	return n.Pix, n.Rect.Dx(), n.Rect.Dy(), n.Stride, nil
}

// GrabWindow captures one window of a process without raising it.
func (macBackend) GrabWindow(req *Request) ([]byte, int, int, int, [4]int, error) {
	pix, w, h, stride, r, err := mac.GrabWindow(req.PID, req.Title, screen.Rect{X: req.Frame[0], Y: req.Frame[1], W: req.Frame[2], H: req.Frame[3]}, req.MaxEdge)
	if err != nil {
		return nil, 0, 0, 0, [4]int{}, err
	}
	return pix, w, h, stride, [4]int{r.X, r.Y, r.W, r.H}, nil
}

var errUnsupportedImage = &imageError{}

type imageError struct{}

func (*imageError) Error() string { return "screencap: capture returned an unexpected image layout" }
