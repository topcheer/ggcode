//go:build !darwin || !cgo

package screencap

import "context"

// platformBackend answers unsupported: a helper built without darwin+cgo has
// no ScreenCaptureKit, so the seat keeps its CLI fallback.
func platformBackend() Backend { return unsupportedBackend{} }

type unsupportedBackend struct{}

func (unsupportedBackend) Ping() *Response {
	return &Response{OK: true, Version: buildVersion(), Perms: &Perms{}}
}

func (unsupportedBackend) Grab(context.Context, *Request) ([]byte, int, int, int, error) {
	return nil, 0, 0, 0, ErrUnsupported
}

func (unsupportedBackend) GrabWindow(*Request) ([]byte, int, int, int, [4]int, error) {
	return nil, 0, 0, 0, [4]int{}, ErrUnsupported
}
