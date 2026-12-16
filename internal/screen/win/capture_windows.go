//go:build windows

package win

import (
	"context"
	"fmt"
	"image"
	"math"
	"unsafe"

	"github.com/topcheer/ggcode/internal/screen"
	"github.com/topcheer/ggcode/internal/screen/pix"
)

// Grabber captures one display for the screen.Capturer loop through GDI
// BitBlt into a top-down DIB section (~10-30 ms for a 1080p display). GDI
// never draws the pointer, so HideCursor only documents that: every grab is
// cursor-free.
type Grabber struct {
	// HideCursor is accepted for interface parity with the macOS grabber;
	// GDI captures never include the pointer.
	HideCursor bool
}

// Name implements screen.Grabber.
func (g *Grabber) Name() string { return "win-gdi" }

// Grab implements screen.Grabber: the display's rectangle in virtual-screen
// coordinates, downscaled so its long edge is at most maxEdge pixels.
func (g *Grabber) Grab(ctx context.Context, d screen.DisplayGeometry, maxEdge int) (image.Image, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	w := int(math.Ceil(d.WidthPt))
	h := int(math.Ceil(d.HeightPt))
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("screen/win: invalid display size %dx%d", w, h)
	}
	raw, err := bitBltRect(int(math.Round(d.X)), int(math.Round(d.Y)), w, h)
	if err != nil {
		return nil, err
	}
	return pix.FitMaxEdge(pix.BGRAToNRGBA(raw, w, h, w*dibBytesPerPixel), maxEdge), nil
}

// Pixel layout of a 32-bit DIB section: blue, green, red, alpha bytes.
const dibBytesPerPixel = 4

// bitBltRect copies a virtual-screen rectangle off the desktop into a fresh
// byte slice in top-down BGRA order.
func bitBltRect(x, y, w, h int) ([]byte, error) {
	hdc, _, err := procGetDC.Call(0)
	if hdc == 0 {
		return nil, fmt.Errorf("screen/win: GetDC failed: %w", err)
	}
	defer procReleaseDC.Call(0, hdc)
	mdc, _, err := procCreateCompatibleDC.Call(hdc)
	if mdc == 0 {
		return nil, fmt.Errorf("screen/win: CreateCompatibleDC failed: %w", err)
	}
	defer procDeleteDC.Call(mdc)

	var bi bitmapInfo
	bi.Header.Size = uint32(unsafe.Sizeof(bi.Header))
	bi.Header.Width = int32(w)
	bi.Header.Height = int32(-h) // negative: top-down rows
	bi.Header.Planes = 1
	bi.Header.BitCount = 32
	bi.Header.Compression = biRGB
	var bits unsafe.Pointer
	hbm, _, err := procCreateDIBSection.Call(mdc, uintptr(unsafe.Pointer(&bi)), dibRGBColors, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hbm == 0 || bits == nil {
		return nil, fmt.Errorf("screen/win: CreateDIBSection failed: %w", err)
	}
	defer procDeleteObject.Call(hbm)
	old, _, _ := procSelectObject.Call(mdc, hbm)
	defer procSelectObject.Call(mdc, old)
	ok, _, err := procBitBlt.Call(mdc, 0, 0, uintptr(w), uintptr(h), hdc, uintptr(int32(x)), uintptr(int32(y)), srccopy)
	if ok == 0 {
		return nil, fmt.Errorf("screen/win: BitBlt failed: %w", err)
	}
	size := w * h * dibBytesPerPixel
	src := unsafe.Slice((*byte)(bits), size)
	out := make([]byte, size)
	copy(out, src)
	return out, nil
}
