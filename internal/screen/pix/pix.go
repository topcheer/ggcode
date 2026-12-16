// Package pix holds the pixel helpers the in-process screen backends share:
// turning a raw 32-bit BGRA bitmap into an NRGBA image and downscaling it to
// a bounded edge.
package pix

import (
	"image"

	"golang.org/x/image/draw"
)

// Pixel layout of a 32-bit BGRX/BGRA bitmap (GDI DIB sections, X11 ZPixmap
// images): blue, green, red, alpha bytes, alpha often left at zero.
const (
	// BytesPerPixel is the size of one BGRX pixel.
	BytesPerPixel = 4
	alphaOpaque   = 0xFF
	// fastDownscaleFrom is the shrink factor from which the cheap kernel is
	// used instead of Catmull-Rom: settle probes shrink a 1080p desktop to a
	// few hundred pixels many times a second, and a grey grid cannot tell.
	fastDownscaleFrom = 3
)

// BGRAToNRGBA turns a top-down 32-bit BGRA bitmap into an NRGBA image. The
// source alpha is often zero (GDI, X11 leave it unset), so every pixel is
// forced opaque: the encoder and the luma sampler expect alpha 255.
func BGRAToNRGBA(p []byte, w, h, stride int) *image.NRGBA {
	if w <= 0 || h <= 0 {
		return &image.NRGBA{}
	}
	row := w * BytesPerPixel
	if stride < row {
		stride = row
	}
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		src := p[y*stride : y*stride+row]
		dst := out.Pix[y*out.Stride : y*out.Stride+row]
		for x := 0; x < row; x += BytesPerPixel {
			dst[x+0] = src[x+2] // R <- B slot
			dst[x+1] = src[x+1] // G
			dst[x+2] = src[x+0] // B <- R slot
			dst[x+3] = alphaOpaque
		}
	}
	return out
}

// FitMaxEdge downscales img so its longest edge is at most maxEdge pixels.
// An image that already fits (or maxEdge <= 0) is returned unchanged.
func FitMaxEdge(img image.Image, maxEdge int) image.Image {
	if img == nil || maxEdge <= 0 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return img
	}
	long := w
	if h > long {
		long = h
	}
	if long <= maxEdge {
		return img
	}
	scale := float64(maxEdge) / float64(long)
	ow := max(1, int(float64(w)*scale+0.5))
	oh := max(1, int(float64(h)*scale+0.5))
	dst := image.NewNRGBA(image.Rect(0, 0, ow, oh))
	// Near 1:1 (observation shots, screenshots) keep the sharper kernel.
	scaler := draw.Scaler(draw.CatmullRom)
	if 1/scale >= fastDownscaleFrom {
		scaler = draw.ApproxBiLinear
	}
	scaler.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
	return dst
}
